// Semantic-token resolution: turns a CEL document into LSP semantic tokens by
// combining a small lexical scanner (which is complete and robust even when the
// source does not type-check) with semantic enrichment from the parsed AST and
// the environment's index. Token positions reuse the codebase's span helpers
// (celtlint.ExprByteSpan/ExprOffsets, celtsource offset/position functions,
// celtlint.MacroCallsIn), so no offset math is reimplemented here.
package celtls

import (
	"sort"
	"strings"

	"cel.dev/cel-go/cel"
	celast "cel.dev/cel-go/common/ast"
	"go.lsp.dev/protocol"

	"github.com/udaltsovkdotru/celt/celtindex"
	"github.com/udaltsovkdotru/celt/celtlint"
	"github.com/udaltsovkdotru/celt/celtsource"
)

// SemanticTokensBackend is what semantic-token resolution needs from the
// analysis backend: a macro-tracking env to compile against (so macro calls
// and their names are recoverable) and the index for identifier classification.
type SemanticTokensBackend interface {
	TrackEnv() *cel.Env
	Index() *celtindex.Index
}

// Semantic token type indices. The order must match semanticTokenLegend.
const (
	stProperty = iota
	stMethod
	stFunction
	stMacro
	stVariable
	stEnum
	stEnumMember
	stType
	stNamespace
	stKeyword
	stComment
	stString
	stNumber
	stOperator
)

// semanticTokenLegend is the ordered list of token types the server emits, in
// index order matching the st* constants above. TokenModifiers is an explicit
// empty array (not null) because clients parse the legend strictly.
func semanticTokenLegend() protocol.SemanticTokensLegend {
	return protocol.SemanticTokensLegend{
		TokenTypes: []protocol.SemanticTokenTypes{
			protocol.SemanticTokenProperty,
			protocol.SemanticTokenMethod,
			protocol.SemanticTokenFunction,
			protocol.SemanticTokenMacro,
			protocol.SemanticTokenVariable,
			protocol.SemanticTokenEnum,
			protocol.SemanticTokenEnumMember,
			protocol.SemanticTokenType,
			protocol.SemanticTokenNamespace,
			protocol.SemanticTokenKeyword,
			protocol.SemanticTokenComment,
			protocol.SemanticTokenString,
			protocol.SemanticTokenNumber,
			protocol.SemanticTokenOperator,
		},
		TokenModifiers: []protocol.SemanticTokenModifiers{},
	}
}

// semanticTokensProviderOptions is advertised as the SemanticTokensProvider
// server capability. The protocol library's SemanticTokensOptions omits the
// full/range flags, so the provider is built directly. `full` and `range` are
// plain booleans (lsp-types: range is Option<bool>, full is a Bool/Delta
// enum); the legend's tokenModifiers must be an empty array, not null, or
// clients reject the whole capability.
type semanticTokensProviderOptions struct {
	Legend protocol.SemanticTokensLegend `json:"legend"`
	Full   bool                          `json:"full"`
	Range  bool                          `json:"range"`
}

// semToken is a classified token spanning byte offsets [start, end).
type semToken struct {
	start, end int
	typ        int
}

// semanticTokens returns the LSP-encoded semantic token data for content, or
// nil when there are no tokens to report.
func semanticTokens(an SemanticTokensBackend, content string) []uint32 {
	return encodeSemanticTokens(content, computeTokens(an, content))
}

// computeTokens classifies every token in content. It always runs the lexical
// scanner, then overlays semantic roles for identifiers from the AST and index
// when the document compiles.
func computeTokens(an SemanticTokensBackend, content string) []semToken {
	toks := lexCEL(content)
	if len(toks) == 0 {
		return nil
	}
	roles := enrichRoles(an, content)
	cands := candidateKinds(an)
	out := make([]semToken, 0, len(toks))
	for i := range toks {
		t := &toks[i]
		typ := -1
		switch t.kind {
		case tkIdent:
			if r, ok := roles[t.start]; ok {
				typ = r
			} else {
				typ = classifyIdent(cands, content[t.start:t.end])
			}
		case tkComment:
			typ = stComment
		case tkString:
			typ = stString
		case tkNumber:
			typ = stNumber
		case tkKeyword:
			typ = stKeyword
		case tkOperator:
			typ = stOperator
		}
		if typ < 0 {
			continue
		}
		out = append(out, semToken{start: t.start, end: t.end, typ: typ})
	}
	return out
}

// enrichRoles walks the checked AST (when it compiles) and records the semantic
// role of each identifier token, keyed by its start byte offset: field selects
// become properties, member/global function names become method/function, and
// macro names (which are not ordinary AST nodes) become macro or keyword. Any
// identifier the AST does not cover keeps the lexical/fallback classification.
func enrichRoles(an SemanticTokensBackend, content string) map[int]int {
	roles := map[int]int{}
	if an == nil || an.TrackEnv() == nil {
		return roles
	}
	ast, iss := an.TrackEnv().Compile(content)
	if ast == nil || (iss != nil && iss.Err() != nil) {
		return roles
	}
	native := ast.NativeRep()
	info := native.SourceInfo()
	ro := celtsource.RuneOffsets(content)
	cands := candidateKinds(an)
	celast.PreOrderVisit(native.Expr(), celast.NewExprVisitor(func(e celast.Expr) {
		enrichNode(info, ro, content, cands, e, roles)
	}))
	for _, mc := range celtlint.MacroCallsIn(native, ro, content, an.TrackEnv()) {
		role := stMacro
		if mc.Name == "has" {
			role = stKeyword
		}
		roles[mc.Offset] = role
	}
	return roles
}

// enrichNode records the semantic role of the identifier token(s) at e. A field
// select's own source range is the selector dot (or empty for a presence test
// such as has(x.f)); its field span is derived from the operand, so selects are
// handled before the degenerate-span guard.
func enrichNode(info *celast.SourceInfo, ro []int, content string, cands map[string]celtindex.Kind, e celast.Expr, roles map[int]int) {
	if e == nil {
		return
	}
	if e.Kind() == celast.SelectKind {
		if fstart, ok := selectFieldStart(info, ro, content, e); ok {
			roles[fstart] = stProperty
		}
		return
	}
	r, ok := info.GetOffsetRange(e.ID())
	if !ok {
		return
	}
	start := celtsource.ByteOffset(ro, int(r.Start))
	stop := celtsource.ByteOffset(ro, int(r.Stop))
	if start >= stop || start >= len(content) {
		return
	}
	switch e.Kind() {
	case celast.IdentKind:
		roles[start] = classifyIdent(cands, e.AsIdent())
	case celast.CallKind:
		call := e.AsCall()
		fn := call.FunctionName()
		if isOperatorFunction(fn) {
			return
		}
		open := openParenAt(content, start)
		if open < 0 {
			return
		}
		nameStart := open - len(fn)
		if nameStart < 0 {
			return
		}
		role := stFunction
		if isMemberCallName(content, nameStart) {
			role = stMethod
		}
		roles[nameStart] = role
	}
}

// selectFieldStart returns the byte offset where a select's field name begins,
// located after the receiver's span and the selector dot (skipping whitespace).
// It handles ordinary selects and presence tests (has(x.f)) uniformly, because
// both keep their receiver as the operand.
func selectFieldStart(info *celast.SourceInfo, ro []int, content string, e celast.Expr) (int, bool) {
	sel := e.AsSelect()
	if sel.FieldName() == "" || sel.Operand() == nil {
		return 0, false
	}
	_, recvEnd := celtlint.ExprByteSpan(info, ro, sel.Operand())
	i := recvEnd
	for i < len(content) && celtsource.IsSpace(content[i]) {
		i++
	}
	if i >= len(content) || content[i] != '.' {
		return 0, false
	}
	i++
	for i < len(content) && celtsource.IsSpace(content[i]) {
		i++
	}
	if i >= len(content) {
		return 0, false
	}
	return i, true
}

// openParenAt returns the offset of the first '(' at or after from, skipping
// string literals so a paren inside a string is not treated as the call's
// argument-list delimiter.
func openParenAt(content string, from int) int {
	for i := from; i < len(content); i++ {
		switch content[i] {
		case '\'', '"':
			i = celtsource.SkipString(content, i) - 1
		case '(':
			return i
		}
	}
	return -1
}

// isMemberCallName reports whether the function name at nameStart is invoked as
// a member method (i.e. preceded by a selector dot, possibly across whitespace),
// as opposed to a global function call.
func isMemberCallName(content string, nameStart int) bool {
	i := nameStart - 1
	for i >= 0 && celtsource.IsSpace(content[i]) {
		i--
	}
	return i >= 0 && content[i] == '.'
}

// isOperatorFunction reports whether a call's function name denotes a CEL
// operator (internal operator names begin with '_', and `in`/`as` are the
// keyword operators), which the lexical scanner colors as operators.
func isOperatorFunction(fn string) bool {
	if fn == "in" || fn == "as" {
		return true
	}
	return strings.HasPrefix(fn, "_")
}

// candidateKinds maps each known top-level identifier to its role, for
// classifying identifiers the AST does not pin down (e.g. on broken source).
func candidateKinds(an SemanticTokensBackend) map[string]celtindex.Kind {
	m := map[string]celtindex.Kind{}
	if an == nil || an.Index() == nil {
		return m
	}
	for _, c := range an.Index().Candidates() {
		if _, ok := m[c.Name]; !ok {
			m[c.Name] = c.Kind
		}
	}
	return m
}

// classifyIdent maps a bare identifier name to a semantic token type using the
// environment's index, defaulting to variable.
func classifyIdent(cands map[string]celtindex.Kind, name string) int {
	switch cands[name] {
	case celtindex.KindField:
		return stProperty
	case celtindex.KindFunction:
		return stFunction
	case celtindex.KindMacro:
		return stMacro
	case celtindex.KindEnum:
		return stEnum
	case celtindex.KindValue:
		return stEnumMember
	default:
		return stVariable
	}
}

// --- lexical scanner ----------------------------------------------------------

type tokKind int

const (
	tkIdent tokKind = iota
	tkComment
	tkString
	tkNumber
	tkKeyword
	tkOperator
)

type lexTok struct {
	start, end int
	kind       tokKind
}

var celKeywords = map[string]bool{
	"true": true, "false": true, "null": true,
	"in": true, "as": true, "has": true, "let": true,
}

// celOperators is matched greedily (longest first) so multi-character
// operators like `&&` are not split into two single-character tokens. It
// mirrors tree-sitter-cel's highlight groups: selector dots (`a.b`), optional
// selects (`a?.b`) and delimiters are punctuation, not operators, so they are
// not emitted here (the scanner skips them).
var celOperators = []string{
	"&&", "||", "==", "!=", "<=", ">=",
	"+", "-", "*", "/", "%", "<", ">", "!", "?", ":",
}

// lexCEL scans content into lexical tokens. It is the single source of tokens
// for comments, strings, numbers, keywords and operators; identifiers are
// re-classified semantically later. Punctuation (parens, brackets, commas) is
// skipped.
func lexCEL(content string) []lexTok {
	var toks []lexTok
	for i := 0; i < len(content); {
		if celtsource.IsSpace(content[i]) {
			i++
			continue
		}
		tok, next := scanToken(content, i)
		i = next
		if tok != nil {
			toks = append(toks, *tok)
		}
	}
	return toks
}

// scanToken scans the single token beginning at i, returning it and the index
// just past it. Unrecognized punctuation advances one byte and yields no token.
func scanToken(content string, i int) (tok *lexTok, next int) {
	switch content[i] {
	case '/':
		return scanSlash(content, i)
	case '"', '\'':
		end := celtsource.SkipString(content, i)
		return &lexTok{start: i, end: end, kind: tkString}, end
	case '`':
		end := skipBacktickIdent(content, i)
		return &lexTok{start: i, end: end, kind: tkIdent}, end
	}
	if isNumberStart(content, i) {
		end := scanNumber(content, i)
		return &lexTok{start: i, end: end, kind: tkNumber}, end
	}
	if celtsource.IsIdentStart(content[i]) {
		end := i
		for end < len(content) && celtsource.IsIdentByte(content[end]) {
			end++
		}
		kind := tkIdent
		if celKeywords[content[i:end]] {
			kind = tkKeyword
		}
		return &lexTok{start: i, end: end, kind: kind}, end
	}
	if n := matchOperator(content, i); n > 0 {
		return &lexTok{start: i, end: i + n, kind: tkOperator}, i + n
	}
	return nil, i + 1
}

// scanSlash scans a `//` line comment or `/* */` block comment beginning at i.
func scanSlash(content string, i int) (tok *lexTok, next int) {
	if i+1 < len(content) && content[i+1] == '/' {
		end := i
		for end < len(content) && content[end] != '\n' {
			end++
		}
		return &lexTok{start: i, end: end, kind: tkComment}, end
	}
	if i+1 < len(content) && content[i+1] == '*' {
		end := i + 2
		for end+1 < len(content) && (content[end] != '*' || content[end+1] != '/') {
			end++
		}
		if end+1 < len(content) {
			end += 2
		} else {
			end = len(content)
		}
		return &lexTok{start: i, end: end, kind: tkComment}, end
	}
	return nil, i + 1
}

// skipBacktickIdent advances past a backtick-escaped identifier.
func skipBacktickIdent(content string, i int) int {
	i++
	for i < len(content) && content[i] != '`' {
		i++
	}
	if i < len(content) {
		i++
	}
	return i
}

func isNumberStart(content string, i int) bool {
	if c := content[i]; c >= '0' && c <= '9' {
		return true
	}
	return content[i] == '.' && i+1 < len(content) && content[i+1] >= '0' && content[i+1] <= '9'
}

// scanNumber advances past a numeric literal: decimal, hexadecimal, floating
// point and scientific notation. It returns the index just past the number.
func scanNumber(content string, i int) int {
	if content[i] == '0' && i+1 < len(content) && (content[i+1] == 'x' || content[i+1] == 'X') {
		return scanDigitsWhile(content, i+2, isHexDigit)
	}
	j := scanDigitsWhile(content, i, isDigit)
	if j < len(content) && content[j] == '.' && j+1 < len(content) && isDigit(content[j+1]) {
		j = scanDigitsWhile(content, j+1, isDigit)
	}
	return scanExponent(content, j)
}

// scanExponent advances past an optional `e`/`E` exponent suffix of a number.
func scanExponent(content string, j int) int {
	if j >= len(content) || (content[j] != 'e' && content[j] != 'E') {
		return j
	}
	k := j + 1
	if k < len(content) && (content[k] == '+' || content[k] == '-') {
		k++
	}
	if k < len(content) && isDigit(content[k]) {
		return scanDigitsWhile(content, k, isDigit)
	}
	return j
}

// scanDigitsWhile advances i past a run of bytes matching pred.
func scanDigitsWhile(content string, i int, pred func(byte) bool) int {
	for i < len(content) && pred(content[i]) {
		i++
	}
	return i
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
func isHexDigit(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func matchOperator(content string, i int) int {
	for _, op := range celOperators {
		if i+len(op) <= len(content) && content[i:i+len(op)] == op {
			return len(op)
		}
	}
	return 0
}

// --- LSP encoding -------------------------------------------------------------

type encodedSeg struct {
	line, start, end, typ uint32
}

// semanticTokenTupleSize is the number of uint32 fields LSP uses per token:
// deltaLine, deltaStartChar, length, tokenType, tokenModifiers.
const semanticTokenTupleSize = 5

// encodeSemanticTokens converts classified tokens into the LSP relative-delta
// data array, splitting multi-line tokens (block comments) into one segment per
// line. Columns are measured in UTF-16 code units as the LSP requires.
func encodeSemanticTokens(content string, toks []semToken) []uint32 {
	var flat []encodedSeg
	for i := range toks {
		for _, s := range tokenLineSegments(content, toks[i].start, toks[i].end) {
			flat = append(flat, encodedSeg{
				line:  uint32(s.line),      // #nosec G115
				start: uint32(s.start),     // #nosec G115
				end:   uint32(s.end),       // #nosec G115
				typ:   uint32(toks[i].typ), // #nosec G115
			})
		}
	}
	if len(flat) == 0 {
		return nil
	}
	sort.SliceStable(flat, func(a, b int) bool {
		if flat[a].line != flat[b].line {
			return flat[a].line < flat[b].line
		}
		return flat[a].start < flat[b].start
	})
	data := make([]uint32, 0, len(flat)*semanticTokenTupleSize)
	var prevLine, prevStart uint32
	for _, s := range flat {
		deltaLine := s.line - prevLine
		deltaStart := s.start
		if deltaLine == 0 {
			deltaStart = s.start - prevStart
		}
		data = append(data, deltaLine, deltaStart, s.end-s.start, s.typ, 0)
		prevLine, prevStart = s.line, s.start
	}
	return data
}

type lineSeg struct {
	line, start, end int
}

// tokenLineSegments splits a token's byte range into per-line UTF-16 segments.
func tokenLineSegments(content string, start, end int) []lineSeg {
	sp := celtsource.OffsetToPos(content, start)
	ep := celtsource.OffsetToPos(content, end)
	var out []lineSeg
	for line := sp.Line; line <= ep.Line; line++ {
		ls, le := celtsource.LineByteRange(content, line)
		s, e := start, end
		if ls > s {
			s = ls
		}
		if le < e {
			e = le
		}
		if s >= e {
			continue
		}
		bs := celtsource.UTF16Position(content, celtsource.Position{Line: line, Char: s - ls}).Char
		be := celtsource.UTF16Position(content, celtsource.Position{Line: line, Char: e - ls}).Char
		out = append(out, lineSeg{line: line, start: bs, end: be})
	}
	return out
}
