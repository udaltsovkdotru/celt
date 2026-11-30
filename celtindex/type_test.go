package celtindex

import (
	"testing"

	celtypes "cel.dev/cel-go/common/types"
)

// TestTypeName verifies how various CEL types render as display text.
func TestTypeName(t *testing.T) {
	tests := []struct {
		name string
		typ  *celtypes.Type
		want string
	}{
		{name: "nil", typ: nil, want: DynTypeName},
		{name: "int primitive", typ: celtypes.IntType, want: "int"},
		{name: "bool primitive", typ: celtypes.BoolType, want: "bool"},
		{name: "string primitive", typ: celtypes.StringType, want: "string"},
		{name: "list of int", typ: celtypes.NewListType(celtypes.IntType), want: "[]int"},
		{name: "list with nil elem", typ: celtypes.NewListType(nil), want: "[]dyn"},
		{name: "list of type param", typ: celtypes.NewListType(celtypes.NewTypeParamType("T")), want: "[]T"},
		{name: "map string to int", typ: celtypes.NewMapType(celtypes.StringType, celtypes.IntType), want: "map[string]int"},
		{name: "dyn", typ: celtypes.DynType, want: DynTypeName},
		{name: "any", typ: celtypes.AnyType, want: "google.protobuf.Any"},
		{name: "type param", typ: celtypes.NewTypeParamType("T"), want: "T"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := TypeName(tt.typ); got != tt.want {
				t.Errorf("TypeName() = %q, want %q", got, tt.want)
			}
		})
	}
}
