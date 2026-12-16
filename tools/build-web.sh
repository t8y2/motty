#!/bin/sh
# Builds the browser build: the full workbench and its page.
set -eu
cd "$(dirname "$0")/.."
mkdir -p build/web
GOOS=js GOARCH=wasm go build -ldflags="-s -w" -o build/web/motty-full.wasm ./cmd/motty
# The module is tens of megabytes; the relay serves this copy to browsers that
# accept gzip.
gzip -9 -k -f build/web/motty-full.wasm
go run ./tools/brotliwasm build/web/motty-full.wasm
rm -f build/web/wasm_exec.js
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" build/web/wasm_exec.js
cp web/full.html build/web/full.html
# The loading screen shows the product mark while the module compiles.
cp assets/lockup-dark.png build/web/lockup-dark.png
echo "built build/web"
