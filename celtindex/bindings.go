package celtindex

import (
	"strings"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common"
	celast "cel.dev/cel-go/common/ast"
	celtypes "cel.dev/cel-go/common/types"
	"cel.dev/cel-go/parser"

	"github.com/udaltsovkdotru/celt/celtsource"
)

// LocalBinding describes a locally scoped variable (a cel.bind bound variable
// or a comprehension iter/accu variable): its name, the byte span [start, end)
// in which it is in scope, and — when a checked AST is available — its CEL type.
type LocalBinding struct {
	Name     string
	TypeName string
	Start    int
	End      int
}

// localBindings returns the locally bound variables of content whose scope
// covers the byte offset off (pass -1 for every binding), together with their
// CEL types where the AST is checked. cel.bind bound variables desugar to
// comprehension iter variables, so they are collected alongside the iter/accu
// variables of genuine comprehension macros. Content is compiled (falling back
// to a parse) so bindings are available even when the document does not
// type-check; in that untyped case bindings still carry names and scopes but no
// types.
func (ix *Index) localBindings(content string, off int) []LocalBinding {
	if ix.env == nil {
		return nil
	}
	ast := ix.compileContent(content)
	if ast == nil || ast.NativeRep() == nil {
		return nil
	}
	native := ast.NativeRep()
	ro := celtsource.RuneOffsets(content)
	var out []LocalBinding
	celtsource.Walk(native.Expr(), func(e celast.Expr) {
		switch e.Kind() {
		case celast.ComprehensionKind:
			ix.appendComprehensionBinding(&out, native, content, ro, off, e.ID(), e.AsComprehension())
		case celast.CallKind:
			// A parsed (unchecked) AST may leave comprehension and bind macros
			// as unexpanded calls whose first argument is the bound name.
			ix.appendCallBinding(&out, native, content, ro, off, e.ID(), e.AsCall())
		}
	})
	return out
}

// appendComprehensionBinding records the variables a comprehension binds. For
// cel.bind the accumulator is the bound variable (with the hidden "#unused"
// iter placeholder), so only the accumulator is recorded, typed from the value
// expression; for iteration comprehensions the iter/second-iter variables are
// recorded, typed from the iterated collection's element type.
func (ix *Index) appendComprehensionBinding(
	out *[]LocalBinding, native *celast.AST, content string, ro []int,
	off int, id int64, c celast.ComprehensionExpr,
) {
	start, end := bindScopeSpan(native.SourceInfo(), content, ro, id)
	if start < 0 || start >= len(content) || end <= start {
		return
	}
	if isBindComprehension(c) {
		typ := ""
		if native.IsChecked() {
			typ = checkedTypeName(native, c.AccuInit())
		} else {
			// The parser expands bind to a comprehension even in an unchecked
			// AST, so recover the type from the value expression when the
			// document does not type-check.
			typ = ix.bindingValueType(c.AccuInit())
		}
		appendBinding(out, c.AccuVar(), typ, off, start, end)
		return
	}
	iterType := ""
	if native.IsChecked() {
		iterType = elemTypeName(native, c.IterRange())
	}
	appendBinding(out, c.IterVar(), iterType, off, start, end)
	if c.HasIterVar2() {
		appendBinding(out, c.IterVar2(), iterType, off, start, end)
	}
}

// appendCallBinding records the variable bound by an unexpanded comprehension
// or bind macro call (its first argument). A bind's bound variable is typed
// from its value argument.
func (ix *Index) appendCallBinding(out *[]LocalBinding, native *celast.AST, content string, ro []int, off int, id int64, c celast.CallExpr) {
	fn := c.FunctionName()
	isBind := isBindCall(fn)
	if !isBind && !isComprehensionMacroNameQualified(fn) {
		return
	}
	args := c.Args()
	if len(args) == 0 || args[0].Kind() != celast.IdentKind {
		return
	}
	start, end := bindScopeSpan(native.SourceInfo(), content, ro, id)
	if start < 0 || start >= len(content) || end <= start {
		return
	}
	typ := ""
	if isBind && len(args) > 1 {
		typ = ix.bindingValueType(args[1])
	}
	appendBinding(out, args[0].AsIdent(), typ, off, start, end)
}

// appendBinding appends a binding when its name is non-empty and (when a cursor
// offset is given) its scope covers that offset.
func appendBinding(out *[]LocalBinding, name, typ string, off, start, end int) {
	if name == "" || (off >= 0 && (start > off || off >= end)) {
		return
	}
	*out = append(*out, LocalBinding{Name: name, TypeName: typ, Start: start, End: end})
}

// LocalBindingNamed returns the in-scope local binding named name at byte
// offset off, if any.
func (ix *Index) LocalBindingNamed(content string, off int, name string) (LocalBinding, bool) {
	for _, lb := range ix.localBindings(content, off) {
		if lb.Name == name {
			return lb, true
		}
	}
	return LocalBinding{}, false
}

// ResolveReceiverTypeAt resolves the CEL type name of a receiver expression that
// ends at the member-select dot offset dot, taking locally bound variables
// (cel.bind variables and comprehension iter/accu) into account in addition to
// the global variable index and a standalone compile. A receiver rooted at an
// in-scope local (e.g. `v` or `v.child`) is typed from that binding.
func (ix *Index) ResolveReceiverTypeAt(content string, dot int, recv string) string {
	if t := ix.ResolveReceiverType(recv); t != "" {
		return t
	}
	parts := strings.Split(recv, ".")
	lb, ok := ix.LocalBindingNamed(content, dot, parts[0])
	if !ok || lb.TypeName == "" {
		return ""
	}
	if len(parts) == 1 {
		return lb.TypeName
	}
	return ix.ChainTypeName(lb.TypeName, parts[1:])
}

// bindingValueType resolves the CEL type of a cel.bind value expression from an
// unchecked AST, so a bound variable is still typed when the surrounding
// document does not type-check (as is typical at a completion point).
func (ix *Index) bindingValueType(e celast.Expr) string {
	if e == nil {
		return ""
	}
	s, err := parser.Unparse(e, macroFreeInfo())
	if err != nil || s == "" {
		return ""
	}
	return ix.ResolveReceiverType(s)
}

// compileContent compiles content, falling back to a parsed (unchecked) AST when
// compilation fails but parsing succeeds, so comprehension-scope tracking still
// works for syntactically-valid-but-untyped expressions.
func (ix *Index) compileContent(content string) *cel.Ast {
	if ix.env == nil {
		return nil
	}
	if checked, iss := ix.env.Compile(content); iss == nil || iss.Err() == nil {
		return checked
	}
	if parsed, perr := ix.env.Parse(content); parsed != nil && (perr == nil || perr.Err() == nil) {
		return parsed
	}
	return nil
}

// macroFreeInfo returns an empty source-info used to unparse an expression that
// references no source text.
func macroFreeInfo() *celast.SourceInfo {
	return celast.NewSourceInfo(common.NewStringSource("", ""))
}

// bindScopeSpan returns the byte span [start, end) over which a comprehension
// (or unexpanded macro call) binds its variables: from the node's source start
// to the matching close paren.
func bindScopeSpan(info *celast.SourceInfo, content string, ro []int, id int64) (start, end int) {
	r, ok := info.GetOffsetRange(id)
	if !ok {
		return -1, -1
	}
	start = celtsource.ByteOffset(ro, int(r.Start))
	if start < 0 || start >= len(content) {
		return -1, -1
	}
	return start, macroScopeEndAt(content, start)
}

// macroScopeEndAt returns the byte index just past the `)` balancing the `(` at
// open, skipping strings and comments.
func macroScopeEndAt(content string, open int) int {
	depth := 0
	for i := open; i < len(content); i++ {
		switch {
		case content[i] == '\'' || content[i] == '"':
			i = celtsource.SkipString(content, i) - 1
		case content[i] == '/' && i+1 < len(content) && content[i+1] == '/':
			for i < len(content) && content[i] != '\n' {
				i++
			}
			i--
		case content[i] == '(':
			depth++
		case content[i] == ')':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(content)
}

// isBindCall reports whether an unexpanded call is cel.bind (ext.Bindings).
func isBindCall(name string) bool {
	return name == "cel.bind" || name == "bind"
}

// isBindComprehension reports whether a comprehension is the desugaring of
// cel.bind: its loop step is just the accumulator identity (a value is bound,
// not iterated).
func isBindComprehension(c celast.ComprehensionExpr) bool {
	step := c.LoopStep()
	return step != nil && step.Kind() == celast.IdentKind && step.AsIdent() == c.AccuVar()
}

// isComprehensionMacroNameQualified reports whether name (possibly qualified,
// e.g. "_._all_") is a standard comprehension macro, whose first argument is
// the iteration variable.
func isComprehensionMacroNameQualified(name string) bool {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[i+1:]
	}
	switch name {
	case "all", "exists", "exists_one", "filter", "map":
		return true
	}
	return false
}

// checkedTypeName returns the CEL type name of expression e from a checked AST,
// or "" when unavailable.
func checkedTypeName(native *celast.AST, e celast.Expr) string {
	if native == nil || e == nil {
		return ""
	}
	t := native.GetType(e.ID())
	if t == nil {
		return ""
	}
	return TypeName(t)
}

// elemTypeName returns the element type name of a list-typed expression e, or
// "" when e is not a typed list.
func elemTypeName(native *celast.AST, e celast.Expr) string {
	if native == nil || e == nil {
		return ""
	}
	t := native.GetType(e.ID())
	if t == nil || t.Kind() != celtypes.ListKind || len(t.Parameters()) == 0 {
		return ""
	}
	return TypeName(t.Parameters()[0])
}
