#!/usr/bin/env bash
# Build release binaries and the two installers.
#
# Usage: scripts/release.sh <base-url>      e.g. scripts/release.sh https://example.com/room
#
# Optional, built into the binaries:
#   ROOM_DEFAULT_RELAY=wss://relay.example.org   join uses it when none is given
#   ROOM_GUIDE_EXTRA=rules.md                    your rules, added to the guide
#                                                that AI agents read (8 KB at most)
#
# Output, all under dist/ (git-ignored):
#   dist/install.sh                          installer for macOS and Linux
#   dist/install.ps1                         installer for Windows PowerShell
#   dist/<version>/room-<os>-<arch>[.exe]    the binaries
#   dist/<version>/SHA256SUMS
#
# Served layout: upload the CONTENTS of dist/ so that they appear under <base-url>:
#   <base-url>/install.sh
#   <base-url>/install.ps1
#   <base-url>/<version>/room-linux-amd64   (and the other binaries, SHA256SUMS)
#
# The installers carry the expected sha256 of each binary, baked in here, so the
# hash does not come from the same place as the binary.
set -euo pipefail

[ $# -eq 1 ] || { echo "usage: $0 <base-url>" >&2; exit 2; }
base=${1%/}
case $base in http://*|https://*) ;; *) echo "base-url must start with http:// or https://" >&2; exit 2;; esac

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"

version=$(grep -E '^[[:space:]]*version[[:space:]]*=[[:space:]]*"' cmd/room/main.go | head -1 | sed -E 's/.*"([^"]+)".*/\1/')
[ -n "$version" ] || { echo "could not read version from cmd/room/main.go" >&2; exit 1; }

ldflags="-s -w"
relay=${ROOM_DEFAULT_RELAY:-}
if [ -n "$relay" ]; then
  case $relay in *[[:space:]\'\"]*) echo "ROOM_DEFAULT_RELAY must not hold spaces or quotes" >&2; exit 2;; ws://?*|wss://?*) ;; *) echo "ROOM_DEFAULT_RELAY must start with ws:// or wss://" >&2; exit 2;; esac
  ldflags="$ldflags -X main.defaultRelay=$relay"
fi
rules=${ROOM_GUIDE_EXTRA:-}
if [ -n "$rules" ]; then
  # Read from where the script was run, not from the repository.
  case $rules in /*) ;; *) rules=$OLDPWD/$rules ;; esac
  [ -f "$rules" ] || { echo "ROOM_GUIDE_EXTRA: no such file: $rules" >&2; exit 2; }
  [ "$(wc -c < "$rules")" -le 8192 ] || { echo "ROOM_GUIDE_EXTRA must be 8 KB at most" >&2; exit 2; }
  ldflags="$ldflags -X github.com/RKelln/room/brief.extra=$(base64 < "$rules" | tr -d '\n')"
fi

if command -v sha256sum >/dev/null 2>&1; then
  sha() { sha256sum "$1" | cut -d' ' -f1; }
else
  sha() { shasum -a 256 "$1" | cut -d' ' -f1; }
fi

out=dist/$version
rm -rf "$out"
mkdir -p "$out"

targets="darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64 windows/arm64"
: > "$out/SHA256SUMS"
subs=()
for t in $targets; do
  os=${t%/*}; arch=${t#*/}
  name=room-$os-$arch
  [ "$os" = windows ] && name=$name.exe
  echo "building $name"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "$ldflags" -o "$out/$name" ./cmd/room
  h=$(sha "$out/$name")
  echo "$h  $name" >> "$out/SHA256SUMS"
  subs+=("@SHA_${os}_${arch}@" "$h")
done
subs+=("@BASE_URL@" "$base" "@VERSION@" "$version")

render() { # template output
  local text
  text=$(cat "$1"; echo x); text=${text%x}
  local i
  for ((i = 0; i < ${#subs[@]}; i += 2)); do
    text=${text//"${subs[i]}"/${subs[i+1]}}
  done
  case $text in *@SHA_*@*|*@BASE_URL@*|*@VERSION@*) echo "unfilled placeholder in $1" >&2; exit 1;; esac
  printf '%s' "$text" > "$2"
}
render scripts/install.sh.in dist/install.sh
render scripts/install.ps1.in dist/install.ps1
chmod 755 dist/install.sh

echo
if [ -n "$relay" ]; then
  echo "default relay: $relay"
else
  echo "NO default relay built in: people must run join with --relay (set ROOM_DEFAULT_RELAY to change that)"
fi
[ -z "$rules" ] || echo "added to the agent guide: $rules"
echo "room $version built in dist/. Upload the contents of dist/ so that it is served at $base/"
