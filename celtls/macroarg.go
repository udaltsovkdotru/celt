package celtls

import (
	"sort"

	"cel.dev/cel-go/cel"

	"github.com/udaltsovkdotru/celt/celtindex"
	"github.com/udaltsovkdotru/celt/celtlint"
	"github.com/udaltsovkdotru/celt/celtsource"
)

// MacroCompletionBackend is the analysis surface MacroArgCompletion needs: the
// base completion engine and the macro-tracking environment used to resolve the
// macro invocation under the cursor. The real celtlint.Analyzer satisfies it.
type MacroCompletionBackend interface {
	Completion(content string, line, char int) []celtindex.CompletionItem
	TrackEnv() *cel.Env
}

// MacroArgCompletion detects the cursor inside the argument list of the named
// macro and returns the consumer-provided argument completions (via provide)
// merged with the backend's base completion result. provide is called with the
// identifier prefix at the cursor so the consumer can filter its own data
// source. When the cursor is not inside the named macro's arguments (or the
// macro cannot be resolved), the base completion is returned unchanged. Merged
// items are deduplicated by label, keeping the base item.
func MacroArgCompletion(an MacroCompletionBackend, content string, line, char int,
	macroName string, provide func(prefix string) []celtindex.CompletionItem) []celtindex.CompletionItem {
	base := an.Completion(content, line, char)
	off, _, _, ok := celtsource.LineByteColOffset(content, line, char)
	if !ok {
		return base
	}
	mc, ok := macroCallNamed(an, content, off, macroName)
	if !ok || !insideMacroArgs(content, mc, off) {
		return base
	}
	merged := make([]celtindex.CompletionItem, 0, len(base))
	merged = append(merged, base...)
	merged = append(merged, provide(macroArgPrefix(content, off))...)
	return dedupeByLabel(merged)
}

// macroCallNamed compiles content with the tracking env and resolves the
// macro invocation spanning off, reporting whether it is the named macro.
func macroCallNamed(an MacroCompletionBackend, content string, off int, name string) (*celtlint.MacroCall, bool) {
	env := an.TrackEnv()
	if env == nil {
		return nil, false
	}
	ast, iss := env.Compile(content)
	if iss != nil && iss.Err() != nil {
		return nil, false
	}
	mc, ok := celtlint.MacroCallAt(ast.NativeRep(), celtsource.RuneOffsets(content), content, env, off)
	if !ok || mc.Name != name {
		return nil, false
	}
	return mc, true
}

// insideMacroArgs reports whether byte offset off lies strictly inside the
// macro call's argument list: after the opening paren and before the closing
// paren (mc.End is exclusive, pointing just past the closing paren).
func insideMacroArgs(content string, mc *celtlint.MacroCall, off int) bool {
	if off < mc.Offset || off >= mc.End {
		return false
	}
	for i := mc.Offset; i < mc.End; i++ {
		if content[i] == '(' {
			return off > i
		}
	}
	return false
}

// macroArgPrefix returns the identifier being typed at off (scanning back over
// identifier bytes) when the cursor is inside the macro's argument list.
func macroArgPrefix(content string, off int) string {
	if off <= 0 || off > len(content) {
		return ""
	}
	// The cursor is one past the last typed byte; if it sits on an identifier
	// byte the user is completing within it, scan back over all ident bytes.
	start := celtsource.IdentStart(content, off)
	return content[start:off]
}

// dedupeByLabel drops later items that share a label, keeping the first.
func dedupeByLabel(items []celtindex.CompletionItem) []celtindex.CompletionItem {
	seen := map[string]bool{}
	out := make([]celtindex.CompletionItem, 0, len(items))
	for _, it := range items {
		if seen[it.Label] {
			continue
		}
		seen[it.Label] = true
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}
