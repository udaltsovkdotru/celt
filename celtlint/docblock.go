package celtlint

import (
	"cel.dev/cel-go/common"
	celast "cel.dev/cel-go/common/ast"

	"github.com/udaltsovkdotru/celt/celtsource"
)

// ParseUnexpanded parses src without expanding macros, returning the raw parsed
// AST (or nil when parsing fails). Callers that need the source positions and
// structure of the written expression use it instead of a checked AST.
func ParseUnexpanded(src common.Source) *celast.AST {
	parsed, _ := celtsource.Parse(src)
	return parsed
}
