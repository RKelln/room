// room: one shared folder per team, on every laptop, through an encrypted relay.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/RKelln/room/internal/keys"
	"github.com/RKelln/room/internal/peer"
	"github.com/RKelln/room/internal/relay"
	"github.com/RKelln/room/internal/wire"
	"github.com/RKelln/room/internal/words"
)

const (
	version    = "0.3.2"
	maxLogFile = 10 << 20
)

// defaultRelay is empty in the source. A release can build one in, so that its
// users do not have to type it: see scripts/release.sh.
var defaultRelay string

type config struct {
	Code    string `json:"code"`
	Name    string `json:"name"`              // plain form, used in the id
	Display string `json:"display,omitempty"` // as the person typed it
	Relay   string `json:"relay"`
	Dir     string `json:"dir"` // the room folder
}

func main() {
	if len(os.Args) < 2 {
		usage(os.Stderr)
		os.Exit(2)
	}
	var err error
	if wantsHelp(os.Args[1:]) {
		usage(os.Stdout)
		return
	}
	// Agents are told to add --agent to the everyday commands and add it to
	// others too; those take no label, so drop it.
	switch os.Args[1] {
	case "run", "doctor", "leave":
		os.Args = append(os.Args[:2], withoutAgent(os.Args[2:])...)
	}
	switch os.Args[1] {
	case "join":
		err = cmdJoin(os.Args[2:])
	case "run":
		err = cmdRun(os.Args[2:])
	case "doctor":
		err = cmdDoctor(os.Args[2:])
	case "leave":
		err = cmdLeave(os.Args[2:])
	case "log":
		err = cmdLog(os.Args[2:])
	case "status":
		err = cmdStatus(os.Args[2:])
	case "who":
		err = cmdWho(os.Args[2:])
	case "ask":
		err = cmdAsk(os.Args[2:])
	case "claim":
		err = cmdClaim(os.Args[2:])
	case "task", "tasks":
		err = cmdTask(os.Args[2:])
	case "take":
		err = cmdTake(os.Args[2:])
	case "done":
		err = cmdDone(os.Args[2:])
	case "drop":
		err = cmdDrop(os.Args[2:])
	case "bug":
		err = cmdBug(os.Args[2:])
	case "relay":
		err = cmdRelay(os.Args[2:])
	case "mint":
		err = cmdMint(os.Args[2:])
	case "close":
		err = cmdClose(os.Args[2:])
	case "version":
		fmt.Println("room", version)
	default:
		fmt.Fprintf(os.Stderr, "room: there is no command %q.\n\n", os.Args[1])
		usage(os.Stderr)
		os.Exit(2)
	}
	if err == errQuiet {
		os.Exit(1)
	}
	if err != nil {
		// One plain line. No stack traces in a room.
		fmt.Fprintln(os.Stderr, "room:", err)
		os.Exit(1)
	}
}

// wantsHelp is true for "help", "--help" and "<command> --help".
func wantsHelp(args []string) bool {
	switch args[0] {
	case "help", "-h", "--help":
		return true
	}
	return len(args) == 2 && (args[1] == "--help" || args[1] == "-h")
}

func usage(w io.Writer) {
	fmt.Fprint(w, `room `+version+`: one shared folder, room/, for your team

  room join <team code> --as <name>   run once, in your project folder
      [--relay <address>]             the relay to use, if you were given one
  room status                         what changed since I last looked
  room who                            who is here, and what each person last did
  room log "text"                     tell the team something, in one line
  room ask "question"                 ask the team; stays open until a line says "re <tag>"
  room claim <folder> [--release]     say a folder is mine (or no longer mine)
  room task "text" [--to <name>]      add to the team's to-do list; "room task" alone lists it
  room take <tag>                     say you are doing a task (room take ben-3)
  room drop <tag>                     give a task back
  room done <tag> ["where it is"]     mark a task finished
  room run                            restart it (any command starts it if it stopped)
  room doctor [--report]              something wrong? this says what, and what to do
  room bug "what went wrong" [--doctor]
                                      tell whoever runs the relay; shows the report first
  room leave                          stop and remove room from this computer; room/ stays

AI agents add --agent ai to status, log, ask, claim, task, take, drop, done and bug.

  room relay [--addr host:port] [--rooms file] [--max-per-room n] [--bugs file]
             [--closed file]          run a relay (the server side)
  room mint <n>                       make n team codes and their room ids
  room close <team code|room id|all> --closed <file>
                                      close rooms for good, on the relay's server;
                                      give the relay's file by its full path,
                                      such as /var/lib/room/closed.txt
`)
}

func home() string {
	if h := os.Getenv("ROOM_HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".room")
}

var errNotJoined = errors.New("this computer has not joined a room")

func loadConfig() (config, error) {
	var c config
	b, err := os.ReadFile(filepath.Join(home(), "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return c, fmt.Errorf("%w. In your project folder run: %s join <team code> --as <your first name>", errNotJoined, roomCmd())
	}
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("settings file is damaged (%s). Run room join again", filepath.Join(home(), "config.json"))
	}
	if c.Display == "" {
		c.Display = c.Name
	}
	return c, nil
}

// flags pulls --name value pairs out of args, wherever they are, and returns
// the rest. People type the code first and the flag after it.
func flags(args []string, names ...string) (map[string]string, []string, error) {
	out := map[string]string{}
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		n, v, hasValue := cutFlag(a, names...)
		if n == "" {
			if strings.HasPrefix(a, "--") {
				return nil, nil, fmt.Errorf("unknown option %s", a)
			}
			rest = append(rest, a)
			continue
		}
		if !hasValue {
			if i+1 >= len(args) {
				return nil, nil, fmt.Errorf("--%s needs a value", n)
			}
			i++
			v = args[i]
		}
		out[n] = v
	}
	return out, rest, nil
}

func cmdRun(args []string) error {
	fg := false
	for _, a := range args {
		if a == "--foreground" {
			fg = true
		} else {
			return errors.New("room run takes only --foreground")
		}
	}
	c, err := loadConfig()
	if err != nil {
		return err
	}
	if note := closedNote(); note != "" {
		fmt.Println(note)
		return nil
	}
	if err := checkFolder(c); err != nil {
		return err
	}
	if fg {
		release, err := takeLock()
		if err != nil {
			return err
		}
		defer release()
		writeBrief(c, false)   // keep the guide current with this binary; best effort
		keepOutOfGit(c, false) // a repository made since join; nobody to tell here, doctor says it
		err = run(c)
		if errors.Is(err, peer.ErrClosed) || errors.Is(err, peer.ErrStale) {
			if rerr := retire(c, err); rerr != nil {
				return rerr
			}
			fmt.Println(closedNote())
			return nil
		}
		return err
	}
	// "run" is the fix for "it seems stuck", so it always starts afresh.
	if err := stopRunning(); err != nil {
		return err
	}
	if _, err := ensureRunning(); err != nil {
		return err
	}
	l := waitLive(8*time.Second, func(l peer.Live) bool { return l.Connected })
	switch {
	case closedNote() != "":
		fmt.Println(closedNote())
	case l.Connected:
		fmt.Println("room is running and connected.")
	default:
		fmt.Printf("room is running but has not connected yet. It keeps trying; to find out why: %s doctor\n", roomCmd())
	}
	return nil
}

// checkFolder fails plainly if the shared folder is not where join left it.
func checkFolder(c config) error {
	if fi, err := os.Stat(c.Dir); err != nil || !fi.IsDir() {
		return fmt.Errorf("the shared folder %s is gone (was the project folder moved or renamed?). Nothing is being shared or deleted. Go into the project folder where it is now and run: %s join <team code> --as %q", c.Dir, roomCmd(), c.Display)
	}
	return nil
}

func cmdLeave(args []string) error {
	if len(args) > 0 {
		return errors.New("room leave takes no arguments")
	}
	c, cerr := loadConfig()
	if errors.Is(cerr, errNotJoined) {
		if _, err := os.Stat(filepath.Join(home(), "bin")); err != nil {
			fmt.Println("room is not set up on this computer. Nothing to do.")
			return nil
		}
	}
	if err := stopRunning(); err != nil {
		return err
	}
	if cerr == nil {
		for _, r := range removeBrief(c) {
			fmt.Println("removed", r)
		}
		// While room/ is there it holds teammates' files and logs, so git
		// goes on leaving it out of commits; the line goes with room/.
		if _, err := os.Stat(c.Dir); err == nil {
			if ex := gitExcludeKept(c); ex != "" {
				fmt.Printf("Git still leaves room/ out of commits on this computer. To undo that, delete room's two lines in %s.\n", ex)
			}
		} else if ex := removeGitExclude(c); ex != "" {
			fmt.Println("removed room's line in", ex)
		}
	}
	// Only room's own files, never the whole folder: ROOM_HOME may point anywhere.
	h := home()
	for _, name := range []string{"config.json", "device.key", "state.json", "live.json", "run.pid", "run.lock", "run.out", "room.log", "room.log.old", "doctor-report.txt", "closed", "last-connected", "guide.sha", "git-exclude", "manifests", "staging"} {
		os.RemoveAll(filepath.Join(h, name))
	}
	if cs, _ := filepath.Glob(filepath.Join(h, "cursor*.json")); cs != nil {
		for _, f := range cs {
			os.Remove(f)
		}
	}
	binNote := ""
	if left := removeProgram(filepath.Join(h, "bin")); left != "" {
		binNote = " Windows will not delete a running program: to remove the last piece, delete " + left + " by hand."
	}
	os.Remove(h) // only if now empty
	fmt.Printf("room has stopped and been removed from %s. Nothing starts by itself.%s\n", h, binNote)
	if cerr == nil {
		fmt.Printf("Your copy of everything the team shared stays in %s.\n", c.Dir)
	}
	return nil
}

// removeProgram deletes what the installers put in bin, and bin if that
// leaves it empty. It returns the path of a program that would not go, or "".
func removeProgram(bin string) (left string) {
	for _, pattern := range []string{"room", "room.exe", "room.exe.old*", ".room-download*"} {
		found, _ := filepath.Glob(filepath.Join(bin, pattern))
		for _, f := range found {
			if err := os.Remove(f); err != nil {
				left = f
			}
		}
	}
	os.Remove(bin)
	return left
}

func openLog() (*slog.Logger, func(), error) {
	f, err := openCapped(filepath.Join(home(), "room.log"), maxLogFile/2)
	if err != nil {
		return nil, nil, err
	}
	level := slog.LevelInfo
	if os.Getenv("ROOM_DEBUG") != "" {
		level = slog.LevelDebug
	}
	var w io.Writer = f
	if os.Getenv("ROOM_QUIET") == "" {
		w = io.MultiWriter(f, os.Stderr)
	}
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level})), f.Close, nil
}

func run(c config) error {
	log, closeLog, err := openLog()
	if err != nil {
		return err
	}
	defer closeLog()
	p, err := peer.New(peer.Config{Home: home(), RoomDir: c.Dir, Code: c.Code, Name: c.Name, Display: c.Display, RelayURL: c.Relay, Version: version, Log: log})
	if err != nil {
		return err
	}
	if os.Getenv("ROOM_QUIET") == "" {
		fmt.Printf("You are %s. Shared folder: %s\nRelay: %s\nRunning in this window. Ctrl-C to stop.\n", p.ID(), c.Dir, c.Relay)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("start", "version", version)
	return p.Run(ctx)
}

// me loads the settings and this machine's identity, and the label for log
// lines ("Amira" or "Amira/claude").
func me(label string) (config, *keys.Device, string, error) {
	c, err := loadConfig()
	if err != nil {
		return c, nil, "", err
	}
	if note := closedNote(); note != "" {
		return c, nil, "", errors.New(note)
	}
	if err := checkFolder(c); err != nil {
		return c, nil, "", err
	}
	dev, err := keys.LoadOrCreateDevice(filepath.Join(home(), "device.key"), c.Name)
	if err != nil {
		return c, nil, "", err
	}
	who := c.Display
	if label != "" {
		who += "/" + label
	}
	background() // any command starts room again if it has stopped
	if note := closedNote(); note != "" {
		return c, nil, "", errors.New(note)
	}
	return c, dev, who, nil
}

func withoutAgent(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		if n, _, has := cutFlag(args[i], "agent"); n != "" {
			if !has {
				i++
			}
			continue
		}
		out = append(out, args[i])
	}
	return out
}

// agentArgs pulls --agent out of args. Written with nothing after it, it
// still means "an agent is asking".
func agentArgs(args []string) (label, cursor string, rest []string, err error) {
	for i, a := range args {
		if n, _, has := cutFlag(a, "agent"); n != "" && !has && i == len(args)-1 {
			args = append(args[:i:i], a+"=ai")
		}
	}
	f, rest, err := flags(args, "agent")
	if err != nil {
		return "", "", nil, err
	}
	v, given := f["agent"]
	label, cursor = reader(v, given)
	return label, cursor, rest, nil
}

// selfCmd is this program's full path. Advice and the brief use roomCmd,
// which quotes it when needed.
func selfCmd() string {
	if p, err := os.Executable(); err == nil {
		return p
	}
	return "room"
}

func cmdLog(args []string) error {
	label, _, rest, err := agentArgs(args)
	if err != nil {
		return err
	}
	text := strings.Join(rest, " ")
	if peer.CleanLine(text) == "" {
		return errors.New(`say what happened, in one line: room log "added room/poster/poster.png"`)
	}
	c, dev, who, err := me(label)
	if err != nil {
		return err
	}
	now := time.Now()
	if err := peer.AppendLog(c.Dir, dev.ID(), who, text, now); err != nil {
		return err
	}
	// Say so: an agent that sees nothing cannot tell a logged line from a
	// command it only meant to run.
	fmt.Printf("logged: %s [%s] %s\n", now.Format("15:04"), who, peer.CleanLine(text))
	if peer.TooLong(text) {
		fmt.Println("Note: that was too long for one line and was cut. Put the detail in a file in room/ and log where it is.")
	}
	found, unknown := peer.Answers(c.Dir, text)
	if len(found) > 0 {
		fmt.Printf("That answers %s.\n", strings.Join(found, ", "))
	}
	for _, tag := range unknown {
		if t, _ := peer.FindTask(c.Dir, tag); len(t) > 0 {
			fmt.Printf("Note: %s is a task, so this is a comment on it and it stays open. When it is finished: %s done%s %s\n", tag, roomCmd(), agentFlag(label), tag)
		} else {
			fmt.Printf("Note: nobody has asked %s, so no ask was answered.\n", tag)
		}
	}
	notePaths(c, text)
	return nil
}

// notePaths warns about files named in text that teammates will not find.
func notePaths(c config, text string) {
	wd, err := os.Getwd()
	if err != nil {
		return
	}
	for _, n := range peer.Mentions(c.Dir, wd, text) {
		fmt.Println("Note:", n)
	}
}

func cmdStatus(args []string) error {
	// Each reader keeps their own place, so a person checking status does not
	// use up what their agent has yet to see, and the other way round.
	_, cursor, rest, err := agentArgs(args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return errors.New("room status takes no arguments except --agent ai")
	}
	if note := closedNote(); note != "" {
		fmt.Println(note)
		return nil
	}
	c, dev, _, err := me("")
	if note := closedNote(); note != "" {
		fmt.Println(note) // it has just learned the room is over
		return nil
	}
	if err != nil {
		return err
	}
	dropOldCursors(home(), time.Now())
	out, err := peer.Status(home(), c.Dir, dev.ID(), cursor, roomCmd(), time.Now())
	if err != nil {
		return err
	}
	fmt.Print(out)
	return nil
}

// cmdWho prints the room as it stands: who is here and what each person last
// did. It moves no cursor, so it can be run as often as an agent likes.
func cmdWho(args []string) error {
	if _, _, rest, err := agentArgs(args); err != nil || len(rest) > 0 {
		return errors.New("room who takes no arguments")
	}
	if note := closedNote(); note != "" {
		fmt.Println(note)
		return nil
	}
	c, dev, _, err := me("")
	if note := closedNote(); note != "" {
		fmt.Println(note) // it has just learned the room is over
		return nil
	}
	if err != nil {
		return err
	}
	out, err := peer.Who(home(), c.Dir, dev.ID(), roomCmd(), time.Now())
	if err != nil {
		return err
	}
	fmt.Print(out)
	return nil
}

func cmdAsk(args []string) error {
	label, _, rest, err := agentArgs(args)
	if err != nil {
		return err
	}
	text := strings.Join(rest, " ")
	if peer.CleanLine(text) == "" {
		return errors.New(`say what you are asking: room ask "which map should we use?"`)
	}
	c, dev, who, err := me(label)
	if err != nil {
		return err
	}
	var tag string
	err = withTagLock(func() error {
		tag, err = peer.Ask(c.Dir, dev.ID(), c.Name, who, text, time.Now())
		return err
	})
	if err != nil {
		return err
	}
	fmt.Printf("asked the team, as %s. Nobody is alerted, so say it out loud too. An answer is a log line with \"re %s\"; status shows the ask until then.\n", tag, tag)
	notePaths(c, text)
	return nil
}

func cmdClaim(args []string) error {
	release := false
	var kept []string
	for _, a := range args {
		if n, _, _ := cutFlag(a, "release"); n != "" {
			release = true
		} else {
			kept = append(kept, a)
		}
	}
	label, _, rest, err := agentArgs(kept)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return errors.New("name one folder: room claim room/app/map")
	}
	c, dev, who, err := me(label)
	if err != nil {
		return err
	}
	wd, _ := os.Getwd()
	folder, err := peer.ResolveFolder(c.Dir, wd, rest[0])
	if err != nil {
		return err
	}
	if err := peer.Claim(c.Dir, dev.ID(), c.Display, who, folder, release, time.Now()); err != nil {
		return err
	}
	shown := peer.RoomPath(c.Dir, folder)
	if release {
		fmt.Printf("%s is no longer yours (logged).\n", shown)
		return nil
	}
	fmt.Printf("%s is yours: logged, and listed under \"Who owns what\" in room/page.md.\n", shown)
	if others := peer.Others(c.Dir, folder, c.Display); len(others) > 0 {
		fmt.Printf("Note: %s also claims it. Agree between you whose it is.\n", strings.Join(others, " and "))
	}
	if note := peer.Unshared(c.Dir, folder); note != "" {
		fmt.Println("Note:", note)
	} else if _, err := os.Stat(filepath.Join(c.Dir, filepath.FromSlash(folder))); err != nil {
		fmt.Printf("It is empty so far. Save the work inside %s: only room/ is shared.\n", shown)
	}
	return nil
}

// cmdTask adds a task, or with no text lists the open ones.
func cmdTask(args []string) error {
	if note := closedNote(); note != "" {
		fmt.Println(note)
		return nil
	}
	// --to first: agentArgs refuses options it does not know.
	to, toGiven := "", false
	var kept []string
	for i := 0; i < len(args); i++ {
		if n, v, has := cutFlag(args[i], "to"); n != "" {
			if !has {
				if i+1 >= len(args) || isFlag(args[i+1]) {
					return errors.New(`--to needs a name: room task "make the logo" --to Mei (put a name with a space in quotes: --to "Mei Chen")`)
				}
				i++
				v = args[i]
			}
			to, toGiven = peer.CleanFor(v), true
			continue
		}
		kept = append(kept, args[i])
	}
	label, _, rest, err := agentArgs(kept)
	if err != nil {
		return err
	}
	text := strings.Join(rest, " ")
	if peer.CleanLine(text) == "" {
		if toGiven {
			return errors.New(`say what needs doing: room task "make the logo" --to Mei`)
		}
		if note := closedNote(); note != "" {
			fmt.Println(note)
			return nil
		}
		c, dev, _, err := me("")
		if err != nil {
			return err
		}
		fmt.Print(peer.TaskList(c.Dir, dev.ID(), roomCmd(), agentFlag(label)))
		return nil
	}
	c, dev, who, err := me(label)
	if err != nil {
		return err
	}
	if strings.EqualFold(to, "anyone") {
		to = ""
	}
	if to != "" {
		// --to Mei Chen, unquoted: "Chen" ended up in the text.
		// That is a guess, so it only stops when the longer name is someone's.
		if len(rest) > 0 {
			both := to + " " + rest[len(rest)-1]
			if peer.IsDisplayName(c.Dir, both) {
				return fmt.Errorf("nothing was added: put the name in quotes, --to %q, or it is read as %q plus a word of the task", both, to)
			}
		}
	}
	var tag string
	err = withTagLock(func() error {
		tag, err = peer.AddTask(c.Dir, dev.ID(), c.Name, who, to, text, time.Now())
		return err
	})
	if err != nil {
		return err
	}
	af := agentFlag(label)
	if to == "" {
		fmt.Printf("added %s, for anyone. It is on everyone's list until someone runs: %s done%s %s\n", tag, roomCmd(), af, tag)
	} else {
		fmt.Printf("added %s, for %s. It shows first in their status until someone runs: %s done%s %s\n", tag, to, roomCmd(), af, tag)
		if ok, names := peer.KnownName(c.Dir, to); !ok {
			fmt.Printf("Note: nobody called %q has joined this room yet (here: %s). If that is a typo: %s done%s %s \"typo\", then add it again.\n", to, strings.Join(names, ", "), roomCmd(), af, tag)
		}
	}
	fmt.Println("Nobody is alerted, so say it out loud too.")
	notePaths(c, text)
	return nil
}

// agentFlag is " --agent ai" for advice to an agent, so it copies the
// command it should run.
func agentFlag(label string) string {
	if label != "" {
		return " --agent ai"
	}
	return ""
}

// withTagLock runs f holding a lock in ~/.room, so asks and tasks added at
// once on one machine (an agent's parallel commands) get different tags.
func withTagLock(f func() error) error {
	file, err := os.OpenFile(filepath.Join(home(), "tag.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return f() // no lock is better than no task
	}
	defer file.Close()
	for i := 0; i < 250 && lockFile(file, true) != nil; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	return f()
}

// isFlag reports whether an argument is an option rather than a value.
func isFlag(a string) bool {
	for _, dash := range []string{"--", "—", "–"} {
		if strings.HasPrefix(a, dash) {
			return true
		}
	}
	return false
}

// taskArg pulls the one tag out of args, and the rest as a note.
func taskArg(args []string, cmd string) (label, tag, note string, err error) {
	label, _, rest, err := agentArgs(args)
	if err != nil {
		return "", "", "", err
	}
	if len(rest) == 0 || peer.NormalTag(rest[0]) == "" {
		return "", "", "", fmt.Errorf("name the task by its tag: %s %s ben-3. %s task lists them. (A # before the tag starts a comment in a shell and loses it: leave it out.)", roomCmd(), cmd, roomCmd())
	}
	return label, peer.NormalTag(rest[0]), strings.Join(rest[1:], " "), nil
}

// oneTask finds the single task a tag names, or says why there is none.
func oneTask(c config, tag string) (peer.Task, error) {
	found, isAsk := peer.FindTask(c.Dir, tag)
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		var tags []string
		for _, t := range found {
			tags = append(tags, t.Tag)
		}
		return peer.Task{}, fmt.Errorf("two people wrote %s, so nothing was changed. Use the longer tag of the one you mean: %s (%s task lists them)", tag, strings.Join(tags, " or "), roomCmd())
	case isAsk:
		return peer.Task{}, fmt.Errorf("%s is a question, not a task. Answer it with your person's answer: %s log --agent ai \"re %s: answer\"", tag, roomCmd(), tag)
	}
	return peer.Task{}, fmt.Errorf("there is no task %s. %s task lists them (a new one can take a few seconds to arrive)", tag, roomCmd())
}

func cmdTake(args []string) error {
	label, tag, _, err := taskArg(args, "take")
	if err != nil {
		return err
	}
	c, dev, who, err := me(label)
	if err != nil {
		return err
	}
	t, err := oneTask(c, tag)
	if err != nil {
		return err
	}
	now := time.Now()
	if t.Done {
		// A plain take never undoes a done; reopening is said out loud, with
		// how many dones it answers, so no clock is needed to order it.
		if err := peer.AppendLog(c.Dir, dev.ID(), who, fmt.Sprintf("reopen %s: after %d done", t.Full, t.Dones), now); err != nil {
			return err
		}
	}
	if err := peer.AppendLog(c.Dir, dev.ID(), who, "take "+t.Full, now); err != nil {
		return err
	}
	fmt.Printf("%s is yours (logged): %s\n", t.Tag, t.Text)
	if t.Done {
		fmt.Printf("Note: %s had marked it done, so it is open again.\n", t.DoneBy)
	}
	var others []string
	for _, n := range t.Takers {
		if !strings.EqualFold(n, c.Display) {
			others = append(others, n)
		}
	}
	if len(others) > 0 {
		fmt.Printf("Note: %s took it already. Agree between you who does it.\n", strings.Join(others, " and "))
	}
	return nil
}

func cmdDrop(args []string) error {
	label, tag, _, err := taskArg(args, "drop")
	if err != nil {
		return err
	}
	c, dev, who, err := me(label)
	if err != nil {
		return err
	}
	t, err := oneTask(c, tag)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(t.Takers, func(n string) bool { return strings.EqualFold(n, c.Display) }) {
		fmt.Printf("%s was not yours, so nothing changed: %s\n", t.Tag, t.Text)
		return nil
	}
	if err := peer.AppendLog(c.Dir, dev.ID(), who, "drop "+t.Full, time.Now()); err != nil {
		return err
	}
	fmt.Printf("%s is no longer yours (logged). It stays on the list: %s\n", t.Tag, t.Text)
	return nil
}

func cmdDone(args []string) error {
	label, tag, note, err := taskArg(args, "done")
	if err != nil {
		return err
	}
	c, dev, who, err := me(label)
	if err != nil {
		return err
	}
	_, isAsk := peer.FindTask(c.Dir, tag)
	var t peer.Task
	if !isAsk {
		if t, err = oneTask(c, tag); err != nil {
			return err
		}
		tag = t.Full
	}
	line := "done " + tag
	if peer.CleanLine(note) != "" {
		line += ": " + note
	}
	if err := peer.AppendLog(c.Dir, dev.ID(), who, line, time.Now()); err != nil {
		return err
	}
	switch {
	case isAsk:
		fmt.Printf("closed the ask %s (logged).\n", tag)
	case t.Done:
		fmt.Printf("%s was already marked done by %s; logged again.\n", t.Tag, t.DoneBy)
	default:
		fmt.Printf("%s is done (logged): %s\n", t.Tag, t.Text)
	}
	if peer.CleanLine(note) != "" {
		notePaths(c, note)
	}
	return nil
}

func cmdRelay(args []string) error {
	f, _, err := flags(args, "addr", "rooms", "max-per-room", "bugs", "closed")
	if err != nil {
		return err
	}
	addr := f["addr"]
	if addr == "" {
		addr = "127.0.0.1:8765"
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	allowed, err := allowedRooms(f["rooms"])
	if err != nil {
		return err
	}
	if allowed != nil {
		log.Info("relay accepts minted rooms only", "count", len(allowed))
	} else {
		log.Warn("relay accepts any room id (no --rooms file or ROOM_IDS)")
	}
	rel := relay.New(log, allowed)
	if v, given := f["max-per-room"]; given {
		n, err := strconv.Atoi(v)
		if err != nil || n < 2 || n > wire.MaxAuthors {
			return fmt.Errorf("--max-per-room takes a number from 2 to %d", wire.MaxAuthors)
		}
		rel.MaxPerRoom = n
	}
	if bugs := cmp.Or(f["bugs"], os.Getenv("ROOM_BUGS")); bugs != "" {
		if err := rel.EnableBugs(bugs); err != nil {
			return fmt.Errorf("cannot open the report file: %w", err)
		}
		log.Info("relay takes bug reports", "file", bugs)
	}
	srv := &http.Server{Addr: addr, Handler: rel, ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if closed := cmp.Or(f["closed"], os.Getenv("ROOM_CLOSED")); closed != "" {
		if err := rel.WatchClosed(ctx, closed, relay.ClosedEvery); err != nil {
			return fmt.Errorf("cannot read the closed file: %w", err)
		}
		log.Info("relay closes the rooms listed in a file", "file", closed)
	}
	go func() {
		<-ctx.Done()
		srv.Close()
		rel.Close()
	}()
	log.Info("relay listening", "addr", addr, "version", version)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// allowedRooms reads the room ids a relay accepts: from the --rooms file, or
// else from ROOM_IDS, for hosts that take settings and not files. nil means any.
// ROOM_IDS set but empty is a mistake, not an open relay.
func allowedRooms(file string) ([]string, error) {
	var text string
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		text = string(b)
	} else {
		v, set := os.LookupEnv("ROOM_IDS")
		if !set {
			return nil, nil
		}
		text = strings.ReplaceAll(v, ",", "\n")
	}
	allowed := []string{}
	for _, line := range strings.Split(text, "\n") {
		if id := strings.TrimSpace(line); id != "" && !strings.HasPrefix(id, "#") {
			allowed = append(allowed, id)
		}
	}
	if file == "" && len(allowed) == 0 {
		return nil, errors.New("ROOM_IDS holds no room ids. Make some with room mint, or unset it to accept any room")
	}
	return allowed, nil
}

func cmdMint(args []string) error {
	n := 1
	if len(args) > 0 {
		var err error
		if n, err = strconv.Atoi(args[0]); err != nil || n < 1 || n > 100 {
			return errors.New("room mint <n>, with n from 1 to 100")
		}
	}
	// Codes go to stdout to hand out; room ids to stderr for the
	// relay's --rooms file. The ids do not reveal the codes.
	for i := 0; i < n; i++ {
		code := words.Code(6)
		r, err := keys.DeriveRoom(code)
		if err != nil {
			return err
		}
		fmt.Println(code)
		fmt.Fprintln(os.Stderr, r.ID)
	}
	return nil
}
