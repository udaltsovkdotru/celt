// Hover resolution: the LSP hover surface that turns a position in a document
// into markdown documentation by querying the analyzer's index. It lives in
// the LSP package, not the linter — the linter has no concept of hover. The
// shared receiver/local-binding resolution primitives come from celtindex;
// only the hover-specific orchestration and helpers are here.
package celtls

import (
	"cel.dev/cel-go/cel"

	"github.com/udaltsovkdotru/celt/celtfmt"
	"github.com/udaltsovkdotru/celt/celtindex"
	"github.com/udaltsovkdotru/celt/celtlint"
	"github.com/udaltsovkdotru/celt/celtsource"
)

// HoverBackend is what hover needs from the analysis backend: the environment,
// the index (which carries the shared local-binding and receiver-resolution
// primitives), and the format config.
type HoverBackend interface {
	Env() *cel.Env
	TrackEnv() *cel.Env
	Index() *celtindex.Index
	FormatConfig() celtfmt.Config
}

// Hover returns the markdown documentation for the identifier at the given
// line and character, or "" when nothing is documented there.
func Hover(an HoverBackend, content string, line, char int) string {
	ix := an.Index()
	if ix == nil {
		return ""
	}
	off, lineStart, _, ok := celtsource.LineByteColOffset(content, line, char)
	if !ok {
		return ""
	}
	name, ok := IdentifierAt(content, line, char)
	if !ok {
		return ""
	}
	if isMacro(an, name) {
		if mc, ok := macroCallAtCursor(an, content, line, char); ok {
			desc, _ := ix.Macro(name)
			return RenderMacroCall(mc.Name, mc.ResultType, FormatMacroExpansion(mc.Expansion, an.FormatConfig()), desc.Desc)
		}
	}
	// The token must be a genuine identifier reference: text inside a string
	// literal is not one, and a locally bound variable (cel.bind variable or
	// comprehension iter/accu, which shadows any same-named global) surfaces its
	// own type rather than the global's documentation.
	if insideString(content, off) {
		return ""
	}
	if lb, ok := an.Index().LocalBindingNamed(content, off, name); ok {
		return RenderVariable(celtindex.Variable{Name: lb.Name, Type: lb.TypeName})
	}
	// Field hover is resolved by the receiver's type so fields sharing a bare
	// name across messages (Person.name vs Company.name) don't collide, and
	// indexed/complex receivers (`[person][0]`) resolve to the element type.
	if dot := receiverDotAt(content, lineStart, off); dot >= 0 {
		if recv, ok := celtindex.ReceiverTextBefore(content, lineStart, dot); ok {
			if t := an.Index().ResolveReceiverTypeAt(content, dot, recv); t != "" {
				if f, ok := ix.FieldFor(t, name); ok {
					return RenderField(&f)
				}
			}
		}
	}
	return LookupDoc(ix, name, receiverElemAt(an, content, line, char))
}

// IdentifierAt returns the identifier that begins at (or spans) the given line
// and byte column, and whether one is present.
func IdentifierAt(content string, line, char int) (string, bool) {
	off, lineStart, lineEnd, ok := celtsource.LineByteColOffset(content, line, char)
	if !ok {
		return "", false
	}
	if off >= lineEnd || !celtsource.IsIdentByte(content[off]) {
		return "", false
	}
	start, end := off, off
	for start > lineStart && celtsource.IsIdentByte(content[start-1]) {
		start--
	}
	for end < lineEnd && celtsource.IsIdentByte(content[end]) {
		end++
	}
	return content[start:end], true
}

// insideString reports whether byte offset off lies inside a string literal.
func insideString(content string, off int) bool {
	i := 0
	for i < off && i < len(content) {
		c := content[i]
		if c == '"' || c == '\'' {
			next := celtsource.SkipString(content, i)
			if off < next {
				return true
			}
			i = next
			continue
		}
		i++
	}
	return false
}

// receiverDotAt returns the byte offset of the '.' that begins the member
// access ending at (or after) off, or -1 when the cursor is not on a field
// select's receiver position. lineStart bounds the current line.
func receiverDotAt(content string, lineStart, off int) int {
	i := off
	for i > lineStart && celtsource.IsIdentByte(content[i-1]) {
		i--
	}
	if i <= lineStart || content[i-1] != '.' {
		return -1
	}
	return i - 1
}

// isMacro reports whether name is registered as a macro in the env.
func isMacro(an HoverBackend, name string) bool {
	for _, m := range an.Env().Macros() {
		if m.Function() == name {
			return true
		}
	}
	return false
}

// macroCallAtCursor compiles content and resolves the macro invocation whose
// source range contains the cursor, if any. The compile uses the tracking env
// (which records macro calls) so the expansion is recoverable.
func macroCallAtCursor(an HoverBackend, content string, line, char int) (*celtlint.MacroCall, bool) {
	off, _, _, ok := celtsource.LineByteColOffset(content, line, char)
	if !ok {
		return nil, false
	}
	env := an.TrackEnv()
	ast, iss := env.Compile(content)
	if iss != nil && iss.Err() != nil {
		return nil, false
	}
	return celtlint.MacroCallAt(ast.NativeRep(), celtsource.RuneOffsets(content), content, env, off)
}

// receiverElemAt returns the element type of the field immediately preceding a
// member-select dot at the cursor, if any.
func receiverElemAt(an HoverBackend, content string, line, char int) string {
	off, lineStart, _, ok := celtsource.LineByteColOffset(content, line, char)
	if !ok {
		return ""
	}
	i := off
	for i > lineStart && celtsource.IsIdentByte(content[i-1]) {
		i--
	}
	if i < lineStart+1 || content[i-1] != '.' {
		return ""
	}
	j := i - 2
	for j >= lineStart && celtsource.IsIdentByte(content[j]) {
		j--
	}
	field := content[j+1 : i-1]
	if field == "" {
		return ""
	}
	return an.Index().ReceiverElem(field)
}
