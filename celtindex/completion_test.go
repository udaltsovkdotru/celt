package celtindex

import (
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common"
	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/ext"
	"cel.dev/cel-go/parser"
	"google.golang.org/protobuf/proto"
	descriptorpb "google.golang.org/protobuf/types/descriptorpb"
)

// String constants reused across the completion env, descriptor builder and
// table rows so golangci goconst stays quiet about repeated literals.
const (
	cpUserName   = "userName"
	cpItemsVar   = "items"
	cpObjVar     = "w"
	cpGlobalFn   = "processData"
	cpMemberFn   = "joinAll"
	cpNoArgFn    = "listSize"
	cpStrFn      = "weirdStr"
	cpMacroName  = "matches_any"
	cpEnumName   = "Color"
	cpEnumRed    = "RED"
	cpEnumGreen  = "GREEN"
	cpFieldID    = "id"
	cpFieldColor = "color"
	cpFieldName  = "name"
	cpFieldTags  = "tags"
	cpConstTrue  = "true"
)

// cpNoopMacro leaves a matches_any call unchanged so the macro is registered
// without rewriting source, mirroring how the config package registers
// signature-only macros.
var cpNoopMacro = func(eh parser.ExprHelper, _ celast.Expr, args []celast.Expr) (celast.Expr, *common.Error) {
	if len(args) == 0 {
		return eh.NewCall(cpMacroName), nil
	}
	return eh.NewCall(cpMacroName, args...), nil
}

// cpCompletionEnv builds an env with a spread of names across variables,
// global functions, member functions (with and without arguments) and a macro
// so completion has real top-level and member candidates to surface.
func cpCompletionEnv(t *testing.T) *cel.Env {
	t.Helper()
	env, err := cel.NewEnv(
		cel.Variable(cpUserName, cel.StringType),
		cel.Variable(cpItemsVar, cel.ListType(cel.StringType)),
		cel.Variable(cpObjVar, cel.ObjectType("test.pkg.Widget")),
		cel.Function(cpGlobalFn,
			cel.Overload("processData_str", []*cel.Type{cel.StringType}, cel.BoolType)),
		cel.Function(cpMemberFn,
			cel.MemberOverload("joinAll_list", []*cel.Type{cel.ListType(cel.StringType), cel.StringType}, cel.StringType)),
		cel.Function(cpNoArgFn,
			cel.MemberOverload("listSize_list", []*cel.Type{cel.ListType(cel.StringType)}, cel.IntType)),
		cel.Function(cpStrFn,
			cel.MemberOverload("weirdStr_str", []*cel.Type{cel.StringType, cel.StringType}, cel.BoolType)),
		cel.Macros(cel.GlobalVarArgMacro(cpMacroName, cpNoopMacro)),
	)
	if err != nil {
		t.Fatalf("NewEnv: %v", err)
	}
	return env
}

// cpTestFDSet returns a descriptor set describing one enum (Color: RED/GREEN)
// and one message (Widget with an int, an enum, a string and a repeated-string
// field) so member completion has fields and enum values to resolve.
func cpTestFDSet() *descriptorpb.FileDescriptorSet {
	opt := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum()
	rep := descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum()
	return &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			{
				Name:    proto.String("cp.proto"),
				Package: proto.String("test.pkg"),
				Syntax:  proto.String("proto3"),
				EnumType: []*descriptorpb.EnumDescriptorProto{
					{
						Name: proto.String(cpEnumName),
						Value: []*descriptorpb.EnumValueDescriptorProto{
							{Name: proto.String(cpEnumRed), Number: proto.Int32(0)},
							{Name: proto.String(cpEnumGreen), Number: proto.Int32(1)},
						},
					},
				},
				MessageType: []*descriptorpb.DescriptorProto{
					{
						Name: proto.String("Widget"),
						Field: []*descriptorpb.FieldDescriptorProto{
							{Name: proto.String(cpFieldID), Number: proto.Int32(1), Label: opt, Type: descriptorpb.FieldDescriptorProto_TYPE_INT32.Enum()},
							{Name: proto.String(cpFieldColor), Number: proto.Int32(2), Label: opt, Type: descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum(), TypeName: proto.String(".test.pkg.Color")},
							{Name: proto.String(cpFieldName), Number: proto.Int32(3), Label: opt, Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
							{Name: proto.String(cpFieldTags), Number: proto.Int32(4), Label: rep, Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
						},
					},
				},
			},
		},
	}
}

// cpIndex builds an index over the completion env and descriptor set.
func cpIndex(t *testing.T) *Index {
	t.Helper()
	return Build(cpCompletionEnv(t), cpTestFDSet())
}

// cpWant is a label/kind pair asserted against a set of completion items.
type cpWant struct {
	label string
	kind  Kind
}

// cpFindItem returns the completion item with the given label, if present.
func cpFindItem(items []CompletionItem, label string) (CompletionItem, bool) {
	for i := range items {
		if items[i].Label == label {
			return items[i], true
		}
	}
	return CompletionItem{}, false
}

// TestCompletionTopLevel verifies top-level completion surfaces variables,
// macros, enum types and enum values that share the typed prefix, and that a
// too-short prefix or an empty line yields no completion.
func TestCompletionTopLevel(t *testing.T) {
	ix := cpIndex(t)

	tests := []struct {
		name    string
		content string
		line    int
		char    int
		want    []cpWant
	}{
		{name: "variable prefix", content: "us", line: 0, char: 2, want: []cpWant{{cpUserName, KindVariable}}},
		{name: "macro prefix", content: "ma", line: 0, char: 2, want: []cpWant{{cpMacroName, KindMacro}}},
		{name: "enum type prefix", content: "Col", line: 0, char: 3, want: []cpWant{{cpEnumName, KindEnum}}},
		{name: "enum value prefix", content: "GR", line: 0, char: 2, want: []cpWant{{cpEnumGreen, KindValue}}},
		{name: "constant prefix", content: "tr", line: 0, char: 2, want: []cpWant{{cpConstTrue, KindValue}}},
		{name: "middle of prefix", content: "user", line: 0, char: 3, want: []cpWant{{cpUserName, KindVariable}}},
		{name: "start of prefix", content: cpUserName, line: 0, char: 2, want: []cpWant{{cpUserName, KindVariable}}},
		{name: "end of prefix", content: cpUserName, line: 0, char: 8, want: []cpWant{{cpUserName, KindVariable}}},
		{name: "single char prefix", content: "u", line: 0, char: 1, want: nil},
		{name: "empty line", content: "", line: 0, char: 0, want: nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			items := ix.Completion(tc.content, tc.line, tc.char)
			if len(tc.want) == 0 {
				if len(items) != 0 {
					t.Fatalf("Completion(%q,%d,%d) = %d items, want none: %v", tc.content, tc.line, tc.char, len(items), items)
				}
				return
			}
			for _, w := range tc.want {
				it, ok := cpFindItem(items, w.label)
				if !ok {
					t.Errorf("Completion(%q) missing %q", tc.content, w.label)
					continue
				}
				if it.Kind != w.kind {
					t.Errorf("Completion(%q) %q kind = %q, want %q", tc.content, w.label, it.Kind, w.kind)
				}
			}
		})
	}
}

// TestCompletionTopLevelExcludesFunctions verifies global functions are not
// offered as top-level completion items; only variables, macros, enums and
// values are.
func TestCompletionTopLevelExcludesFunctions(t *testing.T) {
	ix := cpIndex(t)

	items := ix.Completion("pro", 0, 3)
	if len(items) != 0 {
		t.Errorf("Completion(pro) = %v, want no items (functions excluded at top level)", items)
	}
	if _, ok := cpFindItem(items, cpGlobalFn); ok {
		t.Errorf("Completion(pro) unexpectedly includes %q", cpGlobalFn)
	}
}

// TestCompletionMemberFields verifies member completion after a dot returns
// the object's descriptor fields, filtered by prefix.
func TestCompletionMemberFields(t *testing.T) {
	ix := cpIndex(t)

	tests := []struct {
		name    string
		content string
		line    int
		char    int
		want    []cpWant
	}{
		{name: "all fields", content: "w.", line: 0, char: 2, want: []cpWant{
			{cpFieldID, KindField},
			{cpFieldColor, KindField},
			{cpFieldName, KindField},
			{cpFieldTags, KindField},
		}},
		{name: "field prefix", content: "w.na", line: 0, char: 4, want: []cpWant{{cpFieldName, KindField}}},
		{name: "field exact", content: "w.id", line: 0, char: 4, want: []cpWant{{cpFieldID, KindField}}},
		{name: "no field match", content: "w.zz", line: 0, char: 4, want: nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			items := ix.Completion(tc.content, tc.line, tc.char)
			if len(items) != len(tc.want) {
				t.Fatalf("Completion(%q) = %d items, want %d: %v", tc.content, len(items), len(tc.want), items)
			}
			for _, w := range tc.want {
				it, ok := cpFindItem(items, w.label)
				if !ok {
					t.Errorf("Completion(%q) missing %q", tc.content, w.label)
					continue
				}
				if it.Kind != w.kind {
					t.Errorf("Completion(%q) %q kind = %q, want field", tc.content, w.label, it.Kind)
				}
			}
		})
	}
}

// TestCompletionMemberFieldCarriesSymbol verifies a member field completion
// carries the resolved field symbol (its documentation is rendered by the LSP
// layer, not the linter).
func TestCompletionMemberFieldCarriesSymbol(t *testing.T) {
	ix := cpIndex(t)

	items := ix.Completion("w.name", 0, 6)
	it, ok := cpFindItem(items, cpFieldName)
	if !ok {
		t.Fatalf("Completion(w.name) missing name: %v", items)
	}
	if it.Symbol == nil {
		t.Error("field completion missing its resolved field symbol")
	}
	if _, isField := it.Symbol.(*Field); !isField {
		t.Errorf("field completion symbol = %T, want *Field", it.Symbol)
	}
}

// TestCompletionMemberEnum verifies member completion on an enum type name
// returns the enum's values.
func TestCompletionMemberEnum(t *testing.T) {
	ix := cpIndex(t)

	tests := []struct {
		name    string
		content string
		line    int
		char    int
		want    []cpWant
	}{
		{name: "all values", content: "Color.", line: 0, char: 6, want: []cpWant{
			{cpEnumRed, KindValue},
			{cpEnumGreen, KindValue},
		}},
		{name: "value prefix", content: "Color.R", line: 0, char: 7, want: []cpWant{{cpEnumRed, KindValue}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			items := ix.Completion(tc.content, tc.line, tc.char)
			if len(items) != len(tc.want) {
				t.Fatalf("Completion(%q) = %d items, want %d: %v", tc.content, len(items), len(tc.want), items)
			}
			for _, w := range tc.want {
				it, ok := cpFindItem(items, w.label)
				if !ok {
					t.Errorf("Completion(%q) missing %q", tc.content, w.label)
					continue
				}
				if it.Kind != w.kind {
					t.Errorf("Completion(%q) %q kind = %q, want value", tc.content, w.label, it.Kind)
				}
			}
		})
	}
}

// TestCompletionMemberFunction verifies member completion on list and string
// receivers returns member functions carrying their resolved function symbol.
// (Insert text and documentation are rendered by the LSP layer.)
func TestCompletionMemberFunction(t *testing.T) {
	ix := cpIndex(t)

	tests := []struct {
		name      string
		content   string
		line      int
		char      int
		wantLabel string
	}{
		{name: "member with args", content: "w.tags.jo", line: 0, char: 9, wantLabel: cpMemberFn},
		{name: "string member with args", content: "w.name.we", line: 0, char: 9, wantLabel: cpStrFn},
		{name: "member without args", content: "w.tags.lis", line: 0, char: 9, wantLabel: cpNoArgFn},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			items := ix.Completion(tc.content, tc.line, tc.char)
			it, ok := cpFindItem(items, tc.wantLabel)
			if !ok {
				t.Fatalf("Completion(%q) missing %q: %v", tc.content, tc.wantLabel, items)
			}
			if it.Kind != KindFunction {
				t.Errorf("Completion(%q) %q kind = %q, want function", tc.content, tc.wantLabel, it.Kind)
			}
			if it.Symbol == nil {
				t.Errorf("Completion(%q) %q missing its resolved function symbol", tc.content, tc.wantLabel)
			}
		})
	}
}

// TestCompletionMemberNoCandidates verifies member completion yields nothing
// for an unknown receiver and for a receiver whose type has no member mapping
// (a plain string variable is not indexed for member functions).
func TestCompletionMemberNoCandidates(t *testing.T) {
	ix := cpIndex(t)

	if items := ix.Completion("xyz.", 0, 4); len(items) != 0 {
		t.Errorf("Completion(xyz.) = %v, want none for unknown receiver", items)
	}
	if items := ix.Completion(cpUserName+".", 0, len(cpUserName)+1); len(items) != 0 {
		t.Errorf("Completion(userName.) = %v, want none (string variable not member-indexed)", items)
	}
}

// bindIndex builds an index over ext.Bindings (cel.bind) plus the completion
// descriptor set (a Widget message) and the two completion variables, so a
// locally bound variable's type and members can be resolved.
func bindIndex(t *testing.T) *Index {
	t.Helper()
	env, err := cel.NewEnv(
		ext.Bindings(),
		cel.Variable(cpObjVar, cel.ObjectType("test.pkg.Widget")),
		cel.Variable(cpUserName, cel.StringType),
	)
	if err != nil {
		t.Fatalf("NewEnv: %v", err)
	}
	return Build(env, cpTestFDSet())
}

// TestBindVariableCompletionInScope verifies a cel.bind bound variable is
// offered as a completion inside its scope (the third argument).
func TestBindVariableCompletionInScope(t *testing.T) {
	ix := bindIndex(t)
	src := `cel.bind(secret, "hello", secret)`
	// Cursor just before the closing paren, i.e. after the body's `secret`.
	items := ix.Completion(src, 0, len(src)-1)
	if _, ok := cpFindItem(items, "secret"); !ok {
		t.Errorf("Completion = %+v, want the in-scope bound variable secret", items)
	}
}

// TestBindVariableMemberCompletion verifies member completion on a cel.bind
// bound variable resolves the bound value's type and offers its fields.
func TestBindVariableMemberCompletion(t *testing.T) {
	ix := bindIndex(t)
	// `item` is bound to the Widget `w`; complete a member prefix on it inside
	// the body. The document stays parseable so the binding can be resolved.
	src := `cel.bind(item, w, item.na) && true`
	off := strings.Index(src, "item.na") + len("item.na")
	items := ix.Completion(src, 0, off)
	if _, ok := cpFindItem(items, cpFieldName); !ok {
		t.Errorf("Completion = %+v, want Widget member %q", items, cpFieldName)
	}
}
