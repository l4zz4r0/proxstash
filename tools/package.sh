#!/usr/bin/env bash
# Builds the package of every system. Usage: tools/package.sh VERSION FOLDER
set -euo pipefail
version=$1
mkdir -p "$2"
out=$(cd "$2" && pwd)
cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

build() { # os arch name program linker-flags
  local dir=$work/$3
  mkdir "$dir"
  CGO_ENABLED=0 GOOS=$1 GOARCH=$2 go build -trimpath -ldflags "-s -w -X main.version=$version ${5:-}" -o "$dir/$4" .
  cp -r README.md README.it.md LICENSE CHANGELOG.md licenses "$dir/"
  if [ "$1" = linux ]; then
    tar czf "$out/proxstash-$3.tar.gz" --owner=0 --group=0 -C "$dir" .
  else
    rm -f "$out/proxstash-$3.zip"
    (cd "$dir" && zip -qr "$out/proxstash-$3.zip" .)
  fi
}
build linux amd64 linux-x64 proxstash
build linux arm64 linux-arm64 proxstash
build windows amd64 windows-x64 ProxStash.exe "-H windowsgui"
build darwin arm64 macos-apple-silicon proxstash
build darwin amd64 macos-intel proxstash
cd "$out" && sha256sum proxstash-*.tar.gz proxstash-*.zip > SHA256SUMS
