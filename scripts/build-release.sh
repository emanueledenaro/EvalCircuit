#!/usr/bin/env bash
# Builds the programs of a release, with the web interface inside: scripts/build-release.sh v0.5.0 [folder]
set -euo pipefail
cd "$(dirname "$0")/.."
version="${1:?version, such as v0.5.0}"
out="${2:-dist}"
[ "$version" = "v$(sed -n 's/^const Version = "\(.*\)"$/\1/p' internal/eval/version.go)" ] || {
  echo "$version is not the version written in internal/eval/version.go" >&2
  exit 1
}
[ -f ui/dist/index.html ] || { echo "Build the interface first: (cd ui && npm ci && npm run build)" >&2; exit 1; }
rm -rf "$out" && mkdir -p "$out"
out="$(cd "$out" && pwd)"
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  os="${target%/*}" arch="${target#*/}" name=evalcircuit
  [ "$os" != windows ] || name=evalcircuit.exe
  work="$(mktemp -d)"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -tags embedui -trimpath -ldflags '-s -w' -o "$work/$name" ./cmd/evalcircuit
  cp -R LICENSE examples "$work/"
  tar -czf "$out/evalcircuit_${os}_${arch}.tar.gz" -C "$work" "$name" LICENSE examples
  # Windows opens a zip with two clicks.
  [ "$os" != windows ] || (cd "$work" && zip -qr "$out/evalcircuit_${os}_${arch}.zip" .)
  rm -rf "$work"
done
cd "$out"
if command -v sha256sum > /dev/null; then sha256sum ./*.tar.gz ./*.zip; else shasum -a 256 ./*.tar.gz ./*.zip; fi | sed 's# \./# #' > checksums.txt
cat checksums.txt
