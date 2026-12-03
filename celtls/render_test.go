package celtls

import (
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common"
	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/parser"

	"google.golang.org/protobuf/proto"
	descriptorpb "google.golang.org/protobuf/types/descriptorpb"

	"github.com/udaltsovkdotru/celt/celtfmt"
	"github.com/udaltsovkdotru/celt/celtfmt/rules"
	"github.com/udaltsovkdotru/celt/celtindex"
)

// Test string constants reused across table rows so golangci goconst stays
// quiet about repeated literals.
const (
	hvFooBar     = "foo.bar"
	hvFooCall    = "foo(bar)"
	hvAlphaBeta  = "alpha\nbeta"
	hvFoo        = "foo"
	hvBar        = "bar"
	hvInt        = "int"
	hvMemberFn   = "hvMember"
	hvMacroFn    = "hv_macro"
	hvMacroName  = "hv_m"
	hvVarName    = "hvName"
	hvDoesThings = "does things"
)

// hvNoopMacro expands a hv_macro call to an unchanged hv_macro call so the
// macro is registered without rewriting the source.
var hvNoopMacro = func(eh parser.ExprHelper, _ celast.Expr, args []celast.Expr) (celast.Expr, *common.Error) {
	if len(args) == 0 {
		return eh.NewCall(hvMacroFn), nil
	}
	return eh.NewCall(hvMacroFn, args...), nil
}

// hvTestEnv builds an env containing one variable, two functions (one global
// with a description, one member with two list-receiver overloads) and one
// macro, so docs have real data to render.
func hvTestEnv(t *testing.T) *cel.Env {
	t.Helper()
	env, err := cel.NewEnv(
		cel.Variable(hvVarName, cel.StringType),
		cel.Function("hvFn",
			cel.Overload("hvFn_int", []*cel.Type{cel.IntType}, cel.IntType),
			cel.Overload("hvFn_string", []*cel.Type{cel.StringType}, cel.BoolType),
			cel.FunctionDocs("a test function"),
		),
		cel.Function(hvMemberFn,
			cel.MemberOverload("hvMember_list_int", []*cel.Type{cel.ListType(cel.IntType), cel.IntType}, cel.IntType),
			cel.MemberOverload("hvMember_list_string", []*cel.Type{cel.ListType(cel.StringType), cel.StringType}, cel.IntType),
		),
		cel.Macros(cel.GlobalVarArgMacro(hvMacroFn, hvNoopMacro)),
	)
	if err != nil {
		t.Fatalf("NewEnv: %v", err)
	}
	return env
}

// hvFileDescriptorSet builds a minimal proto source with an enum (with a
// value) and a message (with a scalar field and a repeated field) plus
// source-code locations that carry doc comments.
func hvFileDescriptorSet(t *testing.T) *descriptorpb.FileDescriptorSet {
	t.Helper()
	return &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			{
				Name: proto.String("hv.proto"),
				EnumType: []*descriptorpb.EnumDescriptorProto{
					{
						Name: proto.String("Color"),
						Value: []*descriptorpb.EnumValueDescriptorProto{
							{Name: proto.String("RED"), Number: proto.Int32(0)},
							{Name: proto.String("BLUE"), Number: proto.Int32(1)},
						},
					},
				},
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
						{Path: []int32{5, 0}, LeadingComments: proto.String("the color enum\nsecond line")},
						{Path: []int32{5, 0, 2, 0}, LeadingComments: proto.String("red value")},
						{Path: []int32{4, 0, 2, 0}, LeadingComments: proto.String("person name field")},
					},
				},
			},
		},
	}
}

// TestLookupDoc verifies LookupDoc returns the right hover kind and that
// member-function overloads are filtered by receiver element type.
func TestLookupDoc(t *testing.T) {
	ix := celtindex.Build(hvTestEnv(t), hvFileDescriptorSet(t))
	tests := []struct {
		name         string
		key          string
		receiverElem string
		want         string
	}{
		{
			name: "global function with doc",
			key:  "hvFn",
			want: "```go\nfunc hvFn(int) int\nfunc hvFn(string) bool\n```\n\na test function",
		},
		{
			name:         "member filtered int",
			key:          hvMemberFn,
			receiverElem: hvInt,
			want:         "```go\nfunc ([]int) hvMember(int) int\n```",
		},
		{
			name:         "member filtered string",
			key:          hvMemberFn,
			receiverElem: "string",
			want:         "```go\nfunc ([]string) hvMember(string) int\n```",
		},
		{
			name:         "member no receiver keeps all",
			key:          hvMemberFn,
			receiverElem: "",
			want:         "```go\nfunc ([]int) hvMember(int) int\nfunc ([]string) hvMember(string) int\n```",
		},
		{
			name: "variable",
			key:  hvVarName,
			want: "```go\nvar hvName string\n```",
		},
		{
			name: "macro without doc",
			key:  hvMacroFn,
			want: "macro `hv_macro`\n\nhv_macro(...)",
		},
		{
			name: "enum value",
			key:  "RED",
			want: "```go\ntype Color int\n\nconst RED Color = 0\n```\n\nred value",
		},
		{
			name: "enum",
			key:  "Color",
			want: "```go\ntype Color int\n\nconst (\n    RED  Color = 0\n    BLUE Color = 1\n)\n```\n\nthe color enum\nsecond line",
		},
		{
			name: "scalar field with doc",
			key:  "name",
			want: "```go\ntype Person struct {\n    name string\n    // ...\n}\n```\n\nperson name field",
		},
		{
			name: "repeated field",
			key:  "tags",
			want: "```go\ntype Person struct {\n    tags []string\n    // ...\n}\n```",
		},
		{
			name: "unknown key",
			key:  "doesNotExist",
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := LookupDoc(ix, tt.key, tt.receiverElem); got != tt.want {
				t.Errorf("LookupDoc(%q,%q) =\n%q\nwant\n%q", tt.key, tt.receiverElem, got, tt.want)
			}
		})
	}
}

// TestRenderMacro covers the macro render branch with and without a description.
func TestRenderMacro(t *testing.T) {
	if got := renderMacro(&celtindex.Macro{Name: "hv_doc", Desc: "expands to something"}); got != "macro `hv_doc`\n\nhv_doc()\n\nexpands to something" {
		t.Errorf("renderMacro with desc = %q", got)
	}
	if got := renderMacro(&celtindex.Macro{Name: "hv_no_doc"}); got != "macro `hv_no_doc`\n\nhv_no_doc()" {
		t.Errorf("renderMacro without desc = %q", got)
	}
}

// TestMacroSignature verifies the synthesized generic call form for receiver,
// global and var-arg macros.
func TestMacroSignature(t *testing.T) {
	if got := macroSignature(&celtindex.Macro{Name: "all", ReceiverStyle: true, ArgCount: 2}); got != "recv.all(a1, a2)" {
		t.Errorf("macroSignature(receiver) = %q", got)
	}
	if got := macroSignature(&celtindex.Macro{Name: "has", ArgCount: 1}); got != "has(a1)" {
		t.Errorf("macroSignature(global) = %q", got)
	}
	if got := macroSignature(&celtindex.Macro{Name: "map", ReceiverStyle: true, VarArg: true}); got != "recv.map(...)" {
		t.Errorf("macroSignature(vararg) = %q", got)
	}
}

// TestRenderMacroCall verifies the macro-invocation render produces the result
// type, description and expansion, omitting dyn results and absent fields.
func TestRenderMacroCall(t *testing.T) {
	tests := []struct {
		name string
		call string
		want string
	}{
		{
			name: "full",
			call: RenderMacroCall(hvMacroName, hvInt, "a ? b : c", "doc"),
			want: "macro `hv_m` → int\n\ndoc\n\nexpands to:\n```cel\na ? b : c\n```",
		},
		{
			name: "bare",
			call: RenderMacroCall(hvMacroName, "", "", ""),
			want: "macro `hv_m`",
		},
		{
			name: "dyn result omitted",
			call: RenderMacroCall(hvMacroName, celtindex.DynTypeName, "x", ""),
			want: "macro `hv_m`\n\nexpands to:\n```cel\nx\n```",
		},
		{
			name: "no expansion",
			call: RenderMacroCall(hvMacroName, "bool", "", "doc"),
			want: "macro `hv_m` → bool\n\ndoc",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.call != tt.want {
				t.Errorf("RenderMacroCall() =\n%q\nwant\n%q", tt.call, tt.want)
			}
		})
	}
}

// fmHoverCfg is a minimal celtfmt.Config carrying an explicit rule list.
type fmHoverCfg struct{ r []celtfmt.FormatRule }

func (c fmHoverCfg) Rules() []celtfmt.FormatRule { return c.r }

// TestRenderMacroCallFormatsExpansion verifies the desugared macro expansion is
// formatted according to the supplied celtfmt config, falling back to the
// default inline layout without a config.
func TestRenderMacroCallFormatsExpansion(t *testing.T) {
	breakOps := fmHoverCfg{r: []celtfmt.FormatRule{rules.NewBreakOperatorsRule()}}
	formatted := RenderMacroCall(hvMacroName, "", FormatMacroExpansion("cond ? yes : no", breakOps), "")
	for _, want := range []string{"cond\n? yes\n: no"} {
		if !strings.Contains(formatted, want) {
			t.Errorf("break-operators hover missing formatted expansion %q:\n%s", want, formatted)
		}
	}
	if strings.Contains(formatted, "cond ? yes : no") {
		t.Errorf("break-operators hover kept the inline expansion:\n%s", formatted)
	}
	inline := RenderMacroCall(hvMacroName, "", FormatMacroExpansion("cond ? yes : no", nil), "")
	if !strings.Contains(inline, "cond ? yes : no") {
		t.Errorf("default hover = %q, want the inline expansion", inline)
	}
}

// TestRenderMacroExamples verifies a macro's examples render as a single cel
// block under a bold label, and are omitted when absent.
func TestRenderMacroExamples(t *testing.T) {
	got := renderMacro(&celtindex.Macro{Name: hvMacroName, Desc: hvDoesThings, Examples: []string{"[1].hv_m()", "[2].hv_m()"}})
	want := "macro `hv_m`\n\nhv_m()\n\ndoes things\n\n**Examples:**\n```cel\n[1].hv_m()\n[2].hv_m()\n```"
	if got != want {
		t.Errorf("renderMacro with examples =\n%q\nwant\n%q", got, want)
	}
	if got := renderMacro(&celtindex.Macro{Name: hvMacroName, Desc: hvDoesThings}); got != "macro `hv_m`\n\nhv_m()\n\ndoes things" {
		t.Errorf("renderMacro without examples = %q", got)
	}
}

// TestRenderFunctionExamples verifies a function's overload examples render
// after the description, deduplicated across the shown overloads.
func TestRenderFunctionExamples(t *testing.T) {
	f := celtindex.Function{
		Name: "hvF",
		Overloads: []celtindex.Overload{
			{ArgTypes: []string{"int"}, ResultType: "int", Examples: []string{"hvF(1)", "hvF(2)"}},
			{ArgTypes: []string{"string"}, ResultType: "bool", Examples: []string{"hvF(1)"}},
		},
		Desc: hvDoesThings,
	}
	got := renderFunction(f, "")
	want := "```go\nfunc hvF(int) int\nfunc hvF(string) bool\n```\n\ndoes things\n\n**Examples:**\n```cel\nhvF(1)\nhvF(2)\n```"
	if got != want {
		t.Errorf("renderFunction examples =\n%q\nwant\n%q", got, want)
	}
}
