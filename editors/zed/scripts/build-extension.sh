#!/usr/bin/env bash
# Builds the Zed extension host (src/lib.rs) to WebAssembly at extension.wasm.
# Uses the fenix Rust toolchain from the `.#editors` nix shell (wasm32-wasip2
# target is provided by the toolchain; see rust-toolchain.toml).
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$HERE/.."
OUT="$ROOT/extension.wasm"

cd "$ROOT"

cargo build --release --target wasm32-wasip2

cp "target/wasm32-wasip2/release/celt_extension.wasm" "$OUT"
echo "built $OUT"