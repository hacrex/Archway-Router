#!/bin/sh
# Cross-compile every target into ./dist with checksums. Usage: sh scripts/build-release.sh v0.9.0
set -eu
VERSION="${1:-dev}"
rm -rf dist && mkdir dist
for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  os=${t%/*}; arch=${t#*/}; name="archway_${os}_${arch}"
  bin=archway; [ "$os" = windows ] && bin=archway.exe
  work=$(mktemp -d)
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$VERSION -X main.repo=${GITHUB_REPOSITORY:-}" -o "$work/$bin" ./cmd/archway
  if [ "$os" = windows ]; then (cd "$work" && zip -q "$OLDPWD/dist/$name.zip" "$bin"); else tar -czf "dist/$name.tar.gz" -C "$work" "$bin"; fi
  rm -rf "$work"
done
cp scripts/install.sh scripts/install.ps1 dist/
(cd dist && sha256sum archway_* > checksums.txt)
echo "Built $(ls dist | wc -l) files in dist/"
