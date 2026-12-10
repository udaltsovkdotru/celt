package celtcmd

import (
	"testing"

	"github.com/udaltsovkdotru/celt/celtfmt"
)

// emptyCfg is a celtfmt.Config contributing no rules, so formatting falls back
// to the printer defaults.
type emptyCfg struct{}

func (emptyCfg) Rules() []celtfmt.FormatRule { return nil }

// TestFormatFileCheck verifies FormatFile in FormatCheck mode reports dirtiness
// without writing, and that a formatted source is clean.
func TestFormatFileCheck(t *testing.T) {
	if dirty, err := FormatFile("f.cel", []byte("foo(bar,baz)\n"), emptyCfg{}, FormatCheck); err != nil {
		t.Fatalf("FormatFile dirty: %v", err)
	} else if !dirty {
		t.Error("FormatCheck reported unformatted source as clean")
	}
	if dirty, err := FormatFile("f.cel", []byte("foo(bar, baz)\n"), emptyCfg{}, FormatCheck); err != nil {
		t.Fatalf("FormatFile clean: %v", err)
	} else if dirty {
		t.Error("FormatCheck reported formatted source as dirty")
	}
}

func TestIntroducesNewCompileError(t *testing.T) {
	const boom = "boom"
	tests := []struct {
		name    string
		newErrs []string
		oldErrs []string
		want    bool
	}{
		{name: "no errors", newErrs: nil, oldErrs: nil, want: false},
		{name: "new error introduced", newErrs: []string{boom}, oldErrs: nil, want: true},
		{name: "same error count", newErrs: []string{boom}, oldErrs: []string{boom}, want: false},
		{name: "additional occurrence", newErrs: []string{boom, boom}, oldErrs: []string{boom}, want: true},
		{name: "fewer occurrences", newErrs: []string{boom}, oldErrs: []string{boom, boom}, want: false},
		{name: "distinct errors not compared", newErrs: []string{"a"}, oldErrs: []string{"b"}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := introducesNewCompileError(tt.newErrs, tt.oldErrs); got != tt.want {
				t.Errorf("introducesNewCompileError(%v, %v) = %v, want %v", tt.newErrs, tt.oldErrs, got, tt.want)
			}
		})
	}
}
