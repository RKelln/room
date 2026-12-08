# room

One shared folder per team, on every laptop, through an encrypted relay.

Each person on a team runs `room join <team code> --as <name>` once, in their project folder. A `room/` folder appears. What each person (or their coding agent) saves in it shows up in everyone else's within a few seconds. The relay in the middle forwards encrypted bytes it cannot read and stores nothing.

## What it does

- `room relay` forwards frames between the machines of a room, and can be limited to a list of minted room ids. `room mint <n>` makes team codes (stdout) and their room ids (stderr).
- `room join <code> --as <name>` checks the code with the relay (if the relay can be reached, a wrong one changes nothing, and says which word looks wrong), writes the agent brief, starts room in the background, waits for the team's files, and says who is there. A person or their AI tool can run it. Run by a tool, it also prints the essential rules, because the tool loaded its instructions before they existed.
  - Names appear as typed (`Mei Chen`, `Zoë`, `李伟`). Ids, file names, ask tags and signatures use a plain lowercase form (`meichen`, `zoe`, `member`) plus a tag from the machine's key.
  - It refuses the home folder, Desktop, Documents, Downloads and the top of a disk (`--here` overrides). Run from inside `room/`, it uses that room. Run again from another folder, it moves there, and takes its instructions out of the old one. Joining late with your own work in the project is fine: only `room/` is shared. A `room/` that has been in a different room is refused with nothing changed; `--fresh` renames it to `room-earlier/` and starts an empty one.
- No system service. A background process keeps `room/` in step; every command starts it again if it has stopped (after a restart, say), and restarts it when a newer version has been installed. `room run` restarts it by hand; `room run --foreground` runs it in the terminal.
- The agent brief: a short marked block in the project's `AGENTS.md` and `CLAUDE.md` (created if missing; existing text is kept), and the guide in `room/README.md`. Written locally, never synced. A `room/README.md` with words of somebody's own, including additions to the guide, is kept as `README-before-room.md` (then `-2`, and so on), which is shared like any other file. A linked `AGENTS.md` or `CLAUDE.md` stays a link; one that leads outside the project, or is saved as UTF-16, is left alone. The text is `brief/block.md`, `brief/ROOM.md` and `brief/now.md`.
- Agents add `--agent ai`. The tool's own name is read from its environment (OpenCode, Claude Code, Codex, Gemini CLI, Cursor), so labels and `status` places do not change between chats.
- `room status` prints, in at most 40 lines, what changed since that reader last ran it (the person and their agent each keep their own place): connection, collisions, open asks, teammates' changed files, new log lines, owners, files that are not being shared and why.
- `room who` prints the room as it stands and keeps no place. A person's last line is not proof they are still there.
- `room log "text"` appends to your own log and prints what it logged. `room ask "question"` logs an ask with a tag (`#dev-2`); a line saying `re #dev-2` answers it. `room claim <folder>` records soft ownership in your log and under "Who owns what" in `page.md`, after whatever the team wrote there. `claim poster` and `claim room/poster` are the same.
- Saved in the wrong place: `log`, `ask`, `claim` and `status` say so when a file or folder you name is beside `room/` and not inside it, since only your computer has it.
- `room doctor` checks settings, folder, instructions, disk, background process, relay, clock, team code, connection and teammates, stops at the first failure with one sentence and the next step. `--report` writes one file to hand over: no team code, no keys, no file contents; it does hold your name, folder path, relay address, file names in `room/` and the end of `room.log`.
- `room leave` stops room, removes the brief and guide, and removes room's files from `~/.room`, program included (on Windows the running program has to be deleted by hand). `room/` stays.
- Git: `.git` is never shared. A clone belongs beside `room/`; `join` and `doctor` say so if they find one inside. `git bundle` makes a single file `room/` can carry.
- Every file version is signed. Two edits made without seeing each other collide: the later one wins, the other is kept in `room/history/` with a line in its author's log. Replaced and deleted files go to `room/history/` (20 per file, 200 MB in total).
- Not shared: dotfiles except `.gitignore` and `.roomignore`, `node_modules`, `__pycache__`, `venv`, `AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, `.cursorrules`, Office lock files (`~$...`), `Thumbs.db`, `desktop.ini`, symbolic links, ignored files, files over 25 MB. Room limits: 500 MB, 5,000 files.

Not built yet: the local web page and API, `history`, `restore`, `test`.

## When a room is over

room does not go on for ever on a laptop whose owner forgot `leave`. It **retires**: stops, removes its blocks from `AGENTS.md` and `CLAUDE.md` and its guide, and does not start again. Nothing of the person's is deleted. `join` revives it. This happens when:

- **The operator closes the room.** The relay's address answers the connection with HTTP `410 Gone`. Any web server can do it; no new relay build is needed. For Caddy, in place of the proxy to the relay: `respond /v1/* 410` (one team only: use that room's `/v1/<room id>`). Keep the name and certificate up for some weeks, for laptops that were asleep. Only a 410 from the relay's own host counts.
- **Nothing answers.** The room has not been reached for 7 days, and attempts have failed for 5 minutes now.

A refused code (403), an unreachable relay, a sign-in page or a relay restart does not retire anyone by itself: they are waited out, unless they go on until the 7 days are up. Taking a code off the relay's list is therefore not the same as closing the room. While the relay cannot be reached, attempts slow from every few seconds to every 5 minutes after 12 hours, and the log stays under 10 MB. Nothing starts at boot.

Closing and nothing-answers need this version on the laptop; earlier builds retry until `leave`.

## If an AI tool runs `join`

- Allowed to write in your home folder and use the network (OpenCode, Claude Code without its sandbox): the same as running it yourself.
- Writes limited to the project (a strict sandbox): `join` fails, changes nothing, and says to run it yourself.
- Network blocked: set up, "NOT connected", and says to run the same command in your own terminal, which takes over.
- The tool ends every process it started when a command finishes: files move only while a command runs. Commands say so; run `room run` once in your own terminal.

## Install

There is no hosted installer yet, so build from source with Go 1.26.4 or later:

```
git clone https://github.com/RKelln/room
cd room
go build -o room ./cmd/room
```

The default relay is `wss://room.ryankelln.com`, which can be limited to minted rooms. To use your own, run `room relay` and pass `--relay` to `join`.

### Hosting installers

`scripts/release.sh <base-url>` builds the six binaries (macOS, Linux and Windows, each arm64 and amd64) and two installers into `dist/`. Serve the contents of `dist/` at `<base-url>`: `install.sh`, `install.ps1`, and `<version>/room-<os>-<arch>` with `SHA256SUMS`. Then people install with:

```
curl -fsSL <base-url>/install.sh | sh      # macOS and Linux
irm <base-url>/install.ps1 | iex           # Windows PowerShell
```

The binary goes to `~/.room/bin/room` (`%USERPROFILE%\.room\bin\room.exe` on Windows), or under `$ROOM_HOME` if that is set. `install.sh` also works in Git Bash on Windows, which several AI tools use. The installer needs no admin rights or sudo, and changes no PATH or shell settings; it prints the full path to run. It checks the download against a sha256 written into the installer itself, and installs nothing if it does not match. `ROOM_BASE_URL` overrides the address the installer downloads from, for testing.

## Try it on one machine

```
go build -o room ./cmd/room
./room mint 1 2> rooms.txt          # prints a six-word code
./room relay --addr 127.0.0.1:8765 --rooms rooms.txt

# two more terminals, each in its own folder
ROOM_HOME=$PWD/.room ./room join <code> --as amira --relay ws://127.0.0.1:8765
ROOM_HOME=$PWD/.room ./room log "hello"
ROOM_HOME=$PWD/.room ./room leave   # when done
```

## Rehearse a team on one machine

`scripts/rehearsal.sh up` builds this tree, mints one code, starts a local relay, joins five peers (each folder with its own `~/.room`), and seeds this repository into `room/project/`, so several agents can work in one room the way they would across five laptops. `check` reads the result from the files — who is listed, what each folder holds, asks and answers, collisions, whether the assembled tree builds — and `down` stops it and keeps the folders as the record.

Two shapes are worth rehearsing: a mixed-skill team with a role each, and a team of coders who bring their own git (which `room` does not sync, with consequences). Check the result from the files, not from an agent's summary.

## How it stays safe

- Every frame is AES-256-GCM encrypted with a key derived from the team code (HKDF-SHA256). The relay sees a room id that does not reveal the code.
- Every machine signs what it publishes (Ed25519). Its folder name carries a tag derived from its key, so nobody else can write as it.
- A message from a teammate can only change files inside `room/`, after the bytes match a signed hash. Every path a peer sends is checked (`internal/safepath`) before anything touches it, and every file operation goes through `os.Root`. Symbolic links are never followed or sent.
- Refusals are counted and logged with a code: `E-PATH`, `E-SIG`, `E-QUOTA`, `E-HASH`, `E-PROTO`, `E-ROOM`.

## Tests

`go test ./... -race` runs a real relay and several peers in one process: logs and files both ways, a late joiner fed by a third machine, a relay restart (including in the middle of a 20 MB transfer), collisions, deletes, ignore rules, the mass-delete guard, another room, an unminted room, and hostile teammates. `go test -short` skips the 20 MB test. Fuzz targets: `safepath.FuzzCheck`, `wire.FuzzDecode`, `wire.FuzzVerifyFileVer`.

## Debugging

`~/.room/room.log` is one JSON line per event. `~/.room/live.json` is the running process's own report (pid, connected, teammates online, files still arriving), rewritten every scan, with the last connection error; a lock on `~/.room/run.lock` keeps one background process per machine (`run.pid` says which), `~/.room/closed` marks a retired room, `~/.room/guide.sha` is how an edited guide is noticed, `~/.room/last-connected` when it was last reached, and `~/.room/run.out` catches anything it prints before its log is open; `~/.room/cursor.json` is where the person's `room status` last left off, `~/.room/cursor-<tool>.json` each agent's. `ROOM_DEBUG=1` adds detail. `ROOM_HOME` moves the state folder, `ROOM_RELAY` sets the relay, `ROOM_NO_AUTOSTART=1` stops commands starting room.

The word list in `internal/words` is the EFF long word list (CC BY 3.0 US, Electronic Frontier Foundation).

## Licence

MIT, see `LICENSE`. The word list keeps its own licence, noted above.
