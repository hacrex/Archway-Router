#!/bin/sh
# Cross-compile six archives with licenses, per-binary SBOMs and checksums.
set -eu
VERSION="${1:-dev}"
case "$VERSION" in *[!a-zA-Z0-9._+-]*|'') echo "Invalid version" >&2; exit 1;; esac
export GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOFLAGS= GOEXPERIMENT= CGO_ENABLED=0
python3 scripts/release-evidence.py lint
if [ "$VERSION" != dev ] && [ -n "$(git status --porcelain)" ]; then
  echo "Release requires a clean Git checkout" >&2; exit 1
fi
rm -rf dist && mkdir dist
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT HUP INT TERM
for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  os=${t%/*}; arch=${t#*/}; name="archway_${os}_${arch}"
  bin=archway; [ "$os" = windows ] && bin=archway.exe
  stage="$work/$name"; mkdir "$stage"
  GOOS=$os GOARCH=$arch go build -buildvcs=true -trimpath -ldflags "-s -w -X main.version=$VERSION -X main.repo=${GITHUB_REPOSITORY:-}" -o "$stage/$bin" ./cmd/archway
  python3 scripts/release-evidence.py emit "${os}_${arch}" "$VERSION" "$stage/$bin" "$stage"
  cp "$stage/sbom.spdx.json" "dist/$name.spdx.json"
  if [ "$os" = windows ]; then
    (cd "$stage" && zip -qr "$OLDPWD/dist/$name.zip" .)
  else
    tar -czf "dist/$name.tar.gz" -C "$stage" .
  fi
done
cp scripts/install.sh scripts/install.ps1 dist/
(cd dist && sha256sum archway_* install.sh install.ps1 > checksums.txt)
python3 scripts/release-evidence.py verify dist
echo "Built and verified $(ls dist | wc -l) files in dist/"
