#!/usr/bin/env bash
# Stand up a rehearsal of a small team working in room, on one machine.
#
# Usage:
#   scripts/rehearsal.sh up [--peers N] [--names a,b,c] [--dir PATH] [--port N]
#                           [--seed DIR] [--git]
#   scripts/rehearsal.sh check [--dir PATH]
#   scripts/rehearsal.sh down  [--dir PATH]
#
# What it does: builds this tree, mints one team code, starts a relay on
# 127.0.0.1, then makes N folders, each with its own room state and its own
# name, joins them all to the one team, seeds the project into room/project/
# on the first peer, and waits for it to reach the others. Every peer is a
# separate process with a separate ~/.room, which is what a laptop each looks
# like to the code.
#
# up prints one line per peer: the folder, the ROOM_HOME, and the name. Those
# are the only three things an agent's brief needs (plus the binary path).
#
# --seed DIR copies DIR into room/project/ (default: this repository, so the
# rehearsal works on room itself). --seed none starts with an empty project.
# --git also makes a bare origin at <dir>/origin.git, seeded from the same
# tree, for the variant where a coding team brings its own git remote. room
# never syncs .git, so a clone belongs outside room/.
#
# check answers from files, not from what an agent claims: who is listed, what
# each folder holds, asks made and answered, collisions, and whether the
# assembled tree builds.
#
# Nothing here touches the repository you are in, and nothing is pushed.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
me=$0

usage() {
	sed -n '3,32p' "$me" | sed 's/^# \{0,1\}//'
	exit 2
}

dir=${ROOM_TRIAL_DIR:-$root/../room-trial}
peers=5
names=""
port=8799
seed=$root
makegit=0

cmd=${1:-}
[ -n "$cmd" ] || usage
shift || true

while [ $# -gt 0 ]; do
	case $1 in
	--dir) dir=$2; shift 2 ;;
	--peers) peers=$2; shift 2 ;;
	--names) names=$2; shift 2 ;;
	--port) port=$2; shift 2 ;;
	--seed) seed=$2; shift 2 ;;
	--git) makegit=1; shift ;;
	-h|--help) usage ;;
	*) echo "unknown argument: $1" >&2; usage ;;
	esac
done

bin=$dir/room
pidfile=$dir/relay.pid

# peer names: p1..pN by default, or the list given, which must match --peers.
name_of() { # name_of <index, 1-based>
	if [ -z "$names" ]; then
		echo "p$1"
	else
		local n
		n=$(echo "$names" | tr ',' '\n' | sed -n "${1}p")
		[ -n "$n" ] || { echo "not enough names for $peers peers" >&2; return 1; }
		echo "$n"
	fi
}

peer_dir() { echo "$dir/p$1"; }
peer_home() { echo "$dir/p$1/.room"; }

room_run() { # room_run <peer index> <args...>
	local i=$1; shift
	(cd "$(peer_dir "$i")" && ROOM_HOME="$(peer_home "$i")" "$bin" "$@")
}

up() {
	[ -d "$seed" ] || [ "$seed" = none ] || { echo "seed folder not found: $seed" >&2; exit 1; }
	if [ -f "$pidfile" ] && kill -0 "$(cat "$pidfile")" 2>/dev/null; then
		echo "a rehearsal is already running from $dir (relay pid $(cat "$pidfile"))."
		echo "inspect it with: $me check --dir $dir"
		echo "stop it with:    $me down --dir $dir"
		exit 1
	fi

	mkdir -p "$dir"
	echo "building room -> $bin"
	(cd "$root" && go build -o "$bin" ./cmd/room)

	rm -f "$dir/closed.txt" # a folder used before starts with the room open
	code=$("$bin" mint 1 2> "$dir/rooms.txt")
	echo "team code: $code"

	"$bin" relay --addr "127.0.0.1:$port" --rooms "$dir/rooms.txt" --closed "$dir/closed.txt" > "$dir/relay.log" 2>&1 &
	echo $! > "$pidfile"
	sleep 1
	kill -0 "$(cat "$pidfile")" 2>/dev/null || {
		echo "the relay did not start; see $dir/relay.log" >&2
		exit 1
	}

	# Join every peer at once: each join waits for its own connection, so in
	# sequence this is N x 8s of nothing. Wait only on the joins — a bare
	# `wait` would also wait on the relay, which never exits.
	joinpids=()
	for i in $(seq 1 "$peers"); do
		local n; n=$(name_of "$i")
		mkdir -p "$(peer_dir "$i")"
		(room_run "$i" join "$code" --as "$n" --relay "ws://127.0.0.1:$port" > "$dir/join-p$i.log" 2>&1) &
		joinpids+=($!)
	done
	for p in "${joinpids[@]}"; do wait "$p" || true; done
	for i in $(seq 1 "$peers"); do
		if ! grep -q "You.re in" "$dir/join-p$i.log"; then
			echo "p$i did not connect: $(tail -2 "$dir/join-p$i.log" | tr '\n' ' ')" >&2
			echo "stop this attempt with: $me down --dir $dir" >&2
			exit 1
		fi
	done

	if [ "$seed" != none ]; then
		mkdir -p "$(peer_dir 1)/room/project"
		# .git stays behind: room never syncs dotfiles, and a shared .git in a
		# synced folder is nonsense. dist/ is build output.
		rsync -a --exclude '.git' --exclude 'dist' "$seed"/ "$(peer_dir 1)/room/project"/
	fi
	sleep 6

	# One line so that `who` has a person to list: it lists writers, not joiners.
	room_run 1 log --agent rehearsal "rehearsal started: $peers peers joined" >/dev/null

	if [ "$makegit" = 1 ]; then
		git init -q --bare "$dir/origin.git" 2>/dev/null || true
		if [ "$seed" != none ]; then
			work=$dir/seedwork
			rm -rf "$work"
			rsync -a --exclude '.git' --exclude 'dist' "$seed"/ "$work"/
			(cd "$work" && git init -q && git add -A && git -c user.email=r@local -c user.name=rehearsal commit -qm seed \
				&& git remote add origin "$dir/origin.git" && git push -q origin HEAD:main)
			rm -rf "$work"
		fi
	fi

	echo
	echo "rehearsal up in $dir   (relay pid $(cat "$pidfile"), port $port)"
	echo
	printf '%-4s %-16s %-14s %s\n' peer name folder ROOM_HOME
	for i in $(seq 1 "$peers"); do
		printf '%-4s %-16s %-14s %s\n' "p$i" "$(name_of "$i")" "$(peer_dir "$i")" "$(peer_home "$i")"
	done
	if [ "$makegit" = 1 ]; then
		echo
		echo "git origin (bare): $dir/origin.git   (room does not sync .git)"
		echo "clone outside room/ while working: git clone $dir/origin.git <folder>"
	fi
	echo
	echo "binary: $bin"
	echo "each agent runs, for example:"
	echo "  cd $(peer_dir 2) && ROOM_HOME=$(peer_home 2) $bin status --agent ai"
	echo
	echo "check it from files: $me check --dir $dir"
	echo "close the room:      $bin close all --closed $dir/closed.txt"
	echo "stop it:             $me down  --dir $dir"
}

check() {
	[ -d "$dir" ] || { echo "no rehearsal at $dir" >&2; exit 1; }
	p1=$(peer_dir 1)
	[ -d "$p1/room" ] || { echo "$p1/room is missing: is this a rehearsal folder?" >&2; exit 1; }

	echo "== the room as peer 1 sees it =="
	room_run 1 who || true
	echo
	echo "== folders =="
	(cd "$p1/room" && find . -maxdepth 2 -mindepth 1 -not -path './log*' -not -path './history*' | sort | head -40)
	echo
	echo "== logs: one per person =="
	for f in "$p1"/room/log/*.md; do
		[ -e "$f" ] || continue
		printf '%-22s %s lines\n' "$(basename "$f")" "$(wc -l < "$f" | tr -d ' ')"
	done
	echo
	echo "asks made:      $(grep -h '^\- .*ask #' "$p1"/room/log/*.md 2>/dev/null | wc -l | tr -d ' ')"
	echo "answers given:  $(grep -h 're #' "$p1"/room/log/*.md 2>/dev/null | wc -l | tr -d ' ')"
	echo "collisions:     $(grep -h 'collision:' "$p1"/room/log/*.md 2>/dev/null | wc -l | tr -d ' ')"
	echo "claims:         $(grep -h '^\- .*claim ' "$p1"/room/log/*.md 2>/dev/null | wc -l | tr -d ' ')"
	echo "git repos in room/: $(find "$p1/room" -maxdepth 3 -name .git -not -path '*/node_modules/*' 2>/dev/null | wc -l | tr -d ' ')  (history never syncs; the command now warns)"
	echo
	if [ -f "$p1/room/page.md" ]; then
		echo "== page.md headings =="
		grep -n '^## ' "$p1/room/page.md" || echo "(none)"
		echo
	fi
	if [ -x "$dir/room" ] && [ -d "$p1/room/project/go.mod" ] 2>/dev/null || [ -f "$p1/room/project/go.mod" ]; then
		echo "== does the assembled tree build? =="
		if (cd "$p1/room/project" && go build ./... && go vet ./...); then
			echo "build + vet: ok"
		else
			echo "build + vet: FAILED (that is a finding, not a bug in this script)"
		fi
		echo
		echo "== what the rehearsal changed, against the seed =="
		if [ "$seed" != none ] && [ -d "$seed" ]; then
			diff -rq "$seed" "$p1/room/project" 2>/dev/null | head -30 || true
		fi
	fi
}

down() {
	stopped=0
	if [ -d "$dir" ]; then
		for i in $(seq 1 20); do
			[ -f "$(peer_dir "$i")/.room/config.json" ] || continue
			(room_run "$i" leave >/dev/null 2>&1) || true
			stopped=$((stopped + 1))
		done
	fi
	if [ -f "$pidfile" ]; then
		kill "$(cat "$pidfile")" 2>/dev/null || true
		rm -f "$pidfile"
	fi
	echo "stopped $stopped peer(s); the folders in $dir are kept as the record."
	echo "delete them when you are done reading: rm -rf $dir"
}

case $cmd in
up) up ;;
check) check ;;
down) down ;;
*) usage ;;
esac
