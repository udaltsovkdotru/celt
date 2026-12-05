# Recipes for building celt and its editor extensions.
#
#   just                # list recipes
#   just build          # build the celt binary into target/celt
#   just test           # run the Go test suite
#   just grammar        # regenerate the VSCode TextMate grammar
#   just vscode-package # package the VSCode extension (.vsix)
#   just zed            # package the Zed extension (tree-sitter grammar + zip)
#
# Recipes may be run from anywhere; they resolve paths from this justfile.

E := justfile_directory()

# Build the celt language server binary into target/celt (needed on PATH for
# the extensions' LSP). The target/ dir is gitignored.
build:
    mkdir -p '{{E}}/target'
    go build -o '{{E}}/target/celt' ./cmd/celt

# Run the Go test suite.
test:
    go test ./...

# Regenerate editors/vscode/syntaxes/cel.tmLanguage.json from the pinned
# tree-sitter-cel version (editors/shared/tree-sitter-cel-version).
grammar:
    node '{{E}}/editors/vscode/scripts/generate-grammar.mjs'

# Install VSCode deps and package the extension into target/celt-0.1.0.vsix.
vscode-package: grammar
    cd '{{E}}/editors/vscode' && npm install --no-audit --no-fund
    mkdir -p '{{E}}/target'
    cd '{{E}}/editors/vscode' && vsce package --out '{{E}}/target'

# Build the tree-sitter-cel grammar and the Rust WASM extension host, then
# package the extension (target/celt-zed.zip). Current Zed loads grammars as
# WASM in the top-level grammars/ dir and launches the LSP via extension.wasm.
zed:
    cd '{{E}}/editors/zed' && ./scripts/build-grammar.sh
    cd '{{E}}/editors/zed' && ./scripts/build-extension.sh
    mkdir -p '{{E}}/target'
    rm -f '{{E}}/target/celt-zed.zip'
    cd '{{E}}/editors/zed' && zip -rq '{{E}}/target/celt-zed.zip' . -x './.gitignore' -x './scripts/*' -x './src/*' -x './target/*' -x './Cargo.toml' -x './Cargo.lock'
