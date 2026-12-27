#!/usr/bin/env bash
# Downloads the program of one release and checks it against the list of that release.
set -euo pipefail

if [ -n "${EC_BINARY:-}" ]; then
  [ -f "$EC_BINARY" ] || { echo "::error::There is no program at $EC_BINARY"; exit 1; }
  program="$(cd "$(dirname "$EC_BINARY")" && pwd)/$(basename "$EC_BINARY")"
  echo "program=$program" >> "$GITHUB_OUTPUT"
  exit 0
fi

[[ "$EC_VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "::error::version must look like v0.5.0"; exit 1; }
case "$EC_OS" in
  Linux) os=linux ;;
  macOS) os=darwin ;;
  Windows) os=windows ;;
  *) echo "::error::EvalCircuit has no program for $EC_OS"; exit 1 ;;
esac
case "$EC_ARCH" in
  X64) arch=amd64 ;;
  ARM64) arch=arm64 ;;
  *) echo "::error::EvalCircuit has no program for $EC_ARCH"; exit 1 ;;
esac

file="evalcircuit_${os}_${arch}.tar.gz"
base="${EC_DOWNLOADS:-https://github.com/emanueledenaro/EvalCircuit/releases/download}/$EC_VERSION"
dir="$(mktemp -d "${RUNNER_TEMP:-/tmp}/evalcircuit.XXXXXX")"
cd "$dir"
for name in "$file" checksums.txt; do
  curl -fsSL --retry 3 -o "$name" "$base/$name" || {
    echo "::error::EvalCircuit $EC_VERSION could not be downloaded for $os $arch"
    exit 1
  }
done
expected="$(awk -v f="$file" '$2 == f { print $1 }' checksums.txt)"
if command -v sha256sum > /dev/null; then actual="$(sha256sum "$file")"; else actual="$(shasum -a 256 "$file")"; fi
if [ -z "$expected" ] || [ "${actual%% *}" != "$expected" ]; then
  echo "::error::The downloaded program does not match the checksums of the release"
  exit 1
fi
tar -xzf "$file"
program="$dir/evalcircuit"
[ "$os" != windows ] || program="$program.exe"
"$program" version
echo "program=$program" >> "$GITHUB_OUTPUT"
