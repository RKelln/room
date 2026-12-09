# Reference

## Commands

| Command | Notes |
|---|---|
| `room join <code> --as <name>` | run once, in the project folder. Options below. |
| `room status [--agent ai]` | at most 40 lines of what changed since that reader last ran it: connection, collisions, copies here that were out of date when room caught up (nothing to merge), this person's work a teammate undid (an earlier version brought back, or a recent version deleted, by someone who had theirs), this person's open tasks (new ones first), open asks, other people's tasks that are new since last time (and a count of the rest), changed files, new log lines, owners, files not being shared and why |
| `room who` | the room as it stands; keeps no place. A person's last line is not proof they are still there. |
| `room log "text" [--agent ai]` | adds a line to your own log and prints it |
| `room ask "question" [--agent ai]` | logs an ask with a tag such as `dev-2`; a log line saying `re dev-2` answers it |
| `room task "text" [--to <name>] [--agent ai]` | adds a task with a tag such as `dev-3`, for one person or (without `--to`) for anyone. Asks and tasks share one counter. `take`, `drop`, `done` and `reopen` lines name the full tag, which adds four characters of the author's key (`dev-3.a5bf`): if two people with the same name write the same tag before seeing each other, both tasks are kept, shown by full tag, and each command still reaches the one meant. Parallel `task` and `ask` commands on one machine take turns, so they never share a tag. With no text, lists open tasks and the latest finished ones. |
| `room task "text" --to "Mei Chen"` | a name with a space goes in quotes; unquoted, room refuses and says so when it can tell |
| `room take <tag> [--agent ai]` | says you are doing it; it moves to your list. Several people may take one; all are shown. Taking a finished task opens it again, with a `reopen` line that records how many dones it saw; otherwise a done is final. Nothing depends on laptop clocks or time zones. |
| `room drop <tag> [--agent ai]` | gives it back; it stays on the list. Changes nothing if you had not taken it. |
| `room done <tag> ["note"] [--agent ai]` | marks it finished; anyone may. Also closes an ask. A `re dev-3` line on a task is a comment and leaves it open. Tags have no `#`, because in a shell it starts a comment; lines written with one by room 0.3.0 still read. |
| `room claim <folder> [--release] [--agent ai]` | soft ownership, recorded in your log and under "Who owns what" in `room/page.md` |
| `room run [--foreground]` | restart the background process, or run it in the terminal |
| `room doctor [--report]` | checks everything in order and stops at the first failure with the next step |
| `room bug "what went wrong" [--doctor] [--send] [--agent ai]` | a report about room itself for whoever runs the relay. Shows the whole report and asks before sending; without a person to answer (an agent's command) it sends nothing and says to add `--send` once the person agrees. `--doctor` adds the last `doctor --report` file. Works only if the relay takes reports. |
| `room leave` | stops room and removes its instructions and its files in `~/.room`; `room/` stays, and so does its line in git's exclude file while `room/` is there (leave says where, to undo it). This is the full cleanup. On Windows the running program must be deleted by hand. |
| `room relay`, `room mint <n>` | see [hosting](hosting.md) |
| `room version`, `room help` | |

`doctor --report` writes one file to hand to whoever is helping. It holds no team code, keys or file contents. It does hold your name, folder path, relay address, file names in `room/` and the end of the log.

`bug` sends what it shows: your words, your name, the program's version and system, whether room is connected (with the last error), and the doctor report if you added `--doctor`. It goes to the relay over the same connection security as the room's address (TLS for `wss://`), but it is not encrypted with the team code: the relay's operator reads it. Up to 10 reports a room an hour.

## join

| Option | Meaning |
|---|---|
| `--as <name>` | your name, shown as typed (`Mei Chen`, `Zoë`, `李伟`). Ids and file names use a plain lowercase form plus a tag from this machine's key. |
| `--relay <address>` | `ws://` or `wss://` |
| `--dir <path>` | use this as the shared folder instead of `./room` |
| `--here` | allow joining from the home folder, Desktop, Documents, Downloads or the top of a disk, which are otherwise refused |
| `--fresh` | if `room/` has been in a different room, rename it to `room-earlier/` and start empty |

The relay address is the first of: `--relay`, `ROOM_RELAY`, the address saved by an earlier join on this machine, the one built into the release. With none, `join` changes nothing and says so.

If the relay can be reached, a wrong code changes nothing, and `join` says which word looks wrong. Run from inside `room/`, it uses that room. Run again from another folder, it moves there and takes its instructions out of the old one. Joining late with your own work in the project is fine: only `room/` is shared.

## Instructions for AI tools

`join` adds a short marked block to `AGENTS.md` and `CLAUDE.md` in the project (creating them if missing, keeping existing text) and writes a guide to `room/README.md`. These are written on each machine and never synced. A `room/README.md` that is somebody's own is kept as `README-before-room.md`. A linked `AGENTS.md` or `CLAUDE.md` stays a link; one that leads outside the project, or is saved as UTF-16, is left alone.

With `--agent ai`, the tool's name is read from its environment (OpenCode, Claude Code, Codex, Gemini CLI, Cursor), so labels stay the same between chats.

`status` keeps a bookmark for each reader, so one reading does not use up another's news: one for the person, and one for each AI tool. Claude Code, Codex and OpenCode also say which chat they are in, so each of their chats has its own; chats of other tools share one. A chat's bookmark is deleted after 3 days unused.

If an AI tool runs `join` itself:

| The tool's sandbox | What happens |
|---|---|
| may write in your home folder and use the network | the same as running it yourself |
| may only write in the project | `join` fails, changes nothing, and says to run it yourself |
| blocks the network | set up but "NOT connected"; run the same command in your own terminal |
| ends every process when a command finishes | files move only while a command runs; run `room run` once in your own terminal |

## What syncs

Everything in `room/` except:

- dotfiles, other than `.gitignore` and `.roomignore`
- `node_modules`, `__pycache__`, `venv`, `.venv`
- `AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, `.cursorrules`
- Office lock files (`~$...`), `Thumbs.db`, `desktop.ini`
- symbolic links
- files over 25 MB
- anything matched by a `.gitignore` or `.roomignore` inside `room/`

A `.git` inside `room/` stays on its machine, so keep clones beside `room/`. `git bundle` makes one file that `room/` can carry.

If the project folder is inside a git repository, `join` adds two marked lines to that repository's local `info/exclude` (in its git folder; `join` prints the exact path, and in a linked worktree it is the one all its worktrees share), so git leaves `room/` out of commits on that computer. The file is never committed or pushed. The lines stay while `room/` does, because it still holds teammates' files and logs: retiring keeps them, and `leave` keeps them and says how to undo it (delete the two marked lines). `leave` takes exactly those lines out only when `room/` is gone. A repository made after `join` is handled when room restarts or by `doctor`. Files of `room/` committed before then stay in git; `git rm -r --cached <the room folder>` untracks them (`join` and `doctor` print the exact command), and room does not run it. git itself is not needed.

A `.gitignore` or `.roomignore` inside `room/` decides what the whole team shares, not only what git sees. Rules for your own clone go in the clone's `.gitignore`.

If more than 10 shared files, and more than half of them, vanish at once, room stops sharing changes and says so.

If `room/log/` goes missing while room runs (the folder moved or was removed, a `git switch`), room shares nothing until it is back, then takes the folder that came back as a possibly old copy, as on a fresh join: nothing from it is shared until room has caught up with a teammate who has everything this computer had before (a newcomer, or a teammate whose folder also came back, is not enough), the team's version replaces any file that differs (the copy that was there goes to `room/history/`, with one "out of date" line in the log, not a collision: there is nothing to merge), a file the team deleted is not brought back, and the person's own log is fetched back from a teammate rather than shared shorter. A file that came back exactly as this computer last had it keeps that version, even one no teammate has yet. If teammates have been online for 10 minutes in all and none has what this computer had, room shares the copy here after all; time with nobody online does not count. The same applies when room starts, or `room join` runs, on a folder without `log/` on a computer that has been in the room before.

This is detected only while room runs, or when room finds `log/` missing at start. A folder emptied and refilled with `log/` while room is stopped, or with `log/` put back before room looked, cannot be told from new work: its differences are shared as edits, and teammates get collisions to merge. A folder marked as another room's is never taken.

## Limits

| | |
|---|---|
| One file | 25 MB |
| One room | 500 MB, 5,000 files |
| One person's log | 4 MB |
| History kept on each machine | 20 versions per file, 200 MB in total |
| Connections per room | 32, set by the relay |

The size limits are fixed in the program, because every machine has to agree on them.

## Updating

Run the install line again. If the computer has joined a room, the installer restarts room on the new program. Settings, name, key and files stay.

Everyone in a room should run the same version. Each computer's signed note of what it has shared also carries its program version, so `status`, `who` and `doctor` say when this computer is behind a teammate's, or name the teammates who are behind it. Only a different protocol stops two computers talking; a different version is a warning. Computers on room 0.3.0 or older do not report a version and are not named.

## Background process and retiring

There is no system service and nothing starts at boot. A background process keeps `room/` in step. Any command starts it again if it has stopped, and restarts it after a newer version is installed.

It **retires** (stops, removes its instructions and guide, stays stopped; your files stay, and git still leaves `room/` out of commits) when the relay closes the room (it answers `410 Gone`, or ends the connection with WebSocket close status 4410), or when the room has not been reached for 7 days and attempts have been failing for 5 minutes. `join` revives it. A refused code, a full room, a sign-in page, a relay restart or any other close is waited out. `room leave` is the full cleanup. While the relay is unreachable, attempts slow to one every 5 minutes after 12 hours.

## Environment variables

| Variable | Effect |
|---|---|
| `ROOM_HOME` | state folder, default `~/.room` |
| `ROOM_RELAY` | relay address for `join` |
| `ROOM_IDS` | room ids `room relay` accepts, when there is no `--rooms` file |
| `ROOM_BUGS`, `ROOM_CLOSED` | `room relay`'s report file and closed file, when there is no `--bugs` or `--closed` |
| `ROOM_DEBUG=1` | more detail in the log |
| `ROOM_NO_AUTOSTART=1` | commands do not start the background process |
| `ROOM_BASE_URL` | installers download from here instead (for testing) |
| `ROOM_DEFAULT_RELAY`, `ROOM_GUIDE_EXTRA` | used by `scripts/release.sh`, see [hosting](hosting.md) |

## Files in `~/.room`

| File | Holds |
|---|---|
| `config.json` | team code, name, relay, folder |
| `device.key` | this machine's signing key |
| `room.log` | one JSON line per event, capped at 10 MB |
| `run.out` | anything printed before the log opens |
| `live.json` | the running process's report: connected, teammates online, files arriving, last error |
| `run.lock`, `run.pid` | keep one background process per machine |
| `cursor.json`, `cursor-<tool>.json`, `cursor-<tool>-<chat>.json` | where each reader's `status` left off |
| `last-connected`, `closed` | for retiring |
| `guide.sha` | how an edited guide is noticed |

Refused input is logged with a code: `E-PATH`, `E-SIG`, `E-QUOTA`, `E-HASH`, `E-PROTO`, `E-ROOM`.
