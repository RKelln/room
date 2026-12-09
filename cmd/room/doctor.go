package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/RKelln/room/internal/keys"
	"github.com/RKelln/room/internal/peer"
)

// doctor runs the checks in order and stops at the first failure with one
// plain sentence and the next step. Its output is for a person or their agent.
type doctor struct {
	out   io.Writer
	lines []string
}

func (d *doctor) ok(format string, a ...any) {
	s := "ok    " + fmt.Sprintf(format, a...)
	d.lines = append(d.lines, s)
	fmt.Fprintln(d.out, s)
}

func (d *doctor) note(format string, a ...any) {
	s := "note  " + fmt.Sprintf(format, a...)
	d.lines = append(d.lines, s)
	fmt.Fprintln(d.out, s)
}

// fail prints what is wrong and what to do, and returns the error main prints last.
func (d *doctor) fail(what, next string) error {
	s := "FAIL  " + what
	d.lines = append(d.lines, s, "      Next: "+next)
	fmt.Fprintln(d.out, s)
	fmt.Fprintln(d.out, "      Next: "+next)
	return errQuiet
}

// errQuiet ends the program with status 1 and no further message: the
// failure has been printed already.
var errQuiet = errors.New("")

func cmdDoctor(args []string) error {
	report := false
	for _, a := range args {
		if a == "--report" {
			report = true
		} else {
			return errors.New("room doctor takes only --report")
		}
	}
	d := &doctor{out: os.Stdout}
	err := d.run()
	if report {
		path, rerr := writeReport(d.lines)
		if rerr != nil {
			return rerr
		}
		fmt.Printf("\nReport written to %s.\n  It holds no team code, no keys and no file contents.\n  It does hold your name, the shared folder's path, the relay address, and file names inside room/.\n", path)
	}
	return err
}

func (d *doctor) run() error {
	d.ok("room %s on %s/%s, at %s", version, runtime.GOOS, runtime.GOARCH, selfCmd())

	c, err := loadConfig()
	if err != nil {
		return d.fail("this machine has not joined a room.", roomCmd()+" join <team code> --as <your first name>, in your project folder")
	}
	if _, err := keys.DeriveRoom(c.Code); err != nil {
		return d.fail("the saved team code is not valid ("+err.Error()+").", "run join again with the code your team was given")
	}
	if note := closedNote(); note != "" {
		d.note("%s", note)
		return nil
	}
	d.ok("joined as %s; shared folder %s", c.Display, c.Dir)

	// The folder: there, and writable. A dot name is never synced.
	if fi, err := os.Stat(c.Dir); err != nil || !fi.IsDir() {
		return d.fail("the shared folder "+c.Dir+" is missing.", "if the project folder was moved or renamed, go into it and run join again")
	}
	probe := filepath.Join(c.Dir, ".room-doctor")
	if err := os.WriteFile(probe, []byte("x"), 0o600); err != nil {
		return d.fail("cannot write in "+c.Dir+" ("+err.Error()+").", "check the folder's permissions, or that the disk is not read-only")
	}
	os.Remove(probe)
	if _, err := os.Stat(filepath.Join(c.Dir, "log")); err != nil {
		return d.fail("room/log/ is missing, so nothing is being shared from this machine.", "do not delete room/log/. Restart room to make it again: "+roomCmd()+" run")
	}
	d.ok("shared folder is there and writable")
	if !hasBrief(c) {
		d.note("the room instructions for AI tools are not in AGENTS.md or CLAUDE.md beside room/. To put them back: %s join <team code> --as %q", roomCmd(), c.Display)
	}

	// Git history is never shared: a dot name is not synced, so a .git inside
	// room/ stays on this machine while the working tree converges. Not a
	// failure — room works — but it is the git failure that looks like a room
	// bug, so say it in one sentence.
	if gits := peer.GitDirs(c.Dir); len(gits) > 0 {
		d.note("%s is a git repository, and git history is never shared: room/ carries files, so a clone in here keeps its commits on this machine only. Put a clone beside room/, not inside it, and hand branches over as a bundle.", gits[0])
	}

	// room/ inside somebody's repository: a commit would take in teammates'
	// files. A repository made since join is handled here.
	for _, n := range keepOutOfGit(c, false) {
		d.note("%s", n)
	}

	for _, dir := range []string{c.Dir, home()} {
		if free, err := freeBytes(dir); err == nil {
			if free < 200<<20 {
				return d.fail(fmt.Sprintf("only %d MB free on the disk holding %s.", free>>20, dir), "free some space; incoming files need room to land")
			}
		}
	}
	d.ok("disk space")

	if _, err := ensureRunning(); err != nil {
		return d.fail("room is not running in the background: "+err.Error(), "send "+filepath.Join(home(), "run.out")+" and "+roomCmd()+" doctor --report to whoever is helping")
	}
	d.ok("running in the background (process %d)", runningPID())

	// The network path, one layer at a time.
	u, err := url.Parse(c.Relay)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Hostname() == "" {
		return d.fail("the saved relay address "+c.Relay+" is not a ws:// or wss:// address.", "run join again; ROOM_RELAY sets a different relay")
	}
	host := u.Hostname()
	if net.ParseIP(host) == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := net.DefaultResolver.LookupHost(ctx, host)
		cancel()
		if err != nil {
			return d.fail("cannot look up the relay's name, "+host+".", "check this machine is on the internet (open any web page). On a guest network, accept its sign-in page first")
		}
		d.ok("relay name %s resolves", host)
	}

	web := *u
	web.Scheme = map[string]string{"ws": "http", "wss": "https"}[u.Scheme]
	web.Path = strings.TrimRight(web.Path, "/") + "/healthz"
	client := &http.Client{Timeout: 10 * time.Second}
	t0 := time.Now()
	resp, err := client.Get(web.String())
	if err != nil {
		var tlsHint string
		if strings.Contains(err.Error(), "certificate") || strings.Contains(err.Error(), "tls") {
			tlsHint = " The secure connection failed, which on a guest or work network usually means a sign-in page or a filter is in the way."
		}
		return d.fail("cannot reach the relay at "+web.Host+"."+tlsHint, "check the network; if the relay itself is down, the team can carry on and sync when it is back")
	}
	resp.Body.Close()
	rtt := time.Since(t0)
	if resp.StatusCode != 200 {
		return d.fail(fmt.Sprintf("the relay answered %s.", resp.Status), "the relay may be down or the address wrong; tell whoever runs it")
	}
	d.ok("relay reachable, %d ms", rtt.Milliseconds())
	if date, err := http.ParseTime(resp.Header.Get("Date")); err == nil {
		skew := time.Since(date)
		if skew < 0 {
			skew = -skew
		}
		if skew > 2*time.Minute {
			d.note("this machine's clock is %s off. Sync still works, but times in the log will look wrong; set the clock to automatic.", skew.Round(time.Second))
		} else {
			d.ok("clock")
		}
	}

	room, _ := keys.DeriveRoom(c.Code)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	ws, wresp, err := websocket.Dial(ctx, strings.TrimRight(c.Relay, "/")+"/v1/"+room.ID, nil)
	cancel()
	if err != nil {
		if wresp != nil && wresp.StatusCode == http.StatusGone {
			return d.fail("the relay says this room is closed.", "nothing to fix: your files are in "+c.Dir)
		}
		if wresp != nil && wresp.StatusCode == http.StatusForbidden {
			return d.fail("the relay does not know this team code.", "check the code, word for word, and run join again with it")
		}
		return d.fail("the relay is reachable but the live connection fails ("+err.Error()+"). Some networks block it.", "try another network, such as a phone hotspot")
	}
	ws.Close(websocket.StatusNormalClosure, "doctor")
	d.ok("relay accepts this team's room")

	// What the background process itself says. The relay answers from here, so
	// if the process is not connected (it was started where the network is
	// blocked, or is waiting between attempts), start it again from here.
	if l, ok := readLive(); !ok || !l.Connected {
		if l = waitLive(3*time.Second, func(l peer.Live) bool { return l.Connected }); !l.Connected {
			if err := stopRunning(); err == nil {
				ensureRunning()
				d.note("restarted room")
			}
		}
	}
	var l, ok = readLive()
	for deadline := time.Now().Add(10 * time.Second); (!ok || !l.Connected) && time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
		l, ok = readLive()
	}
	if !ok || !l.Connected {
		why := ""
		if l.LastError != "" {
			why = " The last attempt said: " + l.LastError
		}
		return d.fail("room is running but has not connected to the relay."+why, "run this from your own terminal, not through an AI tool: "+roomCmd()+" doctor --report, and send the file to whoever is helping")
	}
	d.ok("connected")
	// room/log/ is there (checked above), so a running room picks the folder
	// up again on its next scan: give it a few.
	for deadline := time.Now().Add(8 * time.Second); l.FileError == peer.LogMissing && time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		l, _ = readLive()
	}
	if l.FileError == peer.LogMissing {
		return d.fail("not sharing files: room/log/ is back but room has not picked it up.", "restart room: "+roomCmd()+" run")
	}
	if l.FileError != "" {
		return d.fail("not sharing files: "+l.FileError, "fix what it says; room retries on its own")
	}
	// Teammates are heard every few seconds; a fresh start has not heard one yet.
	for deadline := time.Now().Add(12 * time.Second); l.Online == 0 && time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		l, _ = readLive()
	}
	if l.Online == 0 {
		d.note("no teammate computers online right now. Their changes arrive when one is.")
	} else {
		d.ok("%d teammate computer(s) online", l.Online)
	}
	if l.Waiting > 0 {
		d.note("%d file(s) still arriving", l.Waiting)
	}
	for _, s := range l.NotShared {
		d.note("not shared: %s", s)
	}
	for _, s := range peer.VersionNotes(c.Dir, l, roomCmd()) {
		d.note("%s", s)
	}
	fmt.Fprintln(d.out, "All checks passed.")
	d.lines = append(d.lines, "All checks passed.")
	return nil
}

// writeReport puts the checks, the live report and the end of room.log in one
// file to hand over. room.log never holds the team code, keys or contents.
func writeReport(lines []string) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "room doctor report, %s\n\n", time.Now().Format(time.RFC3339))
	fmt.Fprint(&b, `What this file is for: handing to someone who is helping, without handing them the team.
It holds: the checks below, your name, the shared folder's path, the relay address,
this machine's live.json, the end of run.out, and the last 200 lines of room.log
(which name files inside room/, and teammates when a change collides or is refused).
It never holds: the team code, this machine's keys, or the contents of any file in room/.
Delete the "folder" line below before sharing if that path is not yours to share.
`+"\n")
	for _, l := range lines {
		b.WriteString(l + "\n")
	}
	if c, err := loadConfig(); err == nil {
		fmt.Fprintf(&b, "\nname %s\nfolder %s\nrelay %s\n", c.Display, c.Dir, c.Relay)
	}
	if lb, err := os.ReadFile(filepath.Join(home(), "live.json")); err == nil {
		b.WriteString("\nlive.json\n" + string(lb) + "\n")
	}
	if ob, err := os.ReadFile(filepath.Join(home(), "run.out")); err == nil && len(ob) > 0 {
		b.WriteString("\nrun.out\n" + lastN(string(ob), 50) + "\n")
	}
	if f, err := os.Open(filepath.Join(home(), "room.log")); err == nil {
		var all []string
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			all = append(all, sc.Text())
			if len(all) > 400 {
				all = all[200:]
			}
		}
		f.Close()
		if len(all) > 200 {
			all = all[len(all)-200:]
		}
		b.WriteString("\nroom.log, last lines\n" + strings.Join(all, "\n") + "\n")
	}
	path := filepath.Join(home(), "doctor-report.txt")
	return path, os.WriteFile(path, []byte(b.String()), 0o600)
}

func lastN(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
