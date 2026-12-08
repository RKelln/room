# room: notes for coding agents

room is one shared folder per team, synced through an encrypted relay. Go, with two dependencies. Start with `README.md`, then `docs/reference.md` and `docs/security.md`.

## Layout

- `cmd/room`: the commands, the background process, `doctor`, instruction files
- `internal/peer`: sync, collisions, history, `status`, `who`, retiring
- `internal/relay`, `internal/wire`, `internal/keys`, `internal/safepath`: the relay, the protocol, encryption and signing, path checks
- `brief/`: the text room writes for agents in **its users'** projects. It is not about working on this repository.
- `scripts/`: release, installers, rehearsal, update test

## Check your work

| After changing | Run |
|---|---|
| anything | `gofmt -l .`, `go vet ./...`, `go test ./... -race` |
| anything platform-specific | `GOOS=darwin go vet ./...` and `GOOS=windows go vet ./...` |
| installers, `release.sh`, the background process, saved settings | `scripts/update-test.sh <ref of the last release>` |
| sync, `status`, the briefs | a rehearsal, see `docs/testing.md` |

A passing test on Linux says nothing about macOS or Windows. Say which you ran on.

## Keep these true

- A teammate can only change files inside `room/`. Every path from a peer goes through `internal/safepath`, and file operations through `os.Root`.
- `AGENTS.md`, `CLAUDE.md` and other instruction files are never synced.
- No auto-update, no remote commands, no plugins.
- Limits both ends rely on (`internal/wire`) are part of the protocol, not settings. A protocol change needs a version bump and a decision from the maintainer.
- `leave` removes only what room put there, and never the person's files.
- Messages a person sees are plain, one line where possible, and say what to do next.
- The source holds no relay address, and nothing tied to one event or organisation.

## Safety while testing

`join` writes into the folder it runs in and keeps state in `~/.room`. Test in a temporary folder with `ROOM_HOME` set, against a local relay, and run `room leave` when done. Never join from this repository's own folder: it would add room's block to this file.
