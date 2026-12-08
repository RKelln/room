# Testing

Everything here runs on one machine, with a local relay, and works with any coding agent or none.

## Automatic

```
go test ./... -race
scripts/update-test.sh [<ref>]
```

The first runs a real relay and several peers in one process. The second releases the build at `<ref>` and the working tree, installs them from a local web server, and checks that two people can update, keep syncing while only one has, and go back. It uses ports 8793 and 8794.

`go test -short ./...` skips the 20 MB transfer. Fuzz targets: `safepath.FuzzCheck`, `wire.FuzzDecode`, `wire.FuzzVerifyFileVer`. If you keep a `.avoid-words` file at the top of the repository (not committed), a test fails when the program or the agent instructions contain a word in it.

Neither one covers a real network, sleep and wake, `install.ps1`, or what an agent does with the instructions.

## Rehearsal: several agents in one room

```
scripts/rehearsal.sh up       # builds, starts a relay, joins 5 peers, seeds this repository
scripts/rehearsal.sh check    # who is here, files, asks, answers, collisions, does it build
scripts/rehearsal.sh down     # stops it all; the folders stay
```

Folders go in `../room-trial` (`--dir` or `ROOM_TRIAL_DIR` to change). `--peers`, `--names`, `--seed DIR`, `--seed none`, `--port` and `--git` are described at the top of the script.

Give each agent one peer. Run them as separate sessions, in whatever tools you have; different tools and models in one room is the better test. Each needs only this:

```
Your folder:  <dir>/p<N>
Run room as:  ROOM_HOME=<dir>/p<N>/.room <dir>/room
Start with:   cd <dir>/p<N> and run that with: status --agent ai
Read room/README.md once, in full.
Your task:    <one part of the work, and where in room/ it goes>
Stop when your part is done and logged.
```

Two things that look like bugs and are not: `who` lists only people who have written a log line, and the online count can read zero for a few seconds after a join. Do not build over `<dir>/room` while it runs: room restarts when its program changes.

Useful shapes:

- **Mixed skills.** Some agents write research or design documents, others build from them. Do not summarize the documents in the builders' tasks: whether they go and read them is what you are testing.
- **Coders with git** (`--git`). Clones go beside `room/`, not inside. Putting one inside shows what goes wrong: histories stay on one machine while files travel.

## Judge from the files

Do not take an agent's summary as evidence. Run `check`, read `room/page.md` and `room/log/`, run what was built, and ask:

- Did each document arrive before someone needed it? What was guessed instead?
- Did any agent answer or promise for its person?
- Were asks answered? How long did they wait?
- Were there collisions, and was anything lost?
- Did an agent wait for something nobody was going to write?

## Real machines

Before relying on room, on each operating system people will bring:

1. Install from your release address.
2. `join`, with another computer already in the room.
3. A file each way.
4. Close the lid or restart, then `room status`.
5. Run the install line again with a new build, and check `room version`.
6. `leave`, and check that `room/` is still there.
