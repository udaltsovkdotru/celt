// The completion engine. Given a position in a document it computes the set of
// candidate symbols (the "index items") the cursor could be completing: global
// top-level identifiers, the members of a receiver expression, and locally
// bound comprehension/cel.bind variables in scope. It lives here so both the
// LSP server (completions) and the linter (suggestions) can drive it; each
// layer turns the index items into its own presentation (documentation, insert
// text).
package celtindex

import (
	"sort"
	"strings"

	"github.com/udaltsovkdotru/celt/celtsource"
)

// CompletionItem is a candidate symbol at a cursor position. It carries the
// resolved symbol (a *Variable, *Function, *Macro, *Enum, *EnumValue or *Field)
// directly, so consumers can render or use it without re-looking it up, plus
// the receiver's element type used to scope member functions.
type CompletionItem struct {
	Label        string
	Kind         Kind
	ReceiverElem string
	Symbol       any
	// LocalType is the declared type of a locally bound comprehension variable,
	// which has no index symbol.
	LocalType string
}

// minTopLevelPrefix is the minimum identifier length before top-level symbols
// are offered, to avoid a noisy list after a single keystroke. Member
// completion has no such threshold.
const minTopLevelPrefix = 2

// Completion returns the candidate symbols at line/char in content.
func (ix *Index) Completion(content string, line, char int) []CompletionItem {
	if ix == nil || ix.env == nil {
		return nil
	}
	off, lineStart, _, ok := celtsource.LineByteColOffset(content, line, char)
	if !ok {
		return nil
	}
	tokStart := off
	for tokStart > lineStart && celtsource.IsIdentByte(content[tokStart-1]) {
		tokStart--
	}
	prefix := content[tokStart:off]

	dot := -1
	if tokStart > lineStart && content[tokStart-1] == '.' {
		dot = tokStart - 1
	} else if tokStart == off && off > lineStart && content[off-1] == '.' {
		dot = off - 1
	}
	var out []CompletionItem
	if dot >= 0 {
		out = ix.memberItems(content, lineStart, dot, prefix)
	} else if len(prefix) >= minTopLevelPrefix {
		out = ix.topLevel(prefix)
	}
	// Locally bound variables (cel.bind variables and comprehension iter/accu
	// variables) are in scope only within their binding, so they are offered
	// alongside the global and member candidates when the cursor is inside that
	// scope.
	for _, lb := range ix.localBindings(content, off) {
		out = append(out, CompletionItem{Label: lb.Name, Kind: KindVariable, LocalType: lb.TypeName})
	}
	return dedupeItems(out)
}

// topLevel returns the global top-level identifiers matching prefix.
func (ix *Index) topLevel(prefix string) []CompletionItem {
	var out []CompletionItem
	for _, c := range ix.candidates {
		switch c.Kind {
		case KindVariable, KindMacro, KindEnum, KindValue:
			if it, ok := ix.item(c, prefix, "", ""); ok {
				out = append(out, it)
			}
		}
	}
	return dedupeItems(out)
}

// memberItems returns the members of the receiver expression preceding the
// member-select dot at dot, matching prefix.
func (ix *Index) memberItems(content string, lineStart, dot int, prefix string) []CompletionItem {
	recv, ok := ReceiverTextBefore(content, lineStart, dot)
	if !ok {
		return nil
	}
	var cands []Candidate
	recvType := ix.ResolveReceiverTypeAt(content, dot, recv)
	if recvType != "" {
		cands = ix.TypeMembers(recvType)
		if cands == nil {
			if _, c := ix.MemberCandidates(recvType); c != nil {
				cands = c
			}
		}
	}
	if cands == nil {
		_, cands = ix.MemberCandidatesPath(recv)
	}
	// Function receivers (list/string fields) are keyed by their bare field
	// name, so scope member-function completion by the last path segment (e.g.
	// the list<string> functions of `w.tags`).
	recvElem := ix.ReceiverElem(lastSegment(recv))
	if cands == nil {
		cands = ix.FnCands(lastSegment(recv))
	}
	var out []CompletionItem
	for _, c := range cands {
		if it, ok := ix.item(c, prefix, recvElem, recvType); ok {
			out = append(out, it)
		}
	}
	return dedupeItems(out)
}

func (ix *Index) item(c Candidate, prefix, receiverElem, receiverType string) (CompletionItem, bool) {
	if prefix != "" && !strings.HasPrefix(c.Name, prefix) {
		return CompletionItem{}, false
	}
	it := CompletionItem{Label: c.Name, Kind: c.Kind, ReceiverElem: receiverElem}
	switch c.Kind {
	case KindVariable:
		it.Symbol = ix.variables[c.Name]
	case KindFunction:
		it.Symbol = ix.functions[c.Name]
	case KindMacro:
		if ms := ix.macros[c.Name]; len(ms) > 0 {
			it.Symbol = ms[0]
		}
	case KindEnum:
		it.Symbol = ix.enumFor(c.Name)
	case KindValue:
		it.Symbol = ix.enumValueByName(c.Name)
	case KindField:
		if m := ix.messageFor(receiverType); m != nil {
			if f, ok := ix.fields[m.FullName+"."+c.Name]; ok {
				it.Symbol = f
			}
		} else {
			it.Symbol = ix.fieldByName(c.Name)
		}
	}
	return it, true
}

// ResolveReceiverType returns the CEL type name of a receiver expression,
// resolving a dotted path via the index and falling back to compiling the
// expression (which handles indexed/complex receivers such as `[person][0]`).
func (ix *Index) ResolveReceiverType(recv string) string {
	if t := ix.ReceiverTypeName(recv); t != "" {
		return t
	}
	if ix.env == nil {
		return ""
	}
	ast, iss := ix.env.Compile(recv)
	if iss != nil && iss.Err() != nil || ast == nil {
		return ""
	}
	return TypeName(ast.OutputType())
}

// lastSegment returns the final dot-separated component of a receiver path.
func lastSegment(path string) string {
	if i := strings.LastIndexByte(path, '.'); i >= 0 {
		return path[i+1:]
	}
	return path
}

// ReceiverTextBefore returns the CEL receiver expression text immediately
// preceding a member-select dot at dot, e.g. "person", "a.child", or
// "[person][0]". It reports false when no receiver precedes the dot.
func ReceiverTextBefore(content string, lineStart, dot int) (string, bool) {
	i := dot - 1
	for i >= lineStart && celtsource.IsSpace(content[i]) {
		i--
	}
	if i < lineStart {
		return "", false
	}
	var start int
	depth := 0
	for j := i; j >= lineStart; j-- {
		c := content[j]
		switch c {
		case ']', ')', '}':
			depth++
		case '[', '(', '{':
			if depth > 0 {
				depth--
			} else {
				start = j
				return strings.TrimSpace(content[start:dot]), true
			}
		default:
			if depth == 0 && (celtsource.IsSpace(c) || isMemberBoundary(c)) {
				start = j + 1
				return strings.TrimSpace(content[start:dot]), true
			}
		}
	}
	recv := strings.TrimSpace(content[lineStart:dot])
	if recv == "" {
		return "", false
	}
	return recv, true
}

// isMemberBoundary reports whether c ends a receiver expression at the top
// level (an operator, separator, or grouping/collection delimiter).
func isMemberBoundary(c byte) bool {
	switch c {
	case ',', ';', '=', '!', '<', '>', '+', '-', '*', '/', '%', '&', '|', '^', '?', ':', '(', '{':
		return true
	}
	return false
}

// dedupeItems drops duplicate labels and sorts by label for a stable order.
func dedupeItems(items []CompletionItem) []CompletionItem {
	seen := map[string]bool{}
	var out []CompletionItem
	for _, it := range items {
		if seen[it.Label] {
			continue
		}
		seen[it.Label] = true
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}
