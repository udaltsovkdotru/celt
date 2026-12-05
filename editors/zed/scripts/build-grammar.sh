#!/usr/bin/env bash
# Compiles the tree-sitter-cel grammar to WASM at grammars/cel.wasm for Zed.
# Current Zed loads grammars as WebAssembly (grammars/<name>.wasm), not .so.
#
# Usage:
#   ./scripts/build-grammar.sh                # clone bufbuild/tree-sitter-cel and build
#   TREE_SITTER_CEL_DIR=/path ./scripts/build-grammar.sh   # build from a local checkout
#   CEL_TREE_SITTER_VERSION=<sha> ./scripts/build-grammar.sh  # override the pinned version
#
# The tree-sitter-cel version is pinned in ../shared/tree-sitter-cel-version
# (a commit SHA), the same pin the TextMate grammar generator
# (../shared/generate-tmgrammar.mjs) uses, so Zed and the TextMate grammar stay
# in sync.
#
# Requires: git and the `tree-sitter` CLI (which manages its own WASM toolchain).
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
VERSION="${CEL_TREE_SITTER_VERSION:-$(cat "$HERE/../../shared/tree-sitter-cel-version")}"
OUT="$HERE/../grammars"
SRC="${TREE_SITTER_CEL_DIR:-}"
TMP=""

if [ -z "$SRC" ]; then
  TMP="$(mktemp -d)"
  git init -q "$TMP/tree-sitter-cel"
  git -C "$TMP/tree-sitter-cel" remote add origin https://github.com/bufbuild/tree-sitter-cel
  git -C "$TMP/tree-sitter-cel" fetch -q --depth 1 origin "$VERSION"
  git -C "$TMP/tree-sitter-cel" checkout -q --detach FETCH_HEAD
  SRC="$TMP/tree-sitter-cel"
fi

if [ ! -f "$SRC/src/parser.c" ]; then
  (cd "$SRC" && tree-sitter generate)
fi

mkdir -p "$OUT"

# tree-sitter build --wasm uses the wasi-sdk clang that the CLI downloads and
# caches under ~/.local/cache/tree-sitter (no separate emscripten needed).
(cd "$SRC" && tree-sitter build --wasm -o "$OUT/cel.wasm")

[ -n "$TMP" ] && rm -rf "$TMP"
echo "built $OUT/cel.wasm"