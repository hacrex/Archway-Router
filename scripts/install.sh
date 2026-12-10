#!/bin/sh
# Install Archway on Linux or macOS.
#   ARCHWAY_REPO=owner/archway sh install.sh [--service] [--dir ~/.local/bin] [--version v0.9.0]
#   sh install.sh --from-dir ./dist      (use a release archive or binary you already have)
# It downloads the release for your system, checks its SHA-256, installs the
# binary, then runs "archway setup". Nothing is written outside the install
# directory and Archway's own config folder.
set -eu

DIR="${HOME}/.local/bin"; VERSION="latest"; SERVICE=0; FROM=""
while [ $# -gt 0 ]; do
  case "$1" in
    --dir) DIR="$2"; shift 2 ;;
    --version) VERSION="$2"; shift 2 ;;
    --service) SERVICE=1; shift ;;
    --from-dir) FROM="$2"; shift 2 ;;
    -h|--help) sed -n '2,7p' "$0"; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
done

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in linux|darwin) ;; *) echo "unsupported system: $os (on Windows use install.ps1)" >&2; exit 1 ;; esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) echo "unsupported CPU: $(uname -m)" >&2; exit 1 ;;
esac

tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
name="archway_${os}_${arch}"

if [ -n "$FROM" ]; then
  if [ -f "$FROM/$name.tar.gz" ]; then tar -xzf "$FROM/$name.tar.gz" -C "$tmp"
  elif [ -f "$FROM/$name" ]; then cp "$FROM/$name" "$tmp/archway"
  else cp "$FROM/archway" "$tmp/archway"; fi
else
  : "${ARCHWAY_REPO:?set ARCHWAY_REPO=owner/repo (the GitHub repository that publishes the releases)}"
  if [ "$VERSION" = "latest" ]; then base="https://github.com/$ARCHWAY_REPO/releases/latest/download"
  else base="https://github.com/$ARCHWAY_REPO/releases/download/$VERSION"; fi
  echo "Downloading $name from $ARCHWAY_REPO ($VERSION)"
  curl -fsSL "$base/$name.tar.gz" -o "$tmp/$name.tar.gz"
  curl -fsSL "$base/checksums.txt" -o "$tmp/checksums.txt"
  want=$(grep " $name.tar.gz\$" "$tmp/checksums.txt" | cut -d' ' -f1)
  [ -n "$want" ] || { echo "no checksum listed for $name.tar.gz" >&2; exit 1; }
  if command -v sha256sum >/dev/null 2>&1; then got=$(sha256sum "$tmp/$name.tar.gz" | cut -d' ' -f1)
  else got=$(shasum -a 256 "$tmp/$name.tar.gz" | cut -d' ' -f1); fi
  [ "$got" = "$want" ] || { echo "checksum mismatch, refusing to install" >&2; exit 1; }
  tar -xzf "$tmp/$name.tar.gz" -C "$tmp"
fi

mkdir -p "$DIR"
install -m 0755 "$tmp/archway" "$DIR/archway"
echo "Installed $DIR/archway"
case ":$PATH:" in *":$DIR:"*) ;; *) echo "Add $DIR to your PATH, for example: export PATH=\"$DIR:\$PATH\"" ;; esac

"$DIR/archway" setup
if [ "$SERVICE" = 1 ]; then "$DIR/archway" service install; fi
