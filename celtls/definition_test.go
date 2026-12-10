package celtls

import (
	"testing"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// defTestMacro is the config identifier the definition tests resolve.
const defTestMacro = "myMacro"

// TestRegisterConfigDefinition verifies the handler resolves the identifier
// under the cursor through the defs map and returns its location in the config
// document resolved via resolveURI.
func TestRegisterConfigDefinition(t *testing.T) {
	s, _ := e2eNewServer(t)
	cfgURI := uri.File("/config/.celt.yml")
	RegisterConfigDefinition(s, map[string]ConfigDefinition{
		defTestMacro: {Line: 3, Col: 5},
	}, func(docPath string) (uri.URI, bool) {
		if docPath == "" {
			return "", false
		}
		return cfgURI, true
	})
	e2eOpen(t, s, e2eLifecycleURI, defTestMacro+"\n")

	res := e2eDispatch(t, s, "textDocument/definition", protocol.DefinitionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: e2eLifecycleURI},
		Position:     protocol.Position{Line: 0, Character: 2},
	})
	locs, ok := res.result.([]protocol.Location)
	if !ok || len(locs) != 1 {
		t.Fatalf("definition result = %#v, want one Location", res.result)
	}
	if locs[0].URI != cfgURI {
		t.Errorf("location URI = %v, want %v", locs[0].URI, cfgURI)
	}
	want := protocol.Position{Line: 3, Character: 5}
	if locs[0].Range.Start != want || locs[0].Range.End != want {
		t.Errorf("location range = %v, want %v", locs[0].Range, want)
	}
}

// TestRegisterConfigDefinitionUnknownIdentifier verifies a cursor on an
// identifier not in defs replies nil.
func TestRegisterConfigDefinitionUnknownIdentifier(t *testing.T) {
	s, _ := e2eNewServer(t)
	RegisterConfigDefinition(s, map[string]ConfigDefinition{defTestMacro: {Line: 3, Col: 5}},
		func(string) (uri.URI, bool) { return uri.File("/config/.celt.yml"), true })
	e2eOpen(t, s, e2eLifecycleURI, "unknown\n")

	res := e2eDispatch(t, s, "textDocument/definition", protocol.DefinitionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: e2eLifecycleURI},
		Position:     protocol.Position{Line: 0, Character: 2},
	})
	if res.result != nil {
		t.Errorf("definition for unknown identifier = %#v, want nil", res.result)
	}
}

// TestRegisterConfigDefinitionUnresolvableURI verifies a resolveURI miss (false)
// replies nil.
func TestRegisterConfigDefinitionUnresolvableURI(t *testing.T) {
	s, _ := e2eNewServer(t)
	RegisterConfigDefinition(s, map[string]ConfigDefinition{defTestMacro: {Line: 3, Col: 5}},
		func(string) (uri.URI, bool) { return "", false })
	e2eOpen(t, s, e2eLifecycleURI, defTestMacro+"\n")

	res := e2eDispatch(t, s, "textDocument/definition", protocol.DefinitionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: e2eLifecycleURI},
		Position:     protocol.Position{Line: 0, Character: 2},
	})
	if res.result != nil {
		t.Errorf("definition for unresolvable URI = %#v, want nil", res.result)
	}
}

// TestRegisterConfigDefinitionUnopenedDocument verifies a definition request for
// a document that is not open replies nil.
func TestRegisterConfigDefinitionUnopenedDocument(t *testing.T) {
	s, _ := e2eNewServer(t)
	RegisterConfigDefinition(s, map[string]ConfigDefinition{defTestMacro: {Line: 3, Col: 5}},
		func(string) (uri.URI, bool) { return uri.File("/config/.celt.yml"), true })

	res := e2eDispatch(t, s, "textDocument/definition", protocol.DefinitionParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: e2eUnknownURI},
		Position:     protocol.Position{Line: 0, Character: 2},
	})
	if res.result != nil {
		t.Errorf("definition for unopened document = %#v, want nil", res.result)
	}
}
