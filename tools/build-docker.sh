#!/bin/sh
# Builds the browser image: the WebAssembly bundle, a Linux relay binary and an
# image that runs them with /data as its state volume.
#
# The bundle is built on this machine because it needs the sibling viva
# checkout; the relay is cross-compiled for the image. amd64 is the default
# because it is the common server target; set GOARCH=arm64 for an arm64 host.
#
#   GOARCH=amd64 ./tools/build-docker.sh
set -eu
cd "$(dirname "$0")/.."

arch="${GOARCH:-amd64}"

./tools/build-web.sh

mkdir -p build/docker
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" \
    go build -ldflags="-s -w" -o build/docker/motty-relay ./cmd/motty-relay

docker build --platform "linux/$arch" -f docker/Dockerfile \
    -t "${IMAGE:-motty-web:dev}" build
