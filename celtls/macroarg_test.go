package celtls

import (
	"slices"
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common"
	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/parser"

	"github.com/udaltsovkdotru/celt/celtindex"
)

const (
	argVarName  = "foo"
	argMacro    = "matches_any"
	argCustomID = "customArg"
)

// fakeMacroBackend is a MacroCompletionBackend driven by a fixed completion set
// and a real macro-tracking env.
type fakeMacroBackend struct {
	completion []celtindex.CompletionItem
	env        *cel.Env
}

func (f fakeMacroBackend) Completion(string, int, int) []celtindex.CompletionItem {
	return f.completion
}

func (f fakeMacroBackend) TrackEnv() *cel.Env { return f.env }

// fakeMacroEnv builds an env registering a variable and a vararg macro, so a
// doc calling the macro compiles under it.
func fakeMacroEnv(t *testing.T) *cel.Env {
	t.Helper()
	noop := func(eh parser.ExprHelper, _ celast.Expr, args []celast.Expr) (celast.Expr, *common.Error) {
		if len(args) == 0 {
			return eh.NewCall(argMacro), nil
		}
		return eh.NewCall(argMacro, args...), nil
	}
	env, err := cel.NewEnv(
		cel.EnableMacroCallTracking(),
		cel.Variable(argVarName, cel.StringType),
		cel.Macros(cel.GlobalVarArgMacro(argMacro, noop)),
		cel.Function(argMacro,
			cel.Overload("matches_any_1", []*cel.Type{cel.DynType}, cel.BoolType),
			cel.Overload("matches_any_2", []*cel.Type{cel.DynType, cel.DynType}, cel.BoolType)),
	)
	if err != nil {
		t.Fatalf("fake env: %v", err)
	}
	return env
}

func item(label string) celtindex.CompletionItem {
	return celtindex.CompletionItem{Label: label, Kind: celtindex.KindVariable}
}

func labels(items []celtindex.CompletionItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Label)
	}
	return out
}

func assertLabels(t *testing.T, items []celtindex.CompletionItem, want []string) {
	t.Helper()
	if got := labels(items); !slices.Equal(got, want) {
		t.Errorf("completion items = %v, want %v", got, want)
	}
}

// TestMacroArgCompletionInside verifies that a cursor inside the named macro's
// argument list merges the provided argument items with the base completion and
// passes the identifier prefix to the provider.
func TestMacroArgCompletionInside(t *testing.T) {
	an := fakeMacroBackend{
		completion: []celtindex.CompletionItem{item(argVarName)},
		env:        fakeMacroEnv(t),
	}
	// content: `matches_any(foo)` — `(` at 11, `foo` at 12..14, `)` at 15.
	const content = argMacro + "(" + argVarName + ")"
	var gotPrefix string
	items := MacroArgCompletion(an, content, 0, 14, argMacro, func(prefix string) []celtindex.CompletionItem {
		gotPrefix = prefix
		return []celtindex.CompletionItem{item(argCustomID)}
	})
	if gotPrefix != "fo" {
		t.Errorf("provide prefix = %q, want %q", gotPrefix, "fo")
	}
	assertLabels(t, items, []string{argCustomID, argVarName})
}

// TestMacroArgCompletionOutside verifies that a cursor outside the named macro's
// arguments returns the base completion unchanged and does not call provide.
func TestMacroArgCompletionOutside(t *testing.T) {
	an := fakeMacroBackend{
		completion: []celtindex.CompletionItem{item(argVarName)},
		env:        fakeMacroEnv(t),
	}
	called := false
	items := MacroArgCompletion(an, argVarName, 0, 1, argMacro, func(string) []celtindex.CompletionItem {
		called = true
		return []celtindex.CompletionItem{item(argCustomID)}
	})
	if called {
		t.Error("provide called for a cursor outside the macro arguments")
	}
	assertLabels(t, items, []string{argVarName})
}

// TestMacroArgCompletionWrongMacro verifies that a different macro's argument
// list is not treated as the named macro's.
func TestMacroArgCompletionWrongMacro(t *testing.T) {
	an := fakeMacroBackend{
		completion: []celtindex.CompletionItem{item(argVarName)},
		env:        fakeMacroEnv(t),
	}
	called := false
	items := MacroArgCompletion(an, argMacro+"("+argVarName+")", 0, 14, "other", func(string) []celtindex.CompletionItem {
		called = true
		return []celtindex.CompletionItem{item(argCustomID)}
	})
	if called {
		t.Error("provide called for a different macro name")
	}
	assertLabels(t, items, []string{argVarName})
}

// TestMacroArgCompletionDedupe verifies a provided item sharing a label with a
// base item is collapsed to a single entry.
func TestMacroArgCompletionDedupe(t *testing.T) {
	an := fakeMacroBackend{
		completion: []celtindex.CompletionItem{item(argVarName)},
		env:        fakeMacroEnv(t),
	}
	items := MacroArgCompletion(an, argMacro+"("+argVarName+")", 0, 14, argMacro, func(string) []celtindex.CompletionItem {
		return []celtindex.CompletionItem{item(argVarName), item(argCustomID)}
	})
	assertLabels(t, items, []string{argCustomID, argVarName})
}
