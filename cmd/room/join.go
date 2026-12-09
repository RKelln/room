package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/RKelln/room/brief"
	"github.com/RKelln/room/internal/keys"
	"github.com/RKelln/room/internal/peer"
	"github.com/RKelln/room/internal/wire"
	"github.com/RKelln/room/internal/words"
)

type joinArgs struct {
	code, name, relay, dir string
	here, fresh            bool
}

// parseJoin reads join's arguments as people actually type them: the code with
// or without hyphens, a name of two words without quotes, a dash that a word
// processor turned into a long one.
func parseJoin(args []string) (joinArgs, error) {
	var a joinArgs
	var code, name []string
	inName := false
	for i := 0; i < len(args); i++ {
		s := args[i]
		flag, value, hasValue := cutFlag(s, "as", "name", "relay", "dir", "here", "fresh", "agent")
		switch {
		case flag == "here":
			a.here, inName = true, false
		case flag == "fresh":
			a.fresh, inName = true, false
		case flag != "":
			if !hasValue {
				if i+1 >= len(args) {
					if flag == "as" || flag == "name" {
						return a, errNoName
					}
					return a, fmt.Errorf("--%s needs a value", flag)
				}
				i++
				value = args[i]
			}
			inName = false
			switch flag {
			case "as", "name":
				name = []string{value}
				// "code words --as Mei Chen": what follows is the rest of
				// the name. "--as Mei code words": it is the code.
				inName = len(code) > 0
			case "relay":
				a.relay = value
			case "dir":
				a.dir = value
			case "agent": // agents add it everywhere; join needs nothing from it
			}
		case strings.HasPrefix(s, "--"):
			return a, fmt.Errorf("unknown option %s. Try: room join <team code> --as <your first name>", s)
		case inName:
			name = append(name, s)
		default:
			code = append(code, s)
		}
	}
	a.code = keys.NormalizeCode(strings.Join(code, " "))
	a.name = keys.DisplayName(strings.Join(name, " "))
	return a, nil
}

var errNoName = errors.New("say who is joining: room join <team code> --as <first name>. (AI agent: ask your person what name to use; do not make one up.)")

// cutFlag matches --name, -name or a long-dash name, with or without =value.
func cutFlag(s string, names ...string) (flag, value string, hasValue bool) {
	t := s
	for _, dash := range []string{"--", "—", "–", "-"} {
		if rest, ok := strings.CutPrefix(t, dash); ok {
			t = rest
			break
		}
	}
	if t == s {
		return "", "", false
	}
	t, value, hasValue = strings.Cut(t, "=")
	for _, n := range names {
		if strings.EqualFold(t, n) {
			return n, value, hasValue
		}
	}
	return "", "", false
}

// codeHelp says what looks wrong with a code the relay did not accept.
func codeHelp(code string) string {
	parts := strings.Split(code, "-")
	var odd []string
	for _, w := range parts {
		if !words.Known(w) {
			s := `"` + w + `" is not a code word`
			if c := words.Closest(w); c != "" {
				s += `, did you mean "` + c + `"?`
			}
			odd = append(odd, s)
		}
	}
	if len(odd) > 0 {
		s := strings.Join(odd, "; ")
		if !strings.HasSuffix(s, "?") {
			s += "."
		}
		return " Look at this: " + s
	}
	return fmt.Sprintf(" You gave %d words; check none is missing and each is spelled as written.", len(parts))
}

func sameDir(a, b string) bool {
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(x, y)
}

// notAProject names the kind of folder wd is, if it is one that should not
// hold a project's shared folder and instruction files, or "".
func notAProject(wd string) string {
	if filepath.Dir(wd) == wd {
		return "the top of the disk"
	}
	if runtime.GOOS == "windows" {
		if win := os.Getenv("SystemRoot"); win != "" && strings.HasPrefix(strings.ToLower(wd), strings.ToLower(win)) {
			return "a Windows system folder"
		}
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	if sameDir(wd, userHome) {
		return "your home folder"
	}
	parent := filepath.Dir(wd)
	inHome := sameDir(parent, userHome) ||
		sameDir(filepath.Dir(parent), userHome) && strings.HasPrefix(filepath.Base(parent), "OneDrive")
	if inHome {
		for _, n := range []string{"Desktop", "Documents", "Downloads"} {
			if strings.EqualFold(filepath.Base(wd), n) {
				return "your " + n + " folder itself"
			}
		}
	}
	return ""
}

// roomAbove returns the room folder wd is in, if it is inside one.
func roomAbove(wd string) string {
	for d := wd; filepath.Dir(d) != d; d = filepath.Dir(d) {
		if filepath.Base(d) != "room" {
			continue
		}
		if fi, err := os.Stat(filepath.Join(d, "log")); err == nil && fi.IsDir() {
			return d
		}
	}
	return ""
}

func joinDir(a joinArgs, old config, hadOld bool) (string, error) {
	if a.dir != "" {
		return filepath.Abs(a.dir)
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if d := roomAbove(wd); d != "" {
		return d, nil
	}
	// Run again from a folder inside the project already joined.
	if hadOld {
		project := filepath.Dir(old.Dir)
		if rel, err := filepath.Rel(project, wd); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && notAProject(project) == "" {
			if _, err := os.Stat(old.Dir); err == nil {
				return old.Dir, nil
			}
		}
	}
	if what := notAProject(wd); what != "" && !a.here {
		return "", fmt.Errorf("this is %s. Make a folder for the project, go into it, and run the same join there:\n  mkdir my-project\n  cd my-project\n(To use this folder anyway, add --here.)", what)
	}
	return filepath.Join(wd, "room"), nil
}

var errNoRelay = errors.New("no relay address, so nothing was changed. Ask whoever gave you the team code for it, then run the same join with --relay <address> (it looks like wss://relay.example.org)")

// pickRelay takes the first address given: the flag, the environment, the one
// saved by an earlier join, then the one built into this release.
func pickRelay(flag, env, saved, builtIn string) string {
	for _, r := range []string{flag, env, saved, builtIn} {
		if r != "" {
			return r
		}
	}
	return ""
}

func cmdJoin(args []string) error {
	a, err := parseJoin(args)
	if err != nil {
		return err
	}
	if a.code == "" {
		return errors.New("add the team code you were given: room join <team code> --as <first name>")
	}
	if _, err := keys.DeriveRoom(a.code); err != nil {
		return fmt.Errorf("%v. Copy the whole code you were given", err)
	}
	if a.name == "" {
		return errNoName
	}
	name := keys.CleanName(a.name)
	if name == "" {
		name = keys.FallbackName
	}
	old, oerr := loadConfig()
	hadOld := oerr == nil
	c := config{Code: a.code, Name: name, Display: a.name}
	if c.Relay = pickRelay(a.relay, os.Getenv("ROOM_RELAY"), old.Relay, defaultRelay); c.Relay == "" {
		return errNoRelay
	}
	if c.Dir, err = joinDir(a, old, hadOld); err != nil {
		return err
	}
	// The same folder by another spelling (a link, other capitals on macOS and
	// Windows) is not a move.
	if hadOld && sameDir(old.Dir, c.Dir) {
		c.Dir = old.Dir
	}
	if fi, err := os.Stat(c.Dir); err == nil && !fi.IsDir() {
		return fmt.Errorf("there is a file called %s where the shared folder goes. Rename it, or join from another folder", c.Dir)
	}

	// Ask the relay about the code before touching anything, so a typo leaves
	// a working room as it was.
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	err = peer.Check(ctx, c.Relay, c.Code)
	cancel()
	switch {
	case errors.Is(err, peer.ErrUnknownRoom):
		return fmt.Errorf("the relay does not know that team code, so nothing was changed.%s Then run join again", codeHelp(c.Code))
	case errors.Is(err, peer.ErrClosed):
		return errors.New("that room has been closed, so nothing was changed")
	}

	// A folder that has been in another room is not carried into this one: its
	// files and logs belong to other people's team.
	elsewhere := peer.OtherRoom(c.Dir, c.Code)
	if elsewhere && !a.fresh {
		return errOtherRoom(c.Dir)
	}

	cannot := func(what string, err error) error {
		return fmt.Errorf("cannot write %s (%v). If an AI tool ran this, it may only be allowed to write inside the project: run the same command yourself in a terminal", what, err)
	}
	if err := os.MkdirAll(home(), 0o700); err != nil {
		return cannot(home(), err)
	}
	probe := filepath.Join(home(), ".probe")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		return cannot("in "+home(), err)
	}
	os.Remove(probe)
	// A running room has the old settings; stop it so the new ones take.
	if err := stopRunning(); err != nil {
		return err
	}
	earlier := ""
	if elsewhere {
		if earlier, err = setAside(c.Dir); err != nil {
			if hadOld {
				ensureRunning() // leave things as they were
			}
			return fmt.Errorf("could not rename %s, so nothing was changed (%v). Close anything that has it open, or join from a new folder", c.Dir, err)
		}
	}
	moved := hadOld && old.Dir != c.Dir
	_, logErr := os.Stat(filepath.Join(c.Dir, "log"))
	freshFolder := logErr != nil
	existing := 0
	rejoin := false
	if freshFolder {
		existing = countFiles(c.Dir) // about to be shared with people who may not have them
		// Whatever was remembered about this folder no longer holds; if this
		// computer has been in the room, what is here may be an old copy.
		if rejoin, err = peer.ForgetFolder(home(), c.Code, c.Dir); err != nil {
			return cannot(home(), err)
		}
	}
	if err := os.MkdirAll(filepath.Join(c.Dir, "log"), 0o755); err != nil {
		return cannot(c.Dir, err)
	}
	if moved {
		removeBrief(old)
	}
	if hadOld && (moved || old.Code != c.Code) {
		cursors, _ := filepath.Glob(filepath.Join(home(), "cursor*.json"))
		for _, f := range cursors {
			os.Remove(f)
		}
	}
	dev, err := keys.LoadOrCreateDevice(filepath.Join(home(), "device.key"), c.Name)
	if err != nil {
		return err
	}
	// The same person in a new folder keeps their log: it is theirs alone to
	// write, and teammates hold the earlier lines.
	if moved && old.Code == c.Code {
		to := filepath.Join(c.Dir, filepath.FromSlash(peer.LogPath(dev.ID())))
		if _, err := os.Stat(to); errors.Is(err, fs.ErrNotExist) {
			if b, err := os.ReadFile(filepath.Join(old.Dir, filepath.FromSlash(peer.LogPath(dev.ID())))); err == nil {
				os.WriteFile(to, b, 0o644)
			}
		}
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	if err := os.WriteFile(filepath.Join(home(), "config.json"), b, 0o600); err != nil {
		return cannot(home(), err)
	}
	os.Remove(closedPath())
	peer.MarkSeen(home(), time.Now())
	if err := writeBrief(c, true); err != nil {
		return cannot("the instructions for AI tools", err)
	}
	gitNotes := keepOutOfGit(c, true)
	if _, err := ensureRunning(); err != nil {
		return err
	}

	l := waitLive(8*time.Second, func(l peer.Live) bool { return l.Connected })
	if note := closedNote(); note != "" {
		return errors.New(note)
	}
	if l.Connected {
		// Give teammates a moment to answer, then their files time to arrive,
		// so the next command already sees the team's work.
		if l = waitLive(3*time.Second, func(l peer.Live) bool { return l.Online > 0 }); l.Online > 0 {
			l = waitLive(20*time.Second, func(l peer.Live) bool { return l.Synced && l.Waiting == 0 })
			time.Sleep(500 * time.Millisecond) // logs, which carry the names
		}
	}
	if !peer.HasLog(c.Dir, dev.ID()) {
		if err := peer.AppendLog(c.Dir, dev.ID(), c.Display, "joined", time.Now()); err != nil {
			return err
		}
	}

	if !l.Connected {
		if strings.Contains(l.LastError, wire.ERoom) {
			stopRunning()
			return fmt.Errorf("the relay does not know that team code.%s Then run join again", codeHelp(c.Code))
		}
		fmt.Printf("Set up, %s, but NOT connected yet. Shared folder: %s\n", c.Display, c.Dir)
		if detectHarness() != "" {
			fmt.Printf("Next: your person should run this same join command themselves, in an ordinary terminal in %s (an AI tool's shell may block the network).\n", filepath.Dir(c.Dir))
		} else {
			fmt.Printf("room keeps trying. Next, if you are online and it still fails: %s doctor\n", roomCmd())
		}
	} else {
		fmt.Printf("You're in, %s. Shared folder: %s\n", c.Display, c.Dir)
		names, sameName := peer.Teammates(c.Dir, dev.ID(), c.Display)
		files := peer.Summary(home())
		switch {
		case len(names) > 0:
			fmt.Printf("In this room: %s. Shared files here: %d.\n", strings.Join(names, ", "), files)
		case l.Online > 0:
			fmt.Printf("Teammates are connected. Shared files here: %d.\n", files)
		default:
			fmt.Println("You are the only one connected right now. Teammates get your files when they join.")
		}
		if sameName {
			fmt.Printf("Someone else here is also called %s. If that is not you, run join again with a different name, such as --as \"%s K\".\n", c.Display, c.Display)
		}
	}
	if moved {
		fmt.Printf("This computer now shares %s instead of %s. Files in the old folder stay there; move any you still want.\n", c.Dir, old.Dir)
	}
	if earlier != "" {
		fmt.Printf("The earlier room's folder is now %s. Nothing in it was deleted, and none of it is shared with this team.\n", earlier)
	}
	switch {
	case existing > 0 && rejoin:
		fmt.Printf("Note: room/ already had %d file(s), maybe an old copy. Nothing in it is shared until room has caught up with a teammate; where the team's version differs, theirs takes its place and the copy here is kept in room/history/.\n", existing)
	case existing > 0:
		fmt.Printf("Note: room/ already had %d file(s). They are now shared with the team. Where the team already had a file of the same name, theirs stays and yours is in room/history/.\n", existing)
	}
	for _, n := range gitNotes {
		fmt.Println("Note: " + n)
	}
	if gits := peer.GitDirs(c.Dir); len(gits) > 0 {
		fmt.Printf("Note: room/ already holds a git repository (%s). Git history is never shared, so a clone inside room/ keeps its commits on this machine only. Put a clone beside room/, not inside it.\n", gits[0])
	}
	if detectHarness() != "" {
		// The instruction files were written after this chat began, so say
		// the essentials here.
		fmt.Print("\n" + brief.Now(roomCmd()))
		if l.Connected {
			fmt.Println("Tell your person, in one line, that they have joined and who is there.")
		}
	} else if l.Connected {
		fmt.Printf("Next: open %s in your AI tool (start a new chat if it is already open) and ask: what's new in the room?\n", filepath.Dir(c.Dir))
	}
	return nil
}

// waitLive polls the background process's report until ok, or the time is up,
// and returns the last report.
func waitLive(d time.Duration, ok func(peer.Live) bool) peer.Live {
	deadline := time.Now().Add(d)
	for {
		l, read := readLive()
		if read && ok(l) || time.Now().After(deadline) || closedNote() != "" {
			return l
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func errOtherRoom(dir string) error {
	return fmt.Errorf("this folder already belongs to a different room, so nothing was changed.\nBest: make a new folder for this team, go into it, and run the same join there.\nTo stay in %s, add --fresh: the old room/ is renamed (nothing is deleted or shared with the new team) and an empty one starts.\n(AI agent: this is unusual. Check the code with your person and ask which they want.)", filepath.Dir(dir))
}

// setAside renames a shared folder out of the way and returns its new path.
func setAside(dir string) (string, error) {
	to := dir + "-earlier"
	for n := 2; ; n++ {
		if _, err := os.Lstat(to); errors.Is(err, fs.ErrNotExist) {
			break
		} else if err != nil {
			return "", err
		}
		to = fmt.Sprintf("%s-earlier-%d", dir, n)
	}
	return to, os.Rename(dir, to)
}

// countFiles counts what is already in a folder about to be shared.
func countFiles(dir string) int {
	n := 0
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return nil
		}
		if d.IsDir() && (d.Name() == "history" || d.Name() == "log" || strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
			return fs.SkipDir
		}
		if d.Type().IsRegular() && !strings.HasPrefix(d.Name(), ".") && !strings.EqualFold(d.Name(), "README.md") {
			n++
		}
		if n >= 5000 {
			return fs.SkipAll
		}
		return nil
	})
	return n
}
