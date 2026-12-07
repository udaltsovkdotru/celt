package celtls

import (
	"fmt"
	"strings"

	"github.com/udaltsovkdotru/celt/celtfmt"
	"github.com/udaltsovkdotru/celt/celtindex"
)

// This file renders the celtindex documentation model to the markdown the LSP
// hover and completion surfaces present. It is the only place that turns the
// structured docs into display text; celtindex stays data-only and the linter
// produces no rendered text.

// LookupDoc renders the documentation for the identifier name, dispatching by
// its role (macro, function, variable, enum, enum value, field) and scoping
// member functions to a list receiver's element type. It returns "" when name
// is not a documented identifier.
func LookupDoc(ix *celtindex.Index, name, receiverElem string) string {
	if m, ok := ix.Macro(name); ok {
		return renderMacro(&m)
	}
	if f, ok := ix.Function(name); ok {
		return renderFunction(f, receiverElem)
	}
	if v, ok := ix.Variable(name); ok {
		return RenderVariable(v)
	}
	if e, ok := ix.Enum(name); ok {
		return renderEnum(e)
	}
	if ev, ok := ix.EnumValue(name); ok {
		return renderEnumValue(ev)
	}
	if f, ok := ix.Field(name); ok {
		return RenderField(&f)
	}
	return ""
}

// RenderVariable renders a variable's signature and description as markdown.
func RenderVariable(v celtindex.Variable) string {
	return codeBlock(fmt.Sprintf("var %s %s", v.Name, v.Type), v.Desc)
}

func renderFunction(f celtindex.Function, receiverElem string) string {
	overloads := filterOverloads(f.Overloads, receiverElem)
	sigs := make([]string, 0, len(overloads))
	for i := range overloads {
		sigs = append(sigs, overloadSignature(&overloads[i], f.Name))
	}
	return codeBlock(strings.Join(sigs, "\n"), f.Desc) + renderExamples(OverloadExamples(overloads))
}

// OverloadExamples collects the examples declared across the given overloads,
// deduplicated and preserving order.
func OverloadExamples(overloads []celtindex.Overload) []string {
	seen := map[string]bool{}
	var out []string
	for _, o := range overloads {
		for _, ex := range o.Examples {
			if !seen[ex] {
				seen[ex] = true
				out = append(out, ex)
			}
		}
	}
	return out
}

func overloadSignature(o *celtindex.Overload, name string) string {
	if o.ReceiverType != "" {
		return fmt.Sprintf("func (%s) %s(%s) %s", o.ReceiverType, name, strings.Join(o.ArgTypes, ", "), o.ResultType)
	}
	return fmt.Sprintf("func %s(%s) %s", name, strings.Join(o.ArgTypes, ", "), o.ResultType)
}

// filterOverloads narrows overloads to those matching a list receiver's element
// type, falling back to all overloads when none matches or receiverElem is
// empty.
func filterOverloads(overloads []celtindex.Overload, receiverElem string) []celtindex.Overload {
	if receiverElem == "" {
		return overloads
	}
	var out []celtindex.Overload
	for _, o := range overloads {
		if o.ReceiverElem == receiverElem {
			out = append(out, o)
		}
	}
	if len(out) > 0 {
		return out
	}
	return overloads
}

func renderEnum(e celtindex.Enum) string {
	return codeBlock(enumBlock(e.Short, e.Values), e.Desc)
}

func renderEnumValue(v celtindex.EnumValue) string {
	return codeBlock(fmt.Sprintf("type %s int\n\nconst %s %s = %d", v.EnumShort, v.Name, v.EnumShort, v.Number), v.Desc)
}

// RenderField renders a field as a struct member and its description as
// markdown.
func RenderField(f *celtindex.Field) string {
	typ := f.Type
	if f.Repeated {
		typ = "[]" + typ
	}
	sig := fmt.Sprintf("type %s struct {\n    %s %s", celtindex.ShortTypeName(f.TypeName), f.Name, typ)
	if f.More {
		sig += "\n    // ..."
	}
	sig += "\n}"
	return codeBlock(sig, f.Desc)
}

func renderMacro(m *celtindex.Macro) string {
	var b strings.Builder
	fmt.Fprintf(&b, "macro %#q", m.Name)
	if sig := MacroSignature(m); sig != "" {
		fmt.Fprintf(&b, "\n\n%s", sig)
	}
	if m.Desc != "" {
		fmt.Fprintf(&b, "\n\n%s", m.Desc)
	}
	b.WriteString(renderExamples(m.Examples))
	return b.String()
}

// MacroSignature renders a macro's call form from its receiver style, arity
// and var-arg flag. CEL macros carry no typed receiver/argument/result types,
// so the form is generic: each argument position is "aN" and a var-arg macro
// ends in "...". This is a display concern, so it lives here rather than in the
// data-only index.
func MacroSignature(m *celtindex.Macro) string {
	var parts []string
	for i := range m.ArgCount {
		parts = append(parts, fmt.Sprintf("a%d", i+1))
	}
	if m.VarArg {
		parts = append(parts, "...")
	}
	sig := m.Name + "(" + strings.Join(parts, ", ") + ")"
	if m.ReceiverStyle {
		sig = "recv." + sig
	}
	return sig
}

// renderExamples renders a set of examples as a single ```cel block under a
// bold "Examples:" label, or "" when there are no examples.
func renderExamples(examples []string) string {
	if len(examples) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n**Examples:**\n```cel\n")
	b.WriteString(strings.Join(examples, "\n"))
	b.WriteString("\n```")
	return b.String()
}

// RenderMacroCall renders a macro invocation: its name, result type, the
// macro's description and (when it has a distinct textual form) its expansion.
func RenderMacroCall(name, resultType, expansion, desc string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "macro %#q", name)
	if resultType != "" && resultType != celtindex.DynTypeName {
		fmt.Fprintf(&b, " → %s", resultType)
	}
	if desc != "" {
		b.WriteString("\n\n")
		b.WriteString(desc)
	}
	if expansion != "" {
		b.WriteString("\n\nexpands to:\n")
		b.WriteString("```cel\n")
		b.WriteString(expansion)
		b.WriteString("\n```")
	}
	return b.String()
}

// FormatMacroExpansion pretty-prints a macro's desugared CEL with the given
// celtfmt config, falling back to the raw unparsed form when the formatter
// cannot handle it (e.g. a construct it does not yet preserve).
func FormatMacroExpansion(expansion string, cfg celtfmt.Config) string {
	if expansion == "" {
		return expansion
	}
	if formatted, err := celtfmt.FormatExpr(expansion, cfg); err == nil && formatted != "" {
		return formatted
	}
	return expansion
}

// enumBlock renders an enum's const block, aligning value names so the
// declaration is readable.
func enumBlock(name string, values []celtindex.EnumValue) string {
	width := 0
	for _, v := range values {
		if len(v.Name) > width {
			width = len(v.Name)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "type %s int\n\nconst (\n", name)
	for _, v := range values {
		fmt.Fprintf(&b, "    %-*s %s = %d\n", width, v.Name, name, v.Number)
	}
	b.WriteString(")")
	return b.String()
}

// codeBlock wraps a signature and description in a Go-markdown code block.
func codeBlock(sig, desc string) string {
	s := fmt.Sprintf("```go\n%s\n```", sig)
	if desc != "" {
		s += "\n\n" + desc
	}
	return s
}
