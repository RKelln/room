# Hosting

You need one relay that every laptop can reach. It forwards encrypted frames, keeps none of them and cannot read what it carries. The one thing it can keep is bug reports people choose to send, and only if you start it with `--bugs`.

## Make team codes

```
room mint 10 > codes.txt 2> rooms.txt
```

`codes.txt` holds one six-word code per team: hand these out, and keep the file private. `rooms.txt` holds the matching room ids for the relay. A room id does not reveal its code. `mint` makes 1 to 100 at a time.

## Quickest: your own computer and a tunnel

No server and no account. [Cloudflare's quick tunnel](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/do-more-with-tunnels/trycloudflare/) gives a relay on your computer a temporary public address. Install their `cloudflared`, then:

```
room mint 4 > codes.txt 2> rooms.txt
room relay --rooms rooms.txt                       # terminal 1
cloudflared tunnel --url http://localhost:8765     # terminal 2
```

`cloudflared` prints an address like `https://some-words.trycloudflare.com`. Your relay is the same with `wss://` in front.

- **Wait a minute or two before sharing it.** A new name can take that long to work on other computers. If someone's `join` says "NOT connected", room keeps trying and usually gets there by itself.
- The address changes every time you start `cloudflared`. Everyone then runs `join` again with the new one.
- Your computer must stay on, awake and online.
- Cloudflare offers this for trying things out, with no promise it stays up, under their terms. Creating a tunnel can be refused (we saw error 429 once, and it worked a few minutes later), so set it up before people arrive.

Tried once, with a Linux computer and a Mac: files synced both ways, a 20 MB file arrived intact, and syncing still worked after four idle minutes.

## Run the relay

```
room relay --addr 127.0.0.1:8765 --rooms rooms.txt
```

| Option | Default | Meaning |
|---|---|---|
| `--addr` | `127.0.0.1:8765` | where to listen |
| `--rooms` | none | file of room ids to accept, one per line; `#` starts a comment. Without it, `ROOM_IDS` (ids separated by commas or new lines) is used if set |
| `--max-per-room` | 32 | computers connected to one room at once, 2 to 64 |
| `--bugs` | none | take bug reports (`room bug`) into this file, one JSON line each. Without it, `ROOM_BUGS` is used if set; with neither, reports are refused |
| `--closed` | none | file of rooms that are closed for good, read again every 2 seconds; see [Close a room](#close-a-room). Without it, `ROOM_CLOSED` is used if set. The file need not exist yet |

**Bug reports** let people without an account anywhere tell you room misbehaved. Each line has an id (the number the sender was shown), the time, the first 8 characters of the room id, and what they sent. Reports come only from rooms on the `--rooms` list (from any room id if there is no list), at most 10 a room and 100 in all an hour, 64 KB each, and none once the file passes 100 MB. The file is created readable by the relay's user only, who must be able to write where it is. Control characters other than line breaks and tabs are removed, so printing a report cannot change your terminal. It is opened for each report, so it can be moved or deleted while the relay runs. Read it with `jq . bugs.jsonl`, or `jq -r .doctor` for one report's attachment. Anything a person sends is theirs: delete the file when the event is over.

**Always use `--rooms` or `ROOM_IDS` on a relay the internet can reach.** Without it, anyone who finds the relay can use it. The file is read once, at startup: restart after changing it. (The `--closed` file is the one that is read while the relay runs.)

The relay speaks plain HTTP. Put it behind a web server that adds TLS and passes WebSockets through, on its own host name. With Caddy:

```
relay.example.org {
	reverse_proxy 127.0.0.1:8765
}
```

People then use `wss://relay.example.org`. Check it with `curl https://relay.example.org/healthz`, which answers `ok`. Logs are JSON lines on standard error; they include the network address of a refused connection.

### On Fly.io

**Not yet tried on Fly itself.** The container has been built and joined to locally. It needs a Fly account, and may cost money: check [their pricing](https://fly.io/pricing/). Install their `fly` tool and sign in, then from the top of this repository:

```
room mint 10 > codes.txt 2> rooms.txt
fly launch --no-deploy --copy-config        # choose your own app name and region
fly secrets set ROOM_IDS="$(paste -sd, rooms.txt)"
fly deploy --ha=false                       # one machine, no spare
```

Your relay is `wss://<app name>.fly.dev`. Keep it at **one machine** (`fly scale count 1`): two would split a team between them. To change the codes, run `fly secrets set` again. When you are done, `fly apps destroy <app name>`; laptops still in a room retire after 7 days without reaching it.

The `Dockerfile` runs the relay on port 8080 on any container host that provides HTTPS and keeps exactly one copy running. Set `ROOM_IDS` there; it will not start without it.

## Give people the program

Either they build it from source, or you build installers:

```
ROOM_DEFAULT_RELAY=wss://relay.example.org \
  scripts/release.sh https://example.org/room
```

This builds six binaries (macOS, Linux and Windows, each arm64 and amd64) and two installers into `dist/`. Serve the contents of `dist/` at the address you gave. People then run:

```
curl -fsSL https://example.org/room/install.sh | sh      # macOS and Linux
irm https://example.org/room/install.ps1 | iex           # Windows PowerShell
```

The program goes to `~/.room/bin/room` (`%USERPROFILE%\.room\bin\room.exe` on Windows). The installer needs no admin rights, changes no PATH or shell settings, prints the full path to run, and installs nothing if the download does not match the checksum written into it. `install.sh` also works in Git Bash on Windows.

### Built-in settings

| Variable, when running `release.sh` | Effect |
|---|---|
| `ROOM_DEFAULT_RELAY` | `join` uses this relay when none is given, so people need only the code and their name. Without it, they add `--relay`. |
| `ROOM_GUIDE_EXTRA` | a Markdown file of your own rules (8 KB at most), added to the guide that AI agents read in `room/README.md` |

An example rules file:

```
- Use only the languages' standard libraries. Nothing is installed today.
- Stop adding features at 3:00 and check that the app still runs.
```

Agents are asked to follow these; nothing enforces them. The guide is written by each person's own copy of the program, so everyone should install the same release.

## Patch a running event

An update is the install line again. On a computer that has joined, the installer restarts room onto the new program and keeps the room, the name and the files. Nothing updates by itself, so you have to ask people to run it.

1. Fix it, and raise `version` in `cmd/room/main.go`, so that `room version` shows who has the fix.
2. **Do not change what goes over the wire** (`internal/wire`, `internal/keys`, how frames are relayed) during an event. Old and new copies must keep syncing, because not everyone updates at once.
3. `go test ./...`
4. `scripts/update-test.sh <ref of the build people have>`
5. Run `scripts/release.sh` with the same address and the same `ROOM_*` variables as before, and upload `dist/`, keeping the older version folders.
6. Tell people to run the install line again. If their AI tool runs it and says room is not connected, they run `room run` in their own terminal.
7. Check with `room version`.

**To go back**, check out the earlier build, release and upload it, and have people run the install line again. If that build's installer is older than this restart step, they also run `room run`.

The relay can usually stay as it is. Restarting it is safe: computers reconnect by themselves.

## Load test

`roomload` runs the sync code of many computers at once, from this repository, and says whether the relay kept up.

```
go run ./cmd/roomload --relay wss://relay.example.org --codes codes.txt
```

`codes.txt` holds team codes the relay accepts, one per line. By default it uses every code, with 6 computers each, and goes through: everyone connecting at once, a starter project for each team, 5 minutes of small saves, a 5 MB file in every team at the same moment, and everyone reconnecting at once. `--teams`, `--laptops`, `--minutes`, `--every`, `--starter` and `--burst` change that.

- **Run it before anyone joins those codes.** It stops if it hears someone in a room, but cannot see a computer that is asleep or joins later, and that computer would receive the test files.
- The relay keeps nothing, so the codes can be used for real afterwards.
- It all comes from one computer on one network. That computer downloads several hundred MB, and its connection may be the limit before the relay is. Times that are much worse than a local run need that checked first.
- It does not test the Wi-Fi where people will be.

## Close a room

When the event is over, close the rooms on the relay. Each laptop then **retires**, within seconds if it is connected and the next time it connects if not: room stops, removes its instructions from `AGENTS.md` and `CLAUDE.md`, and does not start again. The person's files stay, and git still leaves `room/` out of their commits. `room leave` is the full cleanup, for anyone who wants it.

Start the relay with a closed file (it need not exist yet). Give it by its full path, so that `room close`, run from another folder, writes the same file:

```
room relay --rooms rooms.txt --closed /var/lib/room/closed.txt
```

Then, on the same machine, close every room, or one team by its code or room id:

```
room close all --closed /var/lib/room/closed.txt
room close <team code> --closed /var/lib/room/closed.txt
```

`room close` only appends a line to the file (readable by all, so a relay running as another user can read it): a room id, or `*` for all, with `#` starting a comment. It prints the full room id it closed and the two checks below. `echo '*' >> /var/lib/room/closed.txt` does the same. The relay reads the file every 2 seconds. For a closed room it ends live connections with WebSocket close status 4410 ("room closed") and answers new ones with HTTP `410 Gone`, which room 0.3.0 and 0.3.1 also understand: they reconnect after the close, get the 410 and retire. The journal shows `closed rooms` with `connections_ended`, then `disconnect` with `reason` `room closed`. To check from anywhere:

```
curl -s -o /dev/null -w '%{http_code}\n' https://relay.example.org/v1/<room id>    # 410 once closed
```

With `all`, any room id gives `410`, so `00000000000000000000000000000000` will do. Deleting a line opens that room again for new joins, but laptops that retired stay stopped until someone runs `room join`.

Keep the relay (or the rule below), the name and the certificate up for some weeks, for laptops that were asleep. Taking a code out of `rooms.txt` is not the same as closing: laptops treat a refusal as something to wait out. A room that has not been reached for 7 days also retires by itself.

**When the relay itself is gone**, any web server at its address can close rooms. In Caddy, in place of the proxy:

```
relay.example.org {
	respond /v1/* 410
}
```

Use `/v1/<room id>` to close one team only. Laptops that are connected when you swap it in see it only when they reconnect. This rule has not been tried on a live server; check it with the `curl` line above.

## If the relay is not available

Anyone can run `room relay` on a laptop that the others can reach, for example on a shared hotspot, and the team joins again with `--relay ws://<that laptop's address>:8765`. Start it with `--addr 0.0.0.0:8765`.
