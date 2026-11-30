package celtls

import (
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/ext"

	"google.golang.org/protobuf/proto"
	descriptorpb "google.golang.org/protobuf/types/descriptorpb"

	"github.com/udaltsovkdotru/celt/celtlint"
)

// hoverFDSet builds a minimal proto source with a Person message (a scalar
// field and a repeated field) plus doc comments.
func hoverFDSet() *descriptorpb.FileDescriptorSet {
	return &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			{
				Name: proto.String("hv.proto"),
				MessageType: []*descriptorpb.DescriptorProto{
					{
						Name: proto.String("Person"),
						Field: []*descriptorpb.FieldDescriptorProto{
							{
								Name:   proto.String("name"),
								Number: proto.Int32(1),
								Label:  descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
								Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
							},
							{
								Name:   proto.String("tags"),
								Number: proto.Int32(2),
								Label:  descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(),
								Type:   descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
							},
						},
					},
				},
				SourceCodeInfo: &descriptorpb.SourceCodeInfo{
					Location: []*descriptorpb.SourceCodeInfo_Location{
						{Path: []int32{4, 0, 2, 0}, LeadingComments: proto.String("person name field")},
					},
				},
			},
		},
	}
}

func hoverProtoAnalyzer(t *testing.T, fdset *descriptorpb.FileDescriptorSet) *celtlint.Analyzer {
	t.Helper()
	opts := []cel.EnvOption{cel.TypeDescs(fdset), cel.Variable("person", cel.ObjectType("Person"))}
	if len(fdset.File) > 1 {
		opts = append(opts, cel.Variable("company", cel.ObjectType("Company")))
	}
	env, err := cel.NewEnv(opts...)
	if err != nil {
		t.Fatal(err)
	}
	an, err := celtlint.New(env, celtlint.WithDescriptor(fdset))
	if err != nil {
		t.Fatal(err)
	}
	return an
}

// TestHoverFieldUsesReceiverType verifies field hover resolves by the
// receiver's type so same-named fields across messages don't collide.
func TestHoverFieldUsesReceiverType(t *testing.T) {
	fdset := hoverFDSet()
	person := fdset.File[0]
	for _, loc := range person.GetSourceCodeInfo().GetLocation() {
		loc.Span = []int32{0, 0, 1}
	}
	company := proto.CloneOf(person)
	company.Name = proto.String("company.proto")
	company.MessageType[0].Name = proto.String("Company")
	company.MessageType[0].Field[0].Type = descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum()
	company.SourceCodeInfo.Location = []*descriptorpb.SourceCodeInfo_Location{{
		Path: []int32{4, 0, 2, 0}, Span: []int32{0, 0, 1}, LeadingComments: proto.String("company name field"),
	}}
	fdset.File = append(fdset.File, company)
	an := hoverProtoAnalyzer(t, fdset)

	for _, tc := range []struct{ expr, signature, doc string }{
		{expr: "person.name", signature: "name string", doc: "person name field"},
		{expr: "company.name", signature: "name int", doc: "company name field"},
		{expr: "[person][0].name", signature: "name string", doc: "person name field"},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			got := Hover(an, tc.expr, 0, len(tc.expr)-1)
			if !strings.Contains(got, tc.signature) || !strings.Contains(got, tc.doc) {
				t.Errorf("hover = %q, want signature %q and documentation %q", got, tc.signature, tc.doc)
			}
		})
	}
}

// TestHoverShowsProtoFieldTypeWithoutSourceInfo verifies field signatures render
// even when the descriptor has no source comments.
func TestHoverShowsProtoFieldTypeWithoutSourceInfo(t *testing.T) {
	fdset := hoverFDSet()
	fdset.File[0].SourceCodeInfo = nil
	an := hoverProtoAnalyzer(t, fdset)
	const expr = "person.name"
	if got := Hover(an, expr, 0, len(expr)-1); !strings.Contains(got, "name string") {
		t.Errorf("hover = %q, want field signature even without source comments", got)
	}
}

// TestHoverRespectsTokenKindAndLexicalBinding verifies hover shows global docs
// only for a genuine identifier reference.
func TestHoverRespectsTokenKindAndLexicalBinding(t *testing.T) {
	const docs = "global message text"
	env, err := cel.NewEnv(cel.VariableWithDoc("item", cel.StringType, docs))
	if err != nil {
		t.Fatal(err)
	}
	an, err := celtlint.New(env)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		src    string
		global bool
	}{
		{src: `item`, global: true},
		{src: `[1].exists(item, item > 0)`},
		{src: `"item"`},
	} {
		got := Hover(an, tc.src, 0, strings.LastIndex(tc.src, "item"))
		if strings.Contains(got, docs) != tc.global {
			t.Errorf("hover for %q = %q, want global documentation=%v", tc.src, got, tc.global)
		}
	}
}

// TestHoverBindVariableShowsType verifies hovering a cel.bind bound variable
// surfaces its type instead of the global documentation.
func TestHoverBindVariableShowsType(t *testing.T) {
	env, err := cel.NewEnv(ext.Bindings())
	if err != nil {
		t.Fatal(err)
	}
	an, err := celtlint.New(env)
	if err != nil {
		t.Fatal(err)
	}
	src := `cel.bind(secret, "hello", secret == "x")`
	off := strings.Index(src, "secret ==")
	if got := Hover(an, src, 0, off); !strings.Contains(got, "var secret string") {
		t.Errorf("hover = %q, want the bound variable's string type", got)
	}
}

// TestIdentifierAt verifies byte-range behavior across line and char positions.
func TestIdentifierAt(t *testing.T) {
	const (
		fooBar = "foo.bar"
		foo    = "foo"
		bar    = "bar"
	)
	tests := []struct {
		name    string
		content string
		line    int
		char    int
		want    string
		wantOK  bool
	}{
		{name: "single line start", content: fooBar, line: 0, char: 0, want: foo, wantOK: true},
		{name: "single line mid", content: fooBar, line: 0, char: 1, want: foo, wantOK: true},
		{name: "single line end of ident", content: fooBar, line: 0, char: 2, want: foo, wantOK: true},
		{name: "dot is not ident", content: fooBar, line: 0, char: 3, wantOK: false},
		{name: "second ident", content: fooBar, line: 0, char: 4, want: bar, wantOK: true},
		{name: "past line end", content: fooBar, line: 0, char: 7, wantOK: false},
		{name: "digits are part of ident", content: "x1y2", line: 0, char: 2, want: "x1y2", wantOK: true},
		{name: "underscore start", content: "_private", line: 0, char: 0, want: "_private", wantOK: true},
		{name: "space is not ident", content: "a + b", line: 0, char: 1, wantOK: false},
		{name: "empty middle line", content: "alpha\n\nbeta", line: 1, char: 0, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := IdentifierAt(tt.content, tt.line, tt.char)
			if ok != tt.wantOK {
				t.Fatalf("IdentifierAt(%q,%d,%d) ok = %v, want %v", tt.content, tt.line, tt.char, ok, tt.wantOK)
			}
			if got != tt.want {
				t.Errorf("IdentifierAt(%q,%d,%d) = %q, want %q", tt.content, tt.line, tt.char, got, tt.want)
			}
		})
	}
}
