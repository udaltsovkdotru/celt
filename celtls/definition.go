package celtls

import (
	"context"
	"encoding/json"

	"go.lsp.dev/jsonrpc2"
	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"
)

// ConfigDefinition is the location of a config identifier's definition within
// the config document, as zero-based line and character columns.
type ConfigDefinition struct {
	Line int
	Col  int
}

// RegisterConfigDefinition registers a textDocument/definition handler on the
// server that resolves the identifier under the cursor through defs and
// returns its location in the config document. It owns the request unmarshal,
// open-document check, identifier extraction and location boilerplate; callers
// supply the identifier→definition map and a URI resolver. resolveURI maps the
// path of the open document to the URI of the config document that defines
// these identifiers (e.g. translating a host-side path to the container the
// server runs in), reporting false when no config applies. A request that is
// not for an open document, or whose identifier is not in defs, replies nil.
func RegisterConfigDefinition(srv *Server, defs map[string]ConfigDefinition, resolveURI func(docPath string) (uri.URI, bool)) {
	srv.RegisterDocument("textDocument/definition", func(ctx context.Context, reply jsonrpc2.Replier, doc DocumentContext) error {
		if !doc.Open {
			return reply(ctx, nil, nil)
		}
		var p protocol.DefinitionParams
		if err := json.Unmarshal(doc.Params, &p); err != nil {
			return reply(ctx, nil, jsonrpc2.NewError(jsonrpc2.InvalidParams, err.Error()))
		}
		name, ok := IdentifierAt(doc.Content, int(p.Position.Line), int(p.Position.Character))
		if !ok {
			return reply(ctx, nil, nil)
		}
		def, ok := defs[name]
		if !ok {
			return reply(ctx, nil, nil)
		}
		cfgURI, ok := resolveURI(doc.URI.Path())
		if !ok {
			return reply(ctx, nil, nil)
		}
		pos := protocol.Position{
			Line:      uint32(def.Line), // #nosec G115
			Character: uint32(def.Col),  // #nosec G115
		}
		return reply(ctx, []protocol.Location{{
			URI:   cfgURI,
			Range: protocol.Range{Start: pos, End: pos},
		}}, nil)
	})
}
