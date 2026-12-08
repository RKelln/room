# room

One shared folder per team, on every laptop, through an encrypted relay.

Each person runs `room join` once in their project folder. A `room/` folder appears. What one person, or their AI coding agent, saves in it shows up on everyone else's machine within a few seconds. The relay in the middle forwards encrypted bytes it cannot read and stores nothing.

It is made for small teams working together for a short time, each with their own laptop and their own coding agent. No accounts, no admin rights, no system service.

**Early software.** The tests and trials so far ran on Linux. macOS and Windows builds compile but have not been tried on real machines, and neither has `install.ps1`. There is no public relay or hosted installer: you run your own.

## Try it on one machine

Needs Go 1.26.4 or later. These commands are for a macOS or Linux shell.

```
git clone https://github.com/RKelln/room
cd room
go build -o room ./cmd/room
./room mint 1 > code.txt 2> rooms.txt      # a six-word team code, and its room id
./room relay --rooms rooms.txt             # leave this running
```

In a second terminal, in the same `room` folder:

```
bin=$PWD/room
code=$(cat code.txt)
mkdir -p /tmp/try/amira /tmp/try/ben

cd /tmp/try/amira
ROOM_HOME=$PWD/.room $bin join $code --as amira --relay ws://127.0.0.1:8765
cd /tmp/try/ben
ROOM_HOME=$PWD/.room $bin join $code --as ben --relay ws://127.0.0.1:8765

echo "hello from ben" > room/hello.txt
sleep 8
cat /tmp/try/amira/room/hello.txt
```

When done, run `ROOM_HOME=$PWD/.room $bin leave` in each of the two folders, and stop the relay with Ctrl-C.

`ROOM_HOME` is only needed to be two people on one machine.

## How a team uses it

Someone runs a relay and gives each team a code and the relay's address ([hosting](docs/hosting.md)). Then each person, in their own project folder:

```
room join <team code> --as <name> --relay wss://relay.example.org
```

| Command | What it does |
|---|---|
| `room status` | what changed since you last looked |
| `room who` | who is here, and what each person last did |
| `room log "text"` | tell the team something, in one line |
| `room ask "question"` | ask the team; stays open until answered |
| `room claim <folder>` | say a folder is yours |
| `room doctor` | find out why something is wrong |
| `room leave` | stop and remove room; `room/` stays |

`join` also writes short instructions into the project's `AGENTS.md` and `CLAUDE.md`, so a coding agent opened there knows how to work in the shared folder. Agents add `--agent ai` to their commands.

## Before you rely on it

- **Anyone with the team code can read, change and delete the team's files.** Earlier versions are kept in `room/history/`, up to a limit.
- Only `room/` is shared. Dotfiles, `.git`, `node_modules`, virtual environments and files over 25 MB are not.
- Edits are whole files. If two people change one file at once, the later one wins and the other goes to `room/history/`.
- It is not a backup and not a replacement for git.

## More

- [Hosting](docs/hosting.md): run a relay, make codes, build installers, close a room.
- [Reference](docs/reference.md): commands, settings, what syncs, limits, files on disk.
- [Security](docs/security.md): what is protected and what is not.

## Tests

`go test ./... -race` runs a real relay and several peers in one process. `go test -short ./...` skips the 20 MB transfer. Fuzz targets: `safepath.FuzzCheck`, `wire.FuzzDecode`, `wire.FuzzVerifyFileVer`.

`scripts/rehearsal.sh up` joins five peers on one machine to a local relay and seeds this repository into `room/project/`, so several agents can be tried in one room. `check` reads the result from the files, and `down` stops it.

If you keep a `.avoid-words` file at the top of the repository (not committed), a test fails when the program or the agent instructions contain any word in it.

## Licence

MIT, see `LICENSE`. The word list in `internal/words` is the EFF long word list (CC BY 3.0 US, Electronic Frontier Foundation).
