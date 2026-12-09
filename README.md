# room

**Super easy agent-driven group projects: your team and its AI coding agents share their work in real time, with no accounts needed.**

room is for hackathons, workshops and other group projects where everyone brings their own laptop and agent, and nobody should have to sign up for GitHub or anything else to work together. Sharing is encrypted, and teammates can only change what is in the shared folder.

Run `room join` in your project folder and a `room/` folder appears. What one person or their agent saves there shows up on everyone else's machine within a few seconds, through an encrypted relay that cannot read it and stores none of it.

**One person needs to run a relay.** It is the same program (`room relay`), on a server or any machine everyone can reach. There is no public relay to use. Team members need no server and no account. See [hosting](docs/hosting.md), which includes a way to try this with your own computer and no accounts.

## What it looks like

Amira and Ben are making a map of bus stops. Each opens their own project folder, joins with the team code, and starts their own coding agent there:

```
room join <team code> --as Amira --relay wss://relay.example.org
```

From then on they mostly talk to their agents. Amira asks hers to tidy up the list of stops. It saves the result in `room/data/`, claims that folder, notes what it did, and has a question for the team:

```
room claim --agent ai room/data
room log --agent ai "cleaned the bus stop list -> room/data/stops.json"
room ask --agent ai "should the map show closed stops?"
```

Ben asks his agent "what's new in the room?" The file is already on his laptop, and the agent reads:

```
$ room status --agent ai
room: connected, 1 teammate computer online.
open asks (tell your person; answer only with what they say: room log --agent ai "re <tag>: answer"):
  amira-1 13:48 [Amira/ai] should the map show closed stops?
files changed by teammates:
  room/data/stops.json  new, by Amira at 13:48
  room/page.md  new, by Amira at 13:48
new log lines:
  13:48 [Amira/ai] claim room/data
  13:48 [Amira/ai] cleaned the bus stop list -> room/data/stops.json
owners: room/data/ Amira
```

It tells Ben about the question and waits. Ben says "no, leave them out", the agent logs `re amira-1: leave closed stops out`, and builds the map against Amira's data.

## Why

On a mixed team, each person has an agent working in its own folder on its own laptop. The research, the design and the half of the app someone else built are all somewhere it cannot see, so people become the couriers, pasting files into chats. Not everyone uses git, people use different tools, and a day is too short to teach one setup to all of them.

room gives every agent the same files to read and write:

- **Any agent, any editor.** It is ordinary files, so nothing needs a plugin or an integration.
- **No accounts and no admin rights.** A team code and a name.
- **Made for agents working side by side.** `join` writes short instructions into the project, and agents can see what changed, claim a folder, leave a note, ask the team or keep a shared to-do list.
- **Works where laptops cannot reach each other.** Everything goes out to the relay over one WebSocket connection, which can be ordinary HTTPS on port 443.
- **No host laptop.** Everyone has the whole folder, so one person closing their lid does not stop the others.
- **Ends cleanly.** When the room is closed, room stops and removes its instructions. The files stay.

## Or use something else

| | Better when | What room does differently |
|---|---|---|
| Git and GitHub | you want history, branches and review, and the whole team knows git | files move as they are saved, with nothing to commit, pull or sign up for |
| Dropbox, Google Drive | the team already shares one, or works from browsers and phones | no accounts or sync app, and the server cannot read the files |
| Syncthing | you want mature, long-term sync between your own devices | one code joins a team, with no pairing of devices, and agents get instructions |
| VS Code Live Share | people want to type in the same file together | works across editors and agents, and does not depend on a host staying connected |

room is young, needs someone to run a relay, keeps limited history and has no web interface. For anything long-lived or important, use git.

**Early software.** Most testing has been on Linux. Joining, syncing and updating have been tried on one Apple silicon Mac with macOS 15. The Windows builds compile but they and `install.ps1` have never run on a real machine. There is no hosted installer.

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
| `room task "text" [--to <name>]` | add to the team's to-do list; `room task` alone lists it |
| `room take <tag>` / `room drop <tag>` | say you are doing a task, or not after all |
| `room done <tag> ["where it is"]` | mark a task finished |
| `room doctor` | find out why something is wrong |
| `room bug "what went wrong"` | tell whoever runs the relay; shows the report first |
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
- [Testing](docs/testing.md): tests, rehearsals, real machines.

## Tests

`go test ./... -race` runs a real relay and several peers in one process. [Testing](docs/testing.md) covers the update test, rehearsals with several agents and checks on real machines. `AGENTS.md` is for coding agents working on room.

## Licence

MIT, see `LICENSE`. The word list in `internal/words` is the EFF long word list (CC BY 3.0 US, Electronic Frontier Foundation).
