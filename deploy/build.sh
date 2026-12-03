#!/bin/sh
# Builds the production binary: linux/amd64, static (CGO off, modernc SQLite), version = commit.
#   deploy/build.sh            → build/tablero-<version>-linux-amd64
#   VERSION=<commit> deploy/build.sh   (CI: the version is given)
set -eu
cd "$(dirname "$0")/.."
version=${VERSION:-$(git describe --always --dirty --abbrev=7)}
out="build/tablero-${version}-linux-amd64"
mkdir -p build
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${version}" -o "$out" ./cmd/tablero
echo "$out"
