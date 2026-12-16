#!/bin/sh
# Builds the browser spike: the WebAssembly program and its page.
set -eu
cd "$(dirname "$0")/.."
mkdir -p build/web
GOOS=js GOARCH=wasm go build -o build/web/motty-web.wasm ./cmd/motty-web
rm -f build/web/wasm_exec.js
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" build/web/wasm_exec.js
cp web/index.html build/web/index.html
echo "built build/web"
