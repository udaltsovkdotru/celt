package celtls

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"testing"

	"cel.dev/cel-go/cel"
	"go.lsp.dev/protocol"
	"google.golang.org/protobuf/proto"
	descriptorpb "google.golang.org/protobuf/types/descriptorpb"

	"github.com/udaltsovkdotru/celt/celtindex"
	"github.com/udaltsovkdotru/celt/celtlint"
)

// stGlobalFDSet describes one enum (test.Status: UNKNOWN/ACTIVE) and one
// message (test.Person with a status enum field), mirroring the descriptor-
// backed setup the production LSP analyzer is built from.
func stGlobalFDSet() *descriptorpb.FileDescriptorSet {
	return &descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{{
		Name:    proto.String("global.proto"),
		Package: proto.String("test"),
		Syntax:  proto.String("proto3"),
		EnumType: []*descriptorpb.EnumDescriptorProto{{
			Name: proto.String("Status"),
			Value: []*descriptorpb.EnumValueDescriptorProto{
				{Name: proto.String("UNKNOWN"), Number: proto.Int32(0)},
				{Name: proto.String("ACTIVE"), Number: proto.Int32(1)},
			},
		}},
		MessageType: []*descriptorpb.DescriptorProto{{
			Name: proto.String("Person"),
			Field: []*descriptorpb.FieldDescriptorProto{{
				Name:     proto.String("status"),
				Number:   proto.Int32(1),
				Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
				Type:     descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum(),
				TypeName: proto.String(".test.Status"),
			}},
		}},
	}}}
}

// TestSemanticTokensGlobalSymbols asserts that global variables, global
// functions, enum types and enum values are classified (not flattened to plain
// variable) when the analyzer is descriptor-backed, as in production.
func TestSemanticTokensGlobalSymbols(t *testing.T) {
	env, err := cel.NewEnv(
		cel.TypeDescs(stGlobalFDSet()),
		cel.Variable("svc", cel.StringType),
		cel.Variable("p", cel.ObjectType("test.Person")),
		cel.Function("processData",
			cel.Overload("processData_str", []*cel.Type{cel.StringType}, cel.BoolType)),
	)
	if err != nil {
		t.Fatal(err)
	}
	an, err := celtlint.New(env, celtlint.WithDescriptor(stGlobalFDSet()))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		src  string
		want []semTok
	}{
		{`svc`, []semTok{wantTok(0, 0, 3, stVariable)}},
		{`processData(svc)`, []semTok{
			wantTok(0, 0, 11, stFunction), // global function
			wantTok(0, 12, 3, stVariable), // global variable argument
		}},
		{`test.Status.ACTIVE`, []semTok{
			wantTok(0, 5, 6, stEnum),        // enum type
			wantTok(0, 12, 6, stEnumMember), // enum value
		}},
		{`p.status == test.Status.ACTIVE`, []semTok{
			wantTok(0, 0, 1, stVariable),    // p
			wantTok(0, 2, 6, stProperty),    // status field
			wantTok(0, 17, 6, stEnum),       // Status
			wantTok(0, 24, 6, stEnumMember), // ACTIVE
		}},
	}
	for _, tc := range cases {
		data := semanticTokens(an, tc.src)
		if data == nil {
			t.Errorf("%q: semanticTokens returned nil", tc.src)
			continue
		}
		assertHasTokens(t, data, tc.want...)
	}
}

// semTok is a decoded token (absolute line/char/length/type) for assertions.
type semTok struct {
	line, char, length, typ int
}

// decodeSemanticTokens converts LSP relative-delta data back to absolute tokens.
func decodeSemanticTokens(data []uint32) []semTok {
	var out []semTok
	var line, char uint32
	for i := 0; i+4 < len(data); i += 5 {
		dl, ds, ln, tp := data[i], data[i+1], data[i+2], data[i+3]
		if dl > 0 {
			char = 0
		}
		line += dl
		char += ds
		out = append(out, semTok{line: int(line), char: int(char), length: int(ln), typ: int(tp)})
	}
	return out
}

// semTokName returns the legend name for a decoded token type index.
func semTokName(t semTok) string {
	legend := semanticTokenLegend()
	if t.typ >= 0 && t.typ < len(legend.TokenTypes) {
		return string(legend.TokenTypes[t.typ])
	}
	return "?"
}

// wantTok builds an expected token tuple.
func wantTok(line, char, length, typ int) semTok {
	return semTok{line: line, char: char, length: length, typ: typ}
}

// assertHasTokens verifies each wanted token is present in the decoded set.
func assertHasTokens(t *testing.T, data []uint32, want ...semTok) {
	t.Helper()
	got := decodeSemanticTokens(data)
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("missing token %+v (%s); got:\n%s", w, semTokName(w), dumpTokens(got))
		}
	}
}

func dumpTokens(toks []semTok) string {
	out := ""
	for _, tk := range toks {
		out += "  " + semTokName(tk) + " @" + strconv.Itoa(tk.line) + ":" + strconv.Itoa(tk.char) + " len " + strconv.Itoa(tk.length) + "\n"
	}
	return out
}

// stSemTokensEnv builds an analyzer over an env with a dyn variable (for field
// selects), a string variable, and macro tracking, so semantic roles resolve.
func stSemTokensEnv(t *testing.T) *celtlint.Analyzer {
	t.Helper()
	return lsNewAnalyzer(t,
		cel.Variable("p", cel.DynType),
		cel.Variable("s", cel.StringType),
	)
}

func TestSemanticTokensRoles(t *testing.T) {
	an := stSemTokensEnv(t)
	const src = `p.nickname == "bob" && s.size() > 0`
	data := semanticTokens(an, src)
	if data == nil {
		t.Fatal("semanticTokens returned nil")
	}
	assertHasTokens(t, data,
		wantTok(0, 0, 1, stVariable),  // p
		wantTok(0, 2, 8, stProperty),  // nickname
		wantTok(0, 11, 2, stOperator), // ==
		wantTok(0, 14, 5, stString),   // "bob"
		wantTok(0, 20, 2, stOperator), // &&
		wantTok(0, 23, 1, stVariable), // s
		wantTok(0, 25, 4, stMethod),   // size (member call)
		wantTok(0, 32, 1, stOperator), // >
		wantTok(0, 34, 1, stNumber),   // 0
	)
}

func TestSemanticTokensKeywordsMacrosComments(t *testing.T) {
	an := stSemTokensEnv(t)
	const src = "// c\nhas(p.active) && [1].exists(v, v > 0) && true && \"s\".size() > 0 && 42 > 0"
	data := semanticTokens(an, src)
	if data == nil {
		t.Fatal("semanticTokens returned nil")
	}
	assertHasTokens(t, data,
		wantTok(0, 0, 4, stComment),   // // c
		wantTok(1, 0, 3, stKeyword),   // has
		wantTok(1, 4, 1, stVariable),  // p
		wantTok(1, 6, 6, stProperty),  // active (inside has)
		wantTok(1, 21, 6, stMacro),    // exists
		wantTok(1, 28, 1, stVariable), // v (iter binding)
		wantTok(1, 41, 4, stKeyword),  // true
		wantTok(1, 49, 3, stString),   // "s"
		wantTok(1, 53, 4, stMethod),   // size
		wantTok(1, 67, 2, stNumber),   // 42
	)
}

func TestSemanticTokensBrokenSourceFallsBackToLexical(t *testing.T) {
	// A document that does not compile must still produce lexical tokens (and
	// must not panic).
	an := stSemTokensEnv(t)
	const src = `p. && @@@ && "unterminated`
	data := semanticTokens(an, src)
	if data == nil {
		t.Fatal("semanticTokens returned nil for broken source")
	}
	assertHasTokens(t, data,
		wantTok(0, 0, 1, stVariable), // p
		wantTok(0, 3, 2, stOperator), // &&
	)
}

// assertNoTokenAt verifies no decoded token starts at the given line/char,
// used to assert punctuation (e.g. the selector dot) is not emitted.
func assertNoTokenAt(t *testing.T, data []uint32, line, char int) {
	t.Helper()
	for _, tk := range decodeSemanticTokens(data) {
		if tk.line == line && tk.char == char {
			t.Errorf("unexpected token %+v (%s) at %d:%d; want it skipped as punctuation", tk, semTokName(tk), line, char)
		}
	}
}

// TestSemanticTokensPunctuationVsOperator locks in tree-sitter-cel alignment:
// selector dots and delimiters are punctuation (skipped), while `?`, `:` and
// the symbolic operators are operator tokens.
func TestSemanticTokensPunctuationVsOperator(t *testing.T) {
	an := stSemTokensEnv(t)
	const src = `a.b ? c : d && e`
	data := semanticTokens(an, src)
	if data == nil {
		t.Fatal("semanticTokens returned nil")
	}
	assertHasTokens(t, data,
		wantTok(0, 0, 1, stVariable),  // a
		wantTok(0, 2, 1, stVariable),  // b
		wantTok(0, 4, 1, stOperator),  // ? (ternary)
		wantTok(0, 8, 1, stOperator),  // : (ternary)
		wantTok(0, 12, 2, stOperator), // &&
	)
	// The selector dot at column 1 is punctuation, not an operator.
	assertNoTokenAt(t, data, 0, 1)
}

func TestSemanticTokensEmptyAndBlank(t *testing.T) {
	an := stSemTokensEnv(t)
	if data := semanticTokens(an, ""); data != nil {
		t.Errorf("empty source produced tokens %v, want nil", data)
	}
	if data := semanticTokens(an, "   \n\t"); data != nil {
		t.Errorf("whitespace-only source produced tokens %v, want nil", data)
	}
}

// stSemTokensServer builds a Server with a real analyzer and registers the
// document, mirroring the server test conventions.
func stSemTokensServer(t *testing.T, content string) *Server {
	t.Helper()
	s := New(stSemTokensEnv(t))
	s.docs[lsTestURI.String()] = content
	return s
}

func TestServerSemanticTokensFull(t *testing.T) {
	s := stSemTokensServer(t, `p.nickname == "bob"`)
	params := protocol.SemanticTokensParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: lsTestURI},
	}
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	reply, got := lsCapture()
	if err := s.semanticTokensFull(context.Background(), reply, raw); err != nil {
		t.Fatal(err)
	}
	if got.err != nil {
		t.Fatalf("reply err: %v", got.err)
	}
	st, ok := got.result.(*protocol.SemanticTokens)
	if !ok || st == nil {
		t.Fatalf("result = %#v, want *protocol.SemanticTokens", got.result)
	}
	if len(st.Data) == 0 {
		t.Fatal("no semantic tokens returned")
	}
	assertHasTokens(t, st.Data,
		wantTok(0, 0, 1, stVariable),
		wantTok(0, 2, 8, stProperty),
		wantTok(0, 11, 2, stOperator),
		wantTok(0, 14, 5, stString),
	)
}

func TestServerSemanticTokensUnknownURI(t *testing.T) {
	s := stSemTokensServer(t, "")
	params := protocol.SemanticTokensParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: "file:///missing.cel"},
	}
	raw, _ := json.Marshal(params)
	reply, got := lsCapture()
	if err := s.semanticTokensFull(context.Background(), reply, raw); err != nil {
		t.Fatal(err)
	}
	if got.err != nil {
		t.Fatalf("reply err: %v", got.err)
	}
	st, ok := got.result.(*protocol.SemanticTokens)
	if !ok || st == nil || len(st.Data) != 0 {
		t.Errorf("result = %#v, want empty SemanticTokens", got.result)
	}
}

func TestServerSemanticTokensRange(t *testing.T) {
	s := stSemTokensServer(t, "s.size() > 0 && true &&\np.nickname == \"bob\"")
	params := protocol.SemanticTokensRangeParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: lsTestURI},
		Range:        lsRange(1, 0, 1, 18),
	}
	raw, _ := json.Marshal(params)
	reply, got := lsCapture()
	if err := s.semanticTokensRange(context.Background(), reply, raw); err != nil {
		t.Fatal(err)
	}
	if got.err != nil {
		t.Fatalf("reply err: %v", got.err)
	}
	st, ok := got.result.(*protocol.SemanticTokens)
	if !ok || st == nil {
		t.Fatalf("result = %#v, want *protocol.SemanticTokens", got.result)
	}
	// Only tokens on the second line are included.
	gotToks := decodeSemanticTokens(st.Data)
	if len(gotToks) == 0 {
		t.Fatal("range returned no tokens")
	}
	for _, tk := range gotToks {
		if tk.line != 1 {
			t.Errorf("range token %+v is outside requested line 1", tk)
		}
	}
	assertHasTokens(t, st.Data,
		wantTok(1, 0, 1, stVariable),
		wantTok(1, 2, 8, stProperty),
		wantTok(1, 11, 2, stOperator),
	)
}

func TestSemanticTokenLegendConsistency(t *testing.T) {
	legend := semanticTokenLegend()
	if len(legend.TokenTypes) != stOperator+1 {
		t.Errorf("legend has %d types, want %d", len(legend.TokenTypes), stOperator+1)
	}
	if got := legend.TokenTypes[stProperty]; got != protocol.SemanticTokenProperty {
		t.Errorf("legend[property] = %q, want %q", got, protocol.SemanticTokenProperty)
	}
	if got := legend.TokenTypes[stMethod]; got != protocol.SemanticTokenMethod {
		t.Errorf("legend[method] = %q, want %q", got, protocol.SemanticTokenMethod)
	}
	if got := legend.TokenTypes[stMacro]; got != protocol.SemanticTokenMacro {
		t.Errorf("legend[macro] = %q, want %q", got, protocol.SemanticTokenMacro)
	}
}

// TestSemanticTokensProviderCapabilityJSON asserts the SemanticTokensProvider
// capability serializes to the shape LSP clients (e.g. Helix/lsp-types) parse:
// `full` and `range` are booleans, and the legend's tokenModifiers is an array
// rather than null (a null legend breaks the whole capability).
func TestSemanticTokensProviderCapabilityJSON(t *testing.T) {
	prov := semanticTokensProviderOptions{
		Legend: semanticTokenLegend(),
		Full:   true,
		Range:  true,
	}
	raw, err := json.Marshal(prov)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if string(m["full"]) != `true` {
		t.Errorf("capability.full = %s, want true", m["full"])
	}
	if string(m["range"]) != `true` {
		t.Errorf("capability.range = %s, want true", m["range"])
	}
	// tokenModifiers must be an array, never null.
	var legend struct {
		TokenModifiers []string `json:"tokenModifiers"`
	}
	if err := json.Unmarshal(m["legend"], &legend); err != nil {
		t.Fatalf("legend does not parse: %v (%s)", err, m["legend"])
	}
	if legend.TokenModifiers == nil {
		t.Errorf("tokenModifiers = null, want [] in %s", m["legend"])
	}
}

func TestSemanticTokensUnknownURIEmptyJSONRPC(t *testing.T) {
	// Unknown URI must reply with an empty result, matching other read handlers.
	s := New(lsNewAnalyzer(t))
	s.docs["file:///other.cel"] = "x"
	reply, got := lsCapture()
	if err := s.semanticTokensFull(t.Context(), reply, json.RawMessage(`{"textDocument":{"uri":"file:///nope.cel"}}`)); err != nil {
		t.Fatal(err)
	}
	if got.err != nil {
		t.Fatalf("reply err: %v", got.err)
	}
	st, ok := got.result.(*protocol.SemanticTokens)
	if !ok || len(st.Data) != 0 {
		t.Errorf("unknown doc result = %#v, want empty SemanticTokens", got.result)
	}
}

// stEmptyIndexAnalyzer returns an analyzer whose index is empty, to exercise
// the fallback classification path for identifiers.
type stEmptyIndexAnalyzer struct{ Analyzer }

func (stEmptyIndexAnalyzer) Index() *celtindex.Index { return celtindex.Build(nil, nil) }

func TestSemanticTokensNilIndexFallback(t *testing.T) {
	s := stSemTokensServer(t, `p.nickname`)
	s.analyzer = stEmptyIndexAnalyzer{Analyzer: s.analyzer}
	data := semanticTokens(s.analyzer, `p.nickname`)
	// With no index and no valid compile the property role comes from the AST;
	// a bare field select still classifies nickname as a property.
	assertHasTokens(t, data, wantTok(0, 2, 8, stProperty))
}

// lsAssertProvider is a compile-time check that the analyzer satisfies the
// semantic tokens backend interface.
var _ SemanticTokensBackend = (*celtlint.Analyzer)(nil)
