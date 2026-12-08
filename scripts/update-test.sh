#!/usr/bin/env bash
# Check that people already in a room can update, and go back.
#
# Usage: scripts/update-test.sh [<old ref>]      default: HEAD
#
# "old" is the build people have (the ref); "new" is this working tree. Both are
# released and served on this machine, two people join with the old build, and
# then, with the files checked in both directions at every step:
#   1. one installs the same build again (restart without a new version)
#   2. one updates, the other has not yet
#   3. the other updates
#   4. one goes back to the old build
# The relay stays on the old build throughout. Needs go, git, curl, python3.
# ROOM_TEST_RELAY_PORT and ROOM_TEST_WEB_PORT change the ports (8793, 8794).
set -euo pipefail

ref=${1:-HEAD}
root=$(cd "$(dirname "$0")/.." && pwd)
rport=${ROOM_TEST_RELAY_PORT:-8793}
wport=${ROOM_TEST_WEB_PORT:-8794}
web=http://127.0.0.1:$wport
relay=ws://127.0.0.1:$rport
t=$(mktemp -d "${TMPDIR:-/tmp}/room-update.XXXXXX")
rpid='' wpid=''

cleanup() {
  for p in a b; do
    [ -x "$t/$p/.room/bin/room" ] && ROOM_HOME=$t/$p/.room "$t/$p/.room/bin/room" leave >/dev/null 2>&1 || true
  done
  [ -n "$rpid" ] && kill "$rpid" 2>/dev/null || true
  [ -n "$wpid" ] && kill "$wpid" 2>/dev/null || true
}
trap cleanup EXIT

fail() { echo "FAIL: $*" >&2; echo "left for reading: $t" >&2; exit 1; }
version_in() { sed -nE 's/^[[:space:]]*version[[:space:]]*=[[:space:]]*"([^"]+)".*/\1/p' "$1/cmd/room/main.go" | head -1; }

mkdir -p "$t/old" "$t/new" "$t/www" "$t/a" "$t/b"
(cd "$root" && git archive "$ref") | tar -xf - -C "$t/old"
(cd "$root" && git ls-files -co --exclude-standard | while read -r f; do [ -e "$f" ] && echo "$f"; done | tar -cf - -T -) | tar -xf - -C "$t/new"
old=$(version_in "$t/old")
new=$(version_in "$t/new")
if [ "$old" = "$new" ]; then
  # Give the new build its own number so the two can be told apart.
  sed "s/\"$old\"/\"$new-next\"/" "$t/new/cmd/room/main.go" > "$t/main.go" && mv "$t/main.go" "$t/new/cmd/room/main.go"
  new=$new-next
fi

echo "building old ($ref, $old) and new (working tree, $new)"
for b in old new; do
  (cd "$t/$b" && scripts/release.sh "$web/$b" >"$t/release-$b.log" 2>&1) || fail "release of $b, see $t/release-$b.log"
  cp -R "$t/$b/dist" "$t/www/$b"
done
(cd "$t/old" && go build -o "$t/relaybin" ./cmd/room)

"$t/relaybin" relay --addr "127.0.0.1:$rport" >"$t/relay.log" 2>&1 &
rpid=$!
python3 -m http.server "$wport" --bind 127.0.0.1 -d "$t/www" >"$t/web.log" 2>&1 &
wpid=$!
sleep 1
kill -0 "$rpid" 2>/dev/null || fail "relay did not start (port $rport busy?)"
kill -0 "$wpid" 2>/dev/null || fail "web server did not start (port $wport busy?)"

install() { # install <person> old|new
  curl -fsSL "$web/$2/install.sh" | ROOM_HOME=$t/$1/.room sh >"$t/install-$1.log" 2>&1 || fail "install of $2 for $1: $(cat "$t/install-$1.log")"
}
room() { local p=$1; shift; (cd "$t/$p" && ROOM_HOME=$t/$p/.room "$t/$p/.room/bin/room" "$@"); }
live() { python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get(sys.argv[2],""))' "$t/$1/.room/live.json" "$2"; }

expect() { # expect <person> <version> <pid before, or "">
  local i
  for i in $(seq 1 40); do
    [ "$(live "$1" version 2>/dev/null)" = "$2" ] && [ "$(live "$1" pid)" != "$3" ] && return 0
    sleep 0.25
  done
  fail "$1: running $(live "$1" version) (pid $(live "$1" pid), before $3), wanted a new process on $2"
}

n=0
synced() { # synced <what>: a new file travels each way, earlier ones are still there
  n=$((n + 1))
  local i p
  echo "a$n" >"$t/a/room/a$n.txt"
  echo "b$n" >"$t/b/room/b$n.txt"
  for i in $(seq 1 120); do
    [ -f "$t/b/room/a$n.txt" ] && [ -f "$t/a/room/b$n.txt" ] && break
    sleep 0.25
  done
  for p in a b; do
    for i in $(seq 1 "$n"); do
      [ "$(cat "$t/$p/room/a$i.txt" 2>/dev/null)" = "a$i" ] && [ "$(cat "$t/$p/room/b$i.txt" 2>/dev/null)" = "b$i" ] ||
        fail "$1: $p is missing or has changed files from round $i"
    done
  done
  echo "ok  $1"
}

code=$("$t/relaybin" mint 1 2>/dev/null)
for p in a b; do
  install "$p" old
  room "$p" join "$code" --as "person-$p" --relay "$relay" >"$t/join-$p.log" 2>&1 || fail "join $p: $(cat "$t/join-$p.log")"
done
expect a "$old" ""
synced "both on $old"

pid=$(live a pid)
install a old
# An old installer from before the restart step needs "run".
grep -q config.json "$t/old/scripts/install.sh.in" || room a run >/dev/null
expect a "$old" "$pid"
synced "a installed $old again and restarted"

pid=$(live a pid)
install a new
expect a "$new" "$pid"
synced "a on $new, b still on $old"

pid=$(live b pid)
install b new
expect b "$new" "$pid"
synced "both on $new"

pid=$(live a pid)
install a old
grep -q config.json "$t/old/scripts/install.sh.in" || room a run >/dev/null
expect a "$old" "$pid"
synced "a back on $old, b on $new"

echo "PASS"
cleanup
trap - EXIT
rm -rf "$t"
