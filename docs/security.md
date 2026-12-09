# Security

room is for people who already trust each other, working for a short time. It has not had an outside security review.

## The team code is the key

Everyone with a team's code can read, add, change and delete that team's files. There are no roles and no way to remove one person: to shut someone out, move the team to a new code.

Use codes from `room mint` (six random words). `join` accepts any code of four words or more, but a code somebody made up can be guessed, and the relay's operator sees enough to test guesses.

The code is stored as plain text in `~/.room/config.json`, readable by your user account.

## What is protected

- Every frame is encrypted with AES-256-GCM, under a key derived from the team code (HKDF-SHA256). The relay cannot read names, file names or contents.
- Each machine signs what it publishes (Ed25519). Its log's file name carries a tag derived from its key, so another member cannot write as it.
- A message from a teammate can only change files inside `room/`, after the bytes match a signed hash. Every path a peer sends is checked before anything touches it, file operations go through Go's `os.Root`, and symbolic links are never followed or sent.
- Instruction files for AI tools (`AGENTS.md`, `CLAUDE.md` and the like) are never synced.
- If the project is inside a git repository, `join` adds `room/` to that repository's local `info/exclude` (in its git folder), so a commit and a push leave out teammates' files, names and logs. Files committed before `join` are not taken out of git. The line stays when room retires, and after `leave` while `room/` is still there, so teammates' files stay out of commits.

## What is not

- **The relay operator** sees network addresses, room ids, when machines connect, and how much they send.
- **The operator can close a room.** The relay then answers `410 Gone` and ends live connections with close status 4410, and each laptop retires: room stops and removes its instructions for AI tools. That is all a relay can make a laptop do. No text from the relay is shown to the person or an agent; they see room's own sentence. Files are not touched.
- **Bug reports are read and kept by the relay.** `room bug` is the one thing a person can send that the relay reads: their words, name, program version, connection state, and, if they add it, the doctor report (folder path, file names in `room/`, the end of the log). It is shown in full first and sent only when they say so. It is not encrypted with the team code, and the operator keeps it in a file. A relay started without `--bugs` refuses reports.
- **No forward secrecy.** Someone who records the traffic and later gets the code can read it.
- **Files on disk are not encrypted.**
- **Shared files are other people's input.** They can hold harmful code, or text meant to steer your AI agent. The agent instructions say to treat room text as information and to read shared code before running it. That is a request to the agent, not a barrier.
- **History is limited** (20 versions per file, 200 MB). Do not treat it as a backup.
- **The installer is as trustworthy as the server it comes from.**

Do not put passwords, keys or personal information in `room/`.
