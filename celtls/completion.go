package celtls

import (
	"fmt"
	"strings"

	"github.com/udaltsovkdotru/celt/celtindex"
)

// This file turns the index's completion items (which carry a resolved
// celtindex symbol) into the LSP completion presentation: documentation and
// insert text. Rendering lives here, in the LSP layer, never in the linter.

// completionDoc renders the documentation for a suggestion from its carried
// symbol (no re-lookup needed), falling back to a name lookup only for items
// without a symbol (e.g. cel constants).
func completionDoc(ix *celtindex.Index, it *celtindex.CompletionItem) string {
	if it.LocalType != "" {
		return RenderVariable(celtindex.Variable{Name: it.Label, Type: it.LocalType})
	}
	if it.Symbol != nil {
		if d := renderSymbol(it.Symbol, it.ReceiverElem); d != "" {
			return d
		}
	}
	return LookupDoc(ix, it.Label, it.ReceiverElem)
}

// renderSymbol renders a resolved celtindex symbol's documentation.
func renderSymbol(sym any, receiverElem string) string {
	switch s := sym.(type) {
	case *celtindex.Variable:
		return RenderVariable(*s)
	case *celtindex.Function:
		return renderFunction(*s, receiverElem)
	case *celtindex.Macro:
		return renderMacro(*s)
	case *celtindex.Enum:
		return renderEnum(*s)
	case *celtindex.EnumValue:
		return renderEnumValue(*s)
	case *celtindex.Field:
		return RenderField(s)
	}
	return ""
}

// completionInsertText returns the insert text for a function suggestion — a
// call with an argument placeholder when the matching overload takes arguments,
// a bare call otherwise — and whether it uses snippet syntax.
func completionInsertText(it *celtindex.CompletionItem) (string, bool) {
	f, ok := it.Symbol.(*celtindex.Function)
	if !ok || len(f.Overloads) == 0 {
		return "", false
	}
	// Choose the overload matching the receiver's element type (e.g. the
	// list<int> overload of `pick` for `w.numbers`) rather than always the
	// first declared overload, so the argument placeholder matches the
	// completion that would actually be inserted.
	overloads := filterOverloads(f.Overloads, it.ReceiverElem)
	if len(overloads) == 0 {
		return "", false
	}
	if fnArgsNonEmpty(overloadSignature(&overloads[0], it.Label)) {
		return fmt.Sprintf("%s($0)", it.Label), true
	}
	return fmt.Sprintf("%s()", it.Label), false
}

func fnArgsNonEmpty(sig string) bool {
	recvClose := strings.IndexByte(sig, ')')
	if recvClose < 0 {
		return false
	}
	argsOpen := strings.IndexByte(sig[recvClose:], '(')
	if argsOpen < 0 {
		return false
	}
	argsOpen += recvClose
	argsClose := strings.IndexByte(sig[argsOpen:], ')')
	if argsClose < 0 {
		return false
	}
	argsClose += argsOpen
	return strings.TrimSpace(sig[argsOpen+1:argsClose]) != ""
}
