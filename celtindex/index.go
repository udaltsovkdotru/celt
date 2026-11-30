// Package celtindex is the public name/member/type index of a CEL environment.
// It records the identifiers the environment makes visible and how they relate:
// variables, functions, macros, enums and enum values, message fields and their
// presence kinds. Each kind is stored as a struct (see the per-kind structs at
// the end of this file) in a map keyed by its qualified name, carrying both
// structure (types, members, presence) and documentation (descriptions,
// signatures). The maps are never handed out;
// consumers read them through the query methods (Candidates, MemberCandidates,
// TypeMembers, FieldPresence, ...) and the read-only getters (Variable, Function,
// Enum, FieldFor, ...). Rendering the structs to text is a separate concern that
// lives in the consuming layer (celtlint, celtls). The index has no rules and no
// fuzzy/spell logic (that lives in pkg/celtspell).
package celtindex

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common"
	"cel.dev/cel-go/common/decls"
	celtypes "cel.dev/cel-go/common/types"
	celref "cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/parser"

	descriptorpb "google.golang.org/protobuf/types/descriptorpb"
)

// Kind classifies an index candidate (the role a name plays in the env).
type Kind string

const (
	KindField    Kind = "field"
	KindFunction Kind = "function"
	KindValue    Kind = "value"
	KindMacro    Kind = "macro"
	KindVariable Kind = "variable"
	KindEnum     Kind = "enum"
)

// Candidate is a name the environment makes visible, together with the role it
// plays. The misspell rule and the LSP completion engine both consume the
// candidate set.
type Candidate struct {
	Name string
	Kind Kind
}

// MemberKind identifies what kind of members an identifier has, driving member
// completion and misspell suggestions.
type MemberKind int

const (
	MemberNone MemberKind = iota
	MemberEnumValue
	MemberObjField
	MemberFunction
)

// PresenceKind identifies why a field may be absent (and thus benefits from a
// has() guard). Multiple kinds can apply to one field; the optional-fields lint
// rule configures which kinds require a guard.
type PresenceKind uint8

const (
	// PresenceProto3Value marks every singular proto3 field: in proto3 any
	// field may be unset, and `optional` is only an explicit-presence marker.
	PresenceProto3Value PresenceKind = 1 << iota
	// PresenceProto3Optional marks fields declared with the proto3 `optional`
	// keyword.
	PresenceProto3Optional
	// PresenceProto2Existence marks proto2 optional fields, which carry
	// explicit presence (existence) tracking.
	PresenceProto2Existence
	// PresenceGoNilable marks fields of a native Go type whose kind is nilable
	// (pointer, map, slice, interface, chan, func), i.e. has() is available.
	PresenceGoNilable
)

var celConstants = []Candidate{
	{Name: "true", Kind: KindValue},
	{Name: "false", Kind: KindValue},
	{Name: "null", Kind: KindValue},
}

// Index is the structural + documentation index of an environment. Each kind of
// symbol is stored in a map keyed by its qualified name. It is built once per
// environment with Build and shared by the analyzer and the LSP server.
type Index struct {
	env        *cel.Env              // retained for compile-backed resolution (completion, receiver typing)
	variables  map[string]*Variable  // name -> variable
	functions  map[string]*Function  // name -> function
	macros     map[string][]*Macro   // name -> macro (a name may declare several arities)
	enums      map[string]*Enum      // fully-qualified name -> enum
	enumValues map[string]*EnumValue // "EnumFull.Value" -> value
	fields     map[string]*Field     // "Type.field" -> field
	messages   map[string]*Message   // fully-qualified name -> message

	// Candidates in declaration order, for Candidates() and misspell ranking.
	candidates []Candidate
	// candidateNames dedupes candidates by name (first kind wins).
	candidateNames map[string]bool
	// namespaces are dotted qualifiers (package prefixes and `cel`) that are
	// known names but not symbols; they resolve as receivers but aren't offered
	// as misspell candidates.
	namespaces map[string]bool
}

// Build indexes an environment, producing the per-kind struct maps. Native
// types are resolved via the env's type provider, descriptor-backed proto types
// via fdset (which may be nil), and descriptions come from both.
func Build(env *cel.Env, fdset *descriptorpb.FileDescriptorSet) *Index {
	ix := &Index{
		env:            env,
		variables:      map[string]*Variable{},
		functions:      map[string]*Function{},
		macros:         map[string][]*Macro{},
		enums:          map[string]*Enum{},
		enumValues:     map[string]*EnumValue{},
		fields:         map[string]*Field{},
		messages:       map[string]*Message{},
		candidateNames: map[string]bool{},
		namespaces:     map[string]bool{},
	}
	ix.indexEnv(env)
	ix.indexDescriptor(fdset)
	// Any top-level variable typed as a message gets its fields resolved so that
	// member access and has() analysis work for every object-typed variable, not
	// just one fixed variable. Descriptor-backed messages are already indexed;
	// native Go structs are resolved through the env's type provider.
	if env != nil {
		provider := env.CELTypeProvider()
		for _, v := range env.Variables() {
			t := v.Type()
			if t == nil || t.Kind() != celtypes.StructKind {
				continue
			}
			tn := t.TypeName()
			if _, ok := ix.messages[tn]; !ok && provider != nil {
				ix.resolveNative(tn, provider)
			}
		}
	}
	return ix
}

// indexEnv indexes functions, macros, variables and constants from the CEL
// environment.
func (ix *Index) indexEnv(env *cel.Env) {
	if env == nil {
		return
	}
	for name, fd := range env.Functions() {
		if !IsUserIdent(name) {
			continue
		}
		if f := docForFunction(name, fd); len(f.Overloads) > 0 {
			ix.functions[name] = &f
			ix.add(name, KindFunction)
		}
	}
	// The `cel` namespace is reserved by cel-go for standard macros such as
	// `cel.bind` (ext.Bindings) and `cel.@inline`. It is a namespace qualifier,
	// not a free identifier, so it is indexed as a known name.
	ix.namespaces["cel"] = true
	for _, m := range env.Macros() {
		if name := m.Function(); IsUserIdent(name) {
			desc, examples := macroDoc(m)
			ix.macros[name] = append(ix.macros[name], &Macro{
				Name:          name,
				Desc:          desc,
				ReceiverStyle: m.IsReceiverStyle(),
				ArgCount:      m.ArgCount(),
				VarArg:        strings.Contains(m.MacroKey(), ":*:"),
				Examples:      examples,
			})
			ix.add(name, KindMacro)
		}
	}
	for _, v := range env.Variables() {
		if name := v.Name(); IsUserIdent(name) {
			ix.variables[name] = &Variable{Name: name, Type: TypeName(v.Type()), Desc: v.Description()}
			ix.add(name, KindVariable)
		}
	}
	for _, c := range celConstants {
		ix.add(c.Name, c.Kind)
	}
}

// add records a candidate by name (deduped; the first kind wins), mirroring the
// flat CEL identifier namespace.
func (ix *Index) add(name string, kind Kind) {
	if name == "" || !IsUserIdent(name) {
		return
	}
	if ix.candidateNames[name] {
		return
	}
	ix.candidateNames[name] = true
	ix.candidates = append(ix.candidates, Candidate{Name: name, Kind: kind})
}

// indexDescriptor walks the FileDescriptorSet, indexing messages (with fields
// and presence) and enums (with values), including their source comments.
func (ix *Index) indexDescriptor(fdset *descriptorpb.FileDescriptorSet) {
	if fdset == nil {
		return
	}
	for _, f := range fdset.GetFile() {
		pkg := f.GetPackage()
		ix.indexNamespaces(pkg)
		locations := f.GetSourceCodeInfo().GetLocation()
		isProto3 := f.GetSyntax() == "proto3"
		for ei, e := range f.GetEnumType() {
			ix.indexEnum(locations, []int32{fileEnumType, int32(ei)}, pkg, e)
		}
		for mi, m := range f.GetMessageType() {
			ix.indexMessage(pkg, "", m, locations, []int32{fileMessageType, int32(mi)}, isProto3)
		}
	}
}

// indexNamespaces registers every proper `.`-separated prefix of name as a
// namespace qualifier.
func (ix *Index) indexNamespaces(name string) {
	for i := range len(name) {
		if name[i] == '.' && i > 0 {
			ix.namespaces[name[:i]] = true
		}
	}
}

// indexEnum indexes one enum type and its values. full is the fully-qualified
// name of the enclosing message, or the package for a top-level enum.
func (ix *Index) indexEnum(locations []*descriptorpb.SourceCodeInfo_Location, path []int32, full string, e *descriptorpb.EnumDescriptorProto) {
	enumFull := qualify(full, e.GetName())
	enumDesc := ""
	if loc := matchLocation(locations, path); loc != nil {
		enumDesc = fieldComment(loc)
	}
	vals := make([]EnumValue, 0, len(e.GetValue()))
	for vi, v := range e.GetValue() {
		valDesc := ""
		if loc := matchLocation(locations, appendPath(path, enumValueField, int32(vi))); loc != nil {
			valDesc = fieldComment(loc)
		}
		ev := EnumValue{Name: v.GetName(), Number: v.GetNumber(), EnumShort: e.GetName(), Desc: valDesc}
		ix.enumValues[enumFull+"."+v.GetName()] = &ev
		vals = append(vals, ev)
		ix.add(v.GetName(), KindValue)
	}
	// A bare (unqualified) enum name resolves while unambiguous (see enumFor).
	ix.enums[enumFull] = &Enum{Name: enumFull, Short: e.GetName(), Values: vals, Desc: enumDesc}
	ix.add(e.GetName(), KindEnum)
}

func (ix *Index) indexMessage(pkg, prefix string, m *descriptorpb.DescriptorProto,
	locations []*descriptorpb.SourceCodeInfo_Location, path []int32, isProto3 bool) {
	full := qualify(pkg, prefix+m.GetName())
	ix.indexNamespaces(full)

	var fields []Field
	for fi, fd := range m.GetField() {
		fld := indexField(full, fd, locations, appendPath(path, msgField, int32(fi)), isProto3, len(m.GetField()))
		ix.fields[full+"."+fd.GetName()] = fld
		fields = append(fields, *fld)
		ix.add(fd.GetName(), KindField)
	}
	ix.messages[full] = &Message{FullName: full, Name: m.GetName(), Fields: fields}

	for ei, e := range m.GetEnumType() {
		ix.indexEnum(locations, appendPath(path, msgEnumType, int32(ei)), full, e)
	}
	for ni, nm := range m.GetNestedType() {
		ix.indexMessage(pkg, prefix+m.GetName()+".", nm, locations, appendPath(path, msgNestedType, int32(ni)), isProto3)
	}
}

// indexField indexes a single message field: its type, presence kind and, for
// enum fields, the type it references.
func indexField(full string, fd *descriptorpb.FieldDescriptorProto,
	locations []*descriptorpb.SourceCodeInfo_Location, path []int32, isProto3 bool, fieldCount int) *Field {
	f := &Field{
		TypeName: full,
		Name:     fd.GetName(),
		Type:     FieldElemType(fd),
		Repeated: fd.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED,
		More:     fieldCount > 1,
	}
	if loc := matchLocation(locations, path); loc != nil {
		f.Desc = fieldComment(loc)
	}
	if !f.Repeated {
		switch {
		case isProto3:
			f.Presence |= PresenceProto3Value
			if fd.GetProto3Optional() {
				f.Presence |= PresenceProto3Optional
			}
		case fd.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL:
			f.Presence |= PresenceProto2Existence
		}
	}
	if fd.GetType() == descriptorpb.FieldDescriptorProto_TYPE_ENUM && fd.GetLabel() != descriptorpb.FieldDescriptorProto_LABEL_REPEATED {
		// A repeated enum field is a list of enum values, not a scalar enum.
		f.EnumType = strings.TrimPrefix(fd.GetTypeName(), ".")
	}
	return f
}

// docForFunction builds a Function from its declaration, capturing overloads
// with their receiver, argument and result types.
func docForFunction(name string, fd *decls.FunctionDecl) Function {
	f := Function{Name: name, Desc: fd.Description()}
	for _, o := range fd.OverloadDecls() {
		args := o.ArgTypes()
		if o.IsMemberFunction() && len(args) > 0 {
			f.Overloads = append(f.Overloads, Overload{
				ReceiverType: TypeName(args[0]),
				ReceiverElem: receiverElemOf(args[0]),
				ReceiverKey:  receiverKeyOf(args[0]),
				ArgTypes:     joinTypeNames(args[1:]),
				ResultType:   TypeName(o.ResultType()),
				Examples:     o.Examples(),
			})
			continue
		}
		f.Overloads = append(f.Overloads, Overload{
			ArgTypes:   joinTypeNames(args),
			ResultType: TypeName(o.ResultType()),
			Examples:   o.Examples(),
		})
	}
	return f
}

func receiverElemOf(t *celtypes.Type) string {
	if t != nil && t.Kind() == celtypes.ListKind {
		if p := t.Parameters(); len(p) > 0 {
			return TypeName(p[0])
		}
	}
	return ""
}

// receiverKeyOf returns the internal key a member-function receiver is matched
// against: "list[<elem>]" for a concrete list element, "list" for a generic
// list, or the receiver's type name otherwise.
func receiverKeyOf(t *celtypes.Type) string {
	if t == nil {
		return ""
	}
	if t.Kind() == celtypes.ListKind {
		p := t.Parameters()
		if len(p) == 0 || isGenericElem(p[0]) {
			return "list"
		}
		return "list[" + ShortTypeName(TypeName(p[0])) + "]"
	}
	return t.TypeName()
}

func joinTypeNames(ts []*celtypes.Type) []string {
	parts := make([]string, len(ts))
	for i, t := range ts {
		parts[i] = TypeName(t)
	}
	return parts
}

// macroDoc extracts a macro's description and usage examples from its
// cel-go documentation (declared via parser.MacroDocs / parser.MacroExamples).
func macroDoc(m parser.Macro) (desc string, examples []string) {
	d, ok := m.(interface{ Documentation() *common.Doc })
	if !ok {
		return "", nil
	}
	doc := d.Documentation()
	if doc == nil {
		return "", nil
	}
	for _, c := range doc.Children {
		if c.Kind == common.DocExample {
			examples = append(examples, c.Description)
		}
	}
	return doc.Description, examples
}

// --- member / type resolution -------------------------------------------------

// messageFor returns the message matching name (fully-qualified, or the
// unambiguous short name).
func (ix *Index) messageFor(name string) *Message {
	if m, ok := ix.messages[name]; ok {
		return m
	}
	for _, m := range ix.messages {
		if m.Name == name {
			return m
		}
	}
	return nil
}

// enumFor returns the enum matching name (fully-qualified, or the unambiguous
// short name).
func (ix *Index) enumFor(name string) *Enum {
	if e, ok := ix.enums[name]; ok {
		return e
	}
	var match *Enum
	count := 0
	for _, e := range ix.enums {
		if e.Short == name {
			match = e
			count++
		}
	}
	if count != 1 {
		return nil
	}
	return match
}

// fieldByName returns the field named name (bare name), or nil.
func (ix *Index) fieldByName(name string) *Field {
	for _, f := range ix.fields {
		if f.Name == name {
			return f
		}
	}
	return nil
}

// enumValueByName returns the enum value named name (bare name), or nil.
func (ix *Index) enumValueByName(name string) *EnumValue {
	for _, v := range ix.enumValues {
		if v.Name == name {
			return v
		}
	}
	return nil
}

func fieldCands(m *Message) []Candidate {
	out := make([]Candidate, 0, len(m.Fields))
	for _, f := range m.Fields {
		out = append(out, Candidate{Name: f.Name, Kind: KindField})
	}
	return out
}

func enumValueCands(e *Enum) []Candidate {
	out := make([]Candidate, 0, len(e.Values))
	for _, v := range e.Values {
		out = append(out, Candidate{Name: v.Name, Kind: KindValue})
	}
	return out
}

// --- query methods -------------------------------------------------------------

// Valid reports whether name is a known top-level identifier or namespace
// qualifier.
func (ix *Index) Valid(name string) bool {
	if ix.namespaces[name] {
		return true
	}
	if _, ok := ix.variables[name]; ok {
		return true
	}
	if _, ok := ix.functions[name]; ok {
		return true
	}
	if len(ix.macros[name]) > 0 {
		return true
	}
	if ix.enumFor(name) != nil {
		return true
	}
	if ix.enumValueByName(name) != nil {
		return true
	}
	if ix.fieldByName(name) != nil {
		return true
	}
	return false
}

// Candidates returns the known top-level identifiers in declaration order.
func (ix *Index) Candidates() []Candidate { return ix.candidates }

// MemberCandidates returns the members of an identifier, if it is a known
// receiver (enum type, object field chain, or function-bearing type).
func (ix *Index) MemberCandidates(receiver string) (MemberKind, []Candidate) {
	if e := ix.enumFor(receiver); e != nil {
		return MemberEnumValue, enumValueCands(e)
	}
	if m := ix.messageFor(receiver); m != nil {
		return MemberObjField, fieldCands(m)
	}
	if v, ok := ix.variables[receiver]; ok {
		if m := ix.messageFor(v.Type); m != nil {
			return MemberObjField, fieldCands(m)
		}
	}
	if fn := ix.FnCands(receiver); len(fn) > 0 {
		return MemberFunction, fn
	}
	return MemberNone, nil
}

// TypeMembers returns the member candidates of a message type, keyed by its
// fully-qualified (or unambiguous short) type name, or nil when not indexed.
func (ix *Index) TypeMembers(typeName string) []Candidate {
	if m := ix.messageFor(typeName); m != nil {
		return fieldCands(m)
	}
	return nil
}

// MemberCandidatesPath resolves the members of a possibly dotted receiver
// path (e.g. "a.child") from the base variable's type, so that two receivers
// that happen to share a bare field name (a.child vs b.child) resolve to their
// own types' fields rather than colliding. It falls back to MemberCandidates
// for bare receivers.
func (ix *Index) MemberCandidatesPath(receiver string) (MemberKind, []Candidate) {
	if kind, cands := ix.MemberCandidates(receiver); kind != MemberNone {
		return kind, cands
	}
	parts := strings.Split(receiver, ".")
	if len(parts) < 2 {
		return MemberNone, nil
	}
	cur, ok := ix.variables[parts[0]]
	if !ok {
		return ix.MemberCandidates(parts[len(parts)-1])
	}
	curType := cur.Type
	for _, field := range parts[1:] {
		child, ok := ix.childType(curType, field)
		if !ok {
			return MemberNone, nil
		}
		curType = child
	}
	if m := ix.messageFor(curType); m != nil {
		return MemberObjField, fieldCands(m)
	}
	return ix.MemberCandidates(parts[len(parts)-1])
}

// childType returns the fully-qualified message type of field on a message of
// type curType, or "" when the field is not a message reference.
func (ix *Index) childType(curType, field string) (string, bool) {
	m := ix.messageFor(curType)
	if m == nil {
		return "", false
	}
	for _, f := range m.Fields {
		if f.Name == field && f.Type != "" {
			// f.Type is the short name; resolve to the full message.
			if child := ix.messageFor(f.Type); child != nil {
				return child.FullName, true
			}
			return f.Type, true
		}
	}
	return "", false
}

// ReceiverTypeName resolves a possibly dotted receiver path (e.g. "a.child")
// to the full type name of its last element, by walking the field-type index
// from the base variable's type. It returns "" when the path can't be resolved.
func (ix *Index) ReceiverTypeName(receiver string) string {
	parts := strings.Split(receiver, ".")
	cur, ok := ix.variables[parts[0]]
	if !ok {
		return ""
	}
	curType := cur.Type
	for _, field := range parts[1:] {
		child, ok := ix.childType(curType, field)
		if !ok {
			return ""
		}
		curType = child
	}
	return curType
}

// ChainTypeName resolves baseType followed by the dotted field chain to the
// final type name by walking the field-type index.
func (ix *Index) ChainTypeName(baseType string, chain []string) string {
	curType := baseType
	for _, field := range chain {
		child, ok := ix.childType(curType, field)
		if !ok {
			return ""
		}
		curType = child
	}
	return curType
}

// ReceiverElem returns the element type of a repeated-field or string-field
// receiver, if any, used to scope member-function completions.
func (ix *Index) ReceiverElem(receiver string) string {
	f := ix.fieldByName(receiver)
	if f == nil {
		return ""
	}
	if f.Repeated {
		return f.Type
	}
	if f.Type == typeString {
		return typeString
	}
	return ""
}

// memberFnNames returns the member-function names whose receiver key is key.
func (ix *Index) memberFnNames(key string) []string {
	var out []string
	for name, f := range ix.functions {
		for _, o := range f.Overloads {
			if o.ReceiverKey == key && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	return out
}

// receiverMacroNames returns the receiver-style macro names.
func (ix *Index) receiverMacroNames() []string {
	var out []string
	for name, ms := range ix.macros {
		for _, m := range ms {
			if m.ReceiverStyle {
				out = append(out, name)
				break
			}
		}
	}
	return out
}

func functionCands(names []string) []Candidate {
	out := make([]Candidate, 0, len(names))
	for _, name := range names {
		out = append(out, Candidate{Name: name, Kind: KindFunction})
	}
	return out
}

// FnCands returns the member functions applicable to a receiver.
func (ix *Index) FnCands(receiver string) []Candidate {
	f := ix.fieldByName(receiver)
	if f == nil {
		return nil
	}
	if f.Repeated {
		names := ix.memberFnNames("list")
		names = append(names, ix.memberFnNames("list["+f.Type+"]")...)
		names = append(names, ix.receiverMacroNames()...)
		return functionCands(names)
	}
	if f.Type == typeString {
		return functionCands(ix.memberFnNames(typeString))
	}
	return nil
}

// MemberFunction reports whether receiver declares a member function (or
// receiver-style macro) named name. It is a name-level gate for the misspell
// rule: argument count and type mismatches are left to the compile rule.
func (ix *Index) MemberFunction(receiver, name string) bool {
	// A receiver-style macro is, by definition, invoked as a member call
	// (recv.name(...)). The index does not track which receiver types a macro
	// applies to (macros carry no receiver-type info), so any receiver-style
	// macro name is accepted; argument/type incompatibilities are caught by the
	// compile rule.
	for _, m := range ix.macros[name] {
		if m.ReceiverStyle {
			return true
		}
	}
	t := ix.ReceiverTypeName(receiver)
	if t == "" {
		return false
	}
	f := ix.functions[name]
	// A repeated-field receiver is a list: only list-scoped overloads apply to
	// it, even though ReceiverTypeName resolves it to the element type. Without
	// this, a member function declared on the scalar element type would be
	// (wrongly) accepted on the repeated field.
	if rf := ix.fieldByName(lastSegment(receiver)); rf != nil && rf.Repeated {
		if f != nil {
			for _, o := range f.Overloads {
				if o.ReceiverKey == "list" || o.ReceiverKey == "list["+rf.Type+"]" {
					return true
				}
			}
		}
		return false
	}
	if f != nil {
		for _, o := range f.Overloads {
			if o.ReceiverKey == t || o.ReceiverType == t {
				return true
			}
		}
	}
	return false
}

// HasEnum reports whether receiver is a known enum type.
func (ix *Index) HasEnum(receiver string) bool {
	return ix.enumFor(receiver) != nil
}

// EnumValues returns the number->name map for an enum type (by full name).
func (ix *Index) EnumValues(enumFull string) map[int64]string {
	e, ok := ix.enums[enumFull]
	if !ok {
		return nil
	}
	out := make(map[int64]string, len(e.Values))
	for _, v := range e.Values {
		out[int64(v.Number)] = v.Name
	}
	return out
}

// EnumShort returns the short name of an enum type (by full name).
func (ix *Index) EnumShort(enumFull string) string {
	if e, ok := ix.enums[enumFull]; ok {
		return e.Short
	}
	return ""
}

// EnumFields returns the field->enum map for a message type (by full name).
func (ix *Index) EnumFields(typeName string) map[string]string {
	m := ix.messageFor(typeName)
	if m == nil {
		return nil
	}
	var out map[string]string
	for _, f := range m.Fields {
		if f.EnumType != "" {
			if out == nil {
				out = map[string]string{}
			}
			out[f.Name] = f.EnumType
		}
	}
	return out
}

// EnumValueCands returns the candidate values of an enum type (by short name).
func (ix *Index) EnumValueCands(enumShort string) []Candidate {
	if e := ix.enumFor(enumShort); e != nil {
		return enumValueCands(e)
	}
	return nil
}

// MacroKeywords returns the function names of all registered macros.
func (ix *Index) MacroKeywords() []string {
	out := make([]string, 0, len(ix.macros))
	for name := range ix.macros {
		out = append(out, name)
	}
	return out
}

// FieldPresence returns the presence kinds recorded for a field of the given
// message type (by full type name).
func (ix *Index) FieldPresence(typeName, field string) PresenceKind {
	if f, ok := ix.fields[typeName+"."+field]; ok {
		return f.Presence
	}
	return 0
}

// --- native (Go struct) resolution ---------------------------------------------

// resolveNative indexes the fields, presence kinds and nested message types of
// a native Go struct reachable from the env's type provider, mirroring what
// indexMessage does for descriptor-backed proto messages.
func (ix *Index) resolveNative(typeName string, provider celtypes.Provider) {
	ix.resolveNativeFields(typeName, provider, map[string]bool{}, map[string]reflect.Type{})
}

//nolint:gocyclo // native type resolution is inherently branching (nilability probes, recursion, type caching)
func (ix *Index) resolveNativeFields(typeName string,
	provider celtypes.Provider, visited map[string]bool, typeCache map[string]reflect.Type) {
	fieldNames, ok := provider.FindStructFieldNames(typeName)
	if !ok {
		return
	}
	if _, seen := ix.messages[typeName]; seen {
		return
	}
	if visited[typeName] {
		return
	}
	visited[typeName] = true

	structType, cached := typeCache[typeName]
	if !cached {
		structType = nativeStructType(provider, typeName)
		typeCache[typeName] = structType
	}
	celKinds := nativeFieldKinds(provider, typeName, structType)

	var fields []Field
	for _, fname := range fieldNames {
		ft, ok := provider.FindStructFieldType(typeName, fname)
		if !ok || ft == nil {
			continue
		}
		f := Field{TypeName: typeName, Name: fname}
		if ft.Type != nil {
			f.Type = ShortTypeName(ft.Type.TypeName())
		}
		if isNilableKind(celKinds[fname]) {
			f.Presence = PresenceGoNilable
		} else if structType == nil && ft.IsSet != nil {
			f.Presence = PresenceGoNilable
		}
		if ft.Type != nil && ft.Type.Kind() == celtypes.StructKind {
			nested := ft.Type.TypeName()
			if ix.messageFor(nested) == nil {
				ix.resolveNativeFields(nested, provider, visited, typeCache)
			}
		}
		ix.fields[typeName+"."+fname] = &f
		fields = append(fields, f)
		ix.add(fname, KindField)
	}
	ix.messages[typeName] = &Message{FullName: typeName, Name: shortTypeName(typeName), Fields: fields}
	if short := shortTypeName(typeName); short != typeName {
		ix.messages[short] = ix.messages[typeName]
	}
}

// shortTypeName returns the final dot-separated component of a type name.
func shortTypeName(typeName string) string {
	if i := strings.LastIndexByte(typeName, '.'); i >= 0 {
		return typeName[i+1:]
	}
	return typeName
}

// nativeStructType recovers the reflect.Type of a registered native struct from
// the type provider by constructing a zero value, or nil when it can't.
func nativeStructType(provider celtypes.Provider, typeName string) reflect.Type {
	v := provider.NewValue(typeName, map[string]celref.Val{})
	rt := reflect.TypeOf(v.Value())
	if rt != nil && rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	if rt == nil || rt.Kind() != reflect.Struct {
		return nil
	}
	return rt
}

// nativeFieldKinds maps each CEL-visible field name to its Go kind, so presence
// can be derived from real nilability rather than the provider's presence
// callback.
func nativeFieldKinds(provider celtypes.Provider, typeName string, structType reflect.Type) map[string]reflect.Kind {
	out := map[string]reflect.Kind{}
	if structType == nil {
		return out
	}
	names, ok := provider.FindStructFieldNames(typeName)
	if !ok {
		return out
	}
	for _, name := range names {
		ft, ok := provider.FindStructFieldType(typeName, name)
		if !ok || ft == nil || ft.GetFrom == nil {
			continue
		}
		if kind := getterFieldKind(ft.GetFrom, structType); kind != reflect.Invalid {
			out[name] = kind
		}
	}
	return out
}

func getterFieldKind(getter func(any) (any, error), structType reflect.Type) reflect.Kind {
	for i := range structType.NumField() {
		zero := reflect.New(structType)
		zeroVal, zeroErr := getter(zero.Interface())
		probe := reflect.New(structType)
		f := probe.Elem().Field(i)
		if !f.CanSet() {
			continue
		}
		setProbe(f)
		probeVal, probeErr := getter(probe.Interface())
		if !reflect.DeepEqual(zeroVal, probeVal) || !errors.Is(probeErr, zeroErr) {
			return fieldLeafKind(getter, structType, i)
		}
	}
	return reflect.Invalid
}

func fieldLeafKind(getter func(any) (any, error), structType reflect.Type, i int) reflect.Kind {
	ftype := structType.Field(i).Type
	if ftype.Kind() != reflect.Struct {
		return ftype.Kind()
	}
	for j := range ftype.NumField() {
		zero := reflect.New(structType)
		zeroVal, zeroErr := getter(zero.Interface())
		probe := reflect.New(structType)
		sub := probe.Elem().Field(i)
		if !sub.CanSet() {
			continue
		}
		inner := reflect.New(ftype).Elem()
		innerField := inner.Field(j)
		if !innerField.CanSet() {
			continue
		}
		setProbe(innerField)
		sub.Set(inner)
		probeVal, probeErr := getter(probe.Interface())
		if !reflect.DeepEqual(zeroVal, probeVal) || !errors.Is(probeErr, zeroErr) {
			return innerField.Type().Kind()
		}
	}
	return reflect.Invalid
}

func setProbe(f reflect.Value) {
	setProbeActive(f, map[reflect.Type]bool{})
}

func setProbeActive(f reflect.Value, active map[reflect.Type]bool) reflect.Kind {
	switch f.Kind() {
	case reflect.Pointer:
		return probePointerKind(f, active)
	case reflect.Struct:
		return probeStructKind(f, active)
	case reflect.Slice:
		s := reflect.MakeSlice(f.Type(), 1, 1)
		setProbeActive(s.Index(0), active)
		f.Set(s)
		return reflect.Slice
	case reflect.Map:
		m := reflect.MakeMap(f.Type())
		k := reflect.New(f.Type().Key()).Elem()
		v := reflect.New(f.Type().Elem()).Elem()
		setProbeActive(k, active)
		setProbeActive(v, active)
		m.SetMapIndex(k, v)
		f.Set(m)
		return reflect.Map
	case reflect.Chan:
		f.Set(reflect.MakeChan(f.Type(), 1))
		return reflect.Chan
	case reflect.Func:
		f.Set(reflect.MakeFunc(f.Type(), func(_ []reflect.Value) []reflect.Value { return nil }))
		return reflect.Func
	case reflect.Interface:
		if f.NumMethod() == 0 {
			f.Set(reflect.ValueOf("probe"))
		}
		return reflect.Interface
	case reflect.String:
		f.SetString("probe")
	case reflect.Bool:
		f.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		f.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		f.SetUint(1)
	case reflect.Float32, reflect.Float64:
		f.SetFloat(1)
	default:
		return reflect.Invalid
	}
	return reflect.Invalid
}

func probePointerKind(f reflect.Value, active map[reflect.Type]bool) reflect.Kind {
	p := reflect.New(f.Type().Elem())
	sub := setProbeActive(p.Elem(), active)
	f.Set(p)
	if sub != reflect.Invalid {
		return sub
	}
	return reflect.Pointer
}

func probeStructKind(f reflect.Value, active map[reflect.Type]bool) reflect.Kind {
	t := f.Type()
	if active[t] {
		return reflect.Invalid
	}
	active[t] = true
	var leaf reflect.Kind
	for i := range f.NumField() {
		sf := f.Field(i)
		if !sf.CanSet() {
			continue
		}
		if k := setProbeActive(sf, active); k != reflect.Invalid && leaf == reflect.Invalid {
			leaf = k
		}
	}
	delete(active, t)
	return leaf
}

func isNilableKind(k reflect.Kind) bool {
	switch k {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Interface, reflect.Chan, reflect.Func:
		return true
	}
	return false
}

func isGenericElem(t *celtypes.Type) bool {
	return t == nil || t.Kind() == celtypes.DynKind || t.Kind() == celtypes.TypeParamKind
}

// ShortTypeName returns the final path component of a type name
// (e.g. "pkg.Account" -> "Account").
func ShortTypeName(t string) string {
	t = strings.TrimPrefix(t, ".")
	if i := strings.LastIndexByte(t, '.'); i >= 0 {
		return t[i+1:]
	}
	return t
}

// FieldElemType returns the element type name of a repeated descriptor field.
func FieldElemType(fd *descriptorpb.FieldDescriptorProto) string {
	switch fd.GetType() {
	case descriptorpb.FieldDescriptorProto_TYPE_MESSAGE,
		descriptorpb.FieldDescriptorProto_TYPE_ENUM:
		return ShortTypeName(fd.GetTypeName())
	case descriptorpb.FieldDescriptorProto_TYPE_STRING:
		return typeString
	case descriptorpb.FieldDescriptorProto_TYPE_BOOL:
		return "bool"
	case descriptorpb.FieldDescriptorProto_TYPE_BYTES:
		return "bytes"
	case descriptorpb.FieldDescriptorProto_TYPE_DOUBLE,
		descriptorpb.FieldDescriptorProto_TYPE_FLOAT:
		return "double"
	case descriptorpb.FieldDescriptorProto_TYPE_INT32,
		descriptorpb.FieldDescriptorProto_TYPE_INT64,
		descriptorpb.FieldDescriptorProto_TYPE_SINT32,
		descriptorpb.FieldDescriptorProto_TYPE_SINT64:
		return "int"
	case descriptorpb.FieldDescriptorProto_TYPE_UINT32,
		descriptorpb.FieldDescriptorProto_TYPE_UINT64,
		descriptorpb.FieldDescriptorProto_TYPE_FIXED32,
		descriptorpb.FieldDescriptorProto_TYPE_FIXED64:
		return "uint"
	default:
		return strings.ToLower(strings.TrimPrefix(fd.GetType().String(), "TYPE_"))
	}
}

// IsUserIdent reports whether name starts with a letter (a user-facing
// identifier rather than a keyword or builtin).
func IsUserIdent(name string) bool {
	if name == "" {
		return false
	}
	c := name[0]
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

// qualify joins a dotted prefix and a name, stripping a leading dot so an empty
// package yields an unqualified name.
func qualify(prefix, name string) string {
	return strings.TrimPrefix(prefix+"."+name, ".")
}

// Descriptor location path element numbers used in SourceCodeInfo paths:
// FileDescriptorProto.enum_type=5 and message_type=4; DescriptorProto.enum_type=4,
// nested_type=3 and field=2; EnumDescriptorProto.value=2.
const (
	fileEnumType    int32 = 5
	fileMessageType int32 = 4
	msgEnumType     int32 = 4
	msgNestedType   int32 = 3
	enumValueField  int32 = 2
	msgField        int32 = 2
)

func appendPath(p []int32, extra ...int32) []int32 {
	out := make([]int32, 0, len(p)+len(extra))
	out = append(out, p...)
	return append(out, extra...)
}

func matchLocation(locations []*descriptorpb.SourceCodeInfo_Location, path []int32) *descriptorpb.SourceCodeInfo_Location {
	for _, loc := range locations {
		p := loc.GetPath()
		if slices.Equal(p, path) {
			return loc
		}
	}
	return nil
}

func fieldComment(loc *descriptorpb.SourceCodeInfo_Location) string {
	if c := strings.TrimSpace(loc.GetLeadingComments()); c != "" {
		return firstLine(c)
	}
	return firstLine(strings.TrimSpace(loc.GetTrailingComments()))
}

func firstLine(s string) string {
	before, _, _ := strings.Cut(s, "\n")
	return before
}

// --- per-kind structs and read-only getters -----------------------------------

// DynTypeName is the display name of CEL's dynamic type.
const DynTypeName = "dyn"

// typeString is the CEL display name of the string type.
const typeString = "string"

// Variable documents a top-level environment variable.
type Variable struct {
	Name string
	Type string
	Desc string
}

// Overload documents one overload of a function: its receiver (empty for a free
// function), argument types, and result type. ReceiverElem is the element type
// of a list receiver (used to scope member-function documentation) and
// ReceiverKey the internal key the member-function resolver matches a receiver
// against ("list[<elem>]", "list", or the receiver's type name).
type Overload struct {
	ReceiverType string
	ReceiverElem string
	ReceiverKey  string
	ArgTypes     []string
	ResultType   string
	// Examples holds usage examples declared for this overload, if any.
	Examples []string
}

// Function documents a top-level or member function.
type Function struct {
	Name      string
	Overloads []Overload
	Desc      string
}

// Macro documents a macro (a name that expands to another expression).
// ReceiverStyle reports whether the macro is used as a method (receiver) call.
// ArgCount is the number of arguments the macro expects; a var-arg macro
// reports 0 (see VarArg). A single name may be declared with several arities,
// each indexed as its own Macro.
type Macro struct {
	Name          string
	Desc          string
	ReceiverStyle bool
	ArgCount      int
	// VarArg reports whether the macro accepts a variable number of arguments
	// (cel reports ArgCount 0 for a var-arg macro, so this disambiguates it).
	VarArg bool
	// Examples holds usage examples declared for this macro, if any.
	Examples []string
}

// EnumValue documents one value of an enum. EnumShort is the enum's unqualified
// name, used to render the value's signature.
type EnumValue struct {
	Name      string
	Number    int32
	EnumShort string
	Desc      string
}

// Enum documents an enum type. Name is the fully-qualified name (e.g.
// "pkg.Box.State") and Short the final component (e.g. "State").
type Enum struct {
	Name   string
	Short  string
	Values []EnumValue
	Desc   string
}

// Field documents one field of a message. TypeName is the fully-qualified name
// of the enclosing message, Type the field's CEL type (its element type for a
// repeated field), More whether the message declares other fields besides this
// one, Presence why the field may be absent (for has() analysis), and EnumType
// the fully-qualified enum type when the field is enum-typed.
type Field struct {
	TypeName string
	Name     string
	Type     string
	Repeated bool
	More     bool
	Desc     string
	Presence PresenceKind
	EnumType string
}

// Message documents a message type and its fields.
type Message struct {
	FullName string
	Name     string
	Fields   []Field
}

// Variables returns the environment's top-level variables.
func (ix *Index) Variables() []Variable {
	out := make([]Variable, 0, len(ix.variables))
	for _, v := range ix.variables {
		out = append(out, *v)
	}
	return out
}

// Variable returns the variable named name.
func (ix *Index) Variable(name string) (Variable, bool) {
	v, ok := ix.variables[name]
	if !ok {
		return Variable{}, false
	}
	return *v, true
}

// Functions returns the environment's functions (free and member).
func (ix *Index) Functions() []Function {
	out := make([]Function, 0, len(ix.functions))
	for _, f := range ix.functions {
		out = append(out, *f)
	}
	return out
}

// Function returns the function named name.
func (ix *Index) Function(name string) (Function, bool) {
	f, ok := ix.functions[name]
	if !ok {
		return Function{}, false
	}
	return *f, true
}

// Macros returns the environment's macros, sorted by name.
func (ix *Index) Macros() []Macro {
	var ms []Macro
	for _, list := range ix.macros {
		for _, m := range list {
			ms = append(ms, *m)
		}
	}
	slices.SortFunc(ms, func(a, b Macro) int { return strings.Compare(a.Name, b.Name) })
	return ms
}

// Macro returns the macro named name (the first declaration when a name has
// several arities).
func (ix *Index) Macro(name string) (Macro, bool) {
	ms := ix.macros[name]
	if len(ms) == 0 {
		return Macro{}, false
	}
	return *ms[0], true
}

// Enums returns the environment's enum types.
func (ix *Index) Enums() []Enum {
	out := make([]Enum, 0, len(ix.enums))
	for _, e := range ix.enums {
		out = append(out, *e)
	}
	return out
}

// Enum returns the enum named name (matched by fully-qualified or short name).
func (ix *Index) Enum(name string) (Enum, bool) {
	e, ok := ix.enums[name]
	if !ok {
		return Enum{}, false
	}
	return *e, true
}

// AllEnumValues returns every enum value across all enums.
func (ix *Index) AllEnumValues() []EnumValue {
	out := make([]EnumValue, 0, len(ix.enumValues))
	for _, v := range ix.enumValues {
		out = append(out, *v)
	}
	return out
}

// EnumValue returns the enum value named name.
func (ix *Index) EnumValue(name string) (EnumValue, bool) {
	v := ix.enumValueByName(name)
	if v == nil {
		return EnumValue{}, false
	}
	return *v, true
}

// Fields returns every message field across all messages.
func (ix *Index) Fields() []Field {
	out := make([]Field, 0, len(ix.fields))
	for _, f := range ix.fields {
		out = append(out, *f)
	}
	return out
}

// Field returns the field named name (matched by bare name).
func (ix *Index) Field(name string) (Field, bool) {
	f := ix.fieldByName(name)
	if f == nil {
		return Field{}, false
	}
	return *f, true
}

// FieldFor returns the field named name of the message type typeName,
// disambiguating fields that share a bare name across different messages.
func (ix *Index) FieldFor(typeName, name string) (Field, bool) {
	if typeName == "" {
		return Field{}, false
	}
	f, ok := ix.fields[typeName+"."+name]
	if !ok {
		return Field{}, false
	}
	return *f, true
}

// Messages returns the environment's message types with their fields.
func (ix *Index) Messages() []Message {
	out := make([]Message, 0, len(ix.messages))
	for _, m := range ix.messages {
		out = append(out, *m)
	}
	return out
}

// TypeName renders a CEL type as a display string (e.g. "[]int",
// "map[string]int", "dyn"). It is used to build the Type fields of the index
// and to display types elsewhere.
func TypeName(t *celtypes.Type) string {
	if t == nil {
		return DynTypeName
	}
	switch t.Kind() {
	case celtypes.ListKind:
		if p := t.Parameters(); len(p) > 0 {
			return fmt.Sprintf("[]%s", TypeName(p[0]))
		}
		return "[]any"
	case celtypes.MapKind:
		if p := t.Parameters(); len(p) > 1 {
			return fmt.Sprintf("map[%s]%s", TypeName(p[0]), TypeName(p[1]))
		}
		return "map"
	case celtypes.DynKind, celtypes.AnyKind, celtypes.TypeParamKind:
		return t.DeclaredTypeName()
	default:
		return ShortTypeName(t.TypeName())
	}
}
