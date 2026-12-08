package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/RKelln/room/internal/peer"
)

// The background process. No system service: join starts it, and every other
// command starts it again if it has died (after a reboot, say). It holds a
// lock on run.lock for as long as it lives, which the system drops for us
// however it ends; run.pid only says which process that is. A pid alone is not
// enough: after a restart some other program may have it.

func pidPath() string  { return filepath.Join(home(), "run.pid") }
func lockPath() string { return filepath.Join(home(), "run.lock") }

// lockHeld reports whether a process holds the run lock.
func lockHeld() bool {
	f, err := os.OpenFile(lockPath(), os.O_RDWR, 0o600)
	if err != nil {
		return false
	}
	defer f.Close() // closing drops a lock taken here
	// A shared lock, so two commands looking at once do not see each other.
	return lockFile(f, false) != nil
}

// statedPID is the process run.pid names, if some such process exists.
func statedPID() int {
	b, err := os.ReadFile(pidPath())
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || !peer.ProcessAlive(pid) || pid == os.Getpid() {
		return 0
	}
	return pid
}

// reportingPID is the stated process if it is writing live.json now: how a
// build that took no lock is recognised.
func reportingPID() int {
	pid := statedPID()
	if l, ok := readLive(); pid != 0 && ok && l.PID == pid && time.Since(l.Time) < 15*time.Second {
		return pid
	}
	return 0
}

// runningPID returns the pid of the live background process, or 0.
func runningPID() int {
	if pid := statedPID(); pid != 0 && lockHeld() {
		return pid
	}
	return reportingPID()
}

// takeLock claims the run lock for this process.
func takeLock() (release func(), err error) {
	f, err := os.OpenFile(lockPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	// Another command may be holding it for an instant, to see if it is held.
	// Windows may also take a moment to free the lock of a process just ended.
	locked := false
	for try := 0; ; try++ {
		locked = locked || lockFile(f, true) == nil
		if locked && reportingPID() == 0 {
			break
		}
		if try == 40 {
			f.Close()
			return nil, errors.New("room is already running on this machine")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := os.WriteFile(pidPath(), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		f.Close()
		return nil, err
	}
	return func() { os.Remove(pidPath()); f.Close() }, nil
}

func readLive() (peer.Live, bool) {
	var l peer.Live
	b, err := os.ReadFile(filepath.Join(home(), "live.json"))
	if err != nil || json.Unmarshal(b, &l) != nil {
		return l, false
	}
	return l, true
}

// ensureRunning starts the background process unless one is already running
// this version, or the room is closed. It returns once the process has said it
// is alive; started is whether this call started it.
func ensureRunning() (started bool, err error) {
	if closedNote() != "" {
		return false, nil
	}
	if pid := runningPID(); pid != 0 {
		l, ok := readLive()
		if !ok || l.PID != pid || l.Version == "" || l.Version == version {
			return false, nil // running (or just starting); leave it alone
		}
		// An older or newer binary is running: this one was just installed.
		if err := stopRunning(); err != nil {
			return false, err
		}
	}
	self, err := os.Executable()
	if err != nil {
		return false, err
	}
	out, err := os.OpenFile(filepath.Join(home(), "run.out"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return false, err
	}
	defer out.Close()
	cmd, err := startDetached(func() *exec.Cmd {
		c := exec.Command(self, "run", "--foreground")
		c.Env = append(os.Environ(), "ROOM_QUIET=1")
		c.Stdout, c.Stderr = out, out // panics land here; everything else goes to room.log
		c.Dir = home()                // not the project folder, so it holds no folder open
		return c
	})
	if err != nil {
		return false, fmt.Errorf("could not start room in the background: %v", err)
	}
	pid := cmd.Process.Pid
	// Collect it if it ends while this command runs: on macOS and Linux an
	// uncollected process still looks alive, and could not be restarted.
	go cmd.Wait()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if l, ok := readLive(); ok && l.PID == pid {
			return true, nil
		}
		if closedNote() != "" {
			return true, nil // it has already learned the room is over
		}
		if !peer.ProcessAlive(pid) && runningPID() == 0 {
			break
		}
	}
	if runningPID() != 0 {
		return true, nil // another command's start won the race
	}
	msg, _ := os.ReadFile(filepath.Join(home(), "run.out"))
	if s := strings.TrimSpace(string(msg)); s != "" {
		return false, fmt.Errorf("room started but stopped again: %s", lastLine(s))
	}
	return false, errors.New("room started but did not report in. Run: " + roomCmd() + " doctor")
}

// stopRunning stops the background process, if there is one, and waits for it.
func stopRunning() error {
	pid := runningPID()
	if pid == 0 {
		return nil
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	if err := terminate(p); err != nil && peer.ProcessAlive(pid) {
		return fmt.Errorf("could not stop room (process %d): %v", pid, err)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if !peer.ProcessAlive(pid) {
			break
		}
	}
	if peer.ProcessAlive(pid) {
		p.Kill()
		time.Sleep(200 * time.Millisecond)
	}
	if !peer.ProcessAlive(pid) {
		os.Remove(pidPath())
		os.Remove(filepath.Join(home(), "live.json"))
		return nil
	}
	return fmt.Errorf("room (process %d) would not stop", pid)
}

func lastLine(s string) string {
	lines := strings.Split(s, "\n")
	l := strings.TrimSpace(lines[len(lines)-1])
	if len(l) > 300 {
		l = l[:300]
	}
	return l
}

// background makes sure room is running for commands other than join and run.
// A failure is reported on stderr but does not stop the command: logging and
// reading status work on the local copy either way.
func background() {
	if os.Getenv("ROOM_NO_AUTOSTART") != "" {
		return
	}
	// run.pid outlives the process only when it was not stopped properly.
	_, statErr := os.Stat(pidPath())
	killed := statErr == nil && runningPID() == 0
	started, err := ensureRunning()
	if started && killed && detectHarness() != "" {
		fmt.Printf("Note: room had been stopped and is running again. If you see this on every command, this tool ends it each time: your person should run %s run once in their own terminal.\n", roomCmd())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "room:", err)
		return
	}
	if started {
		// After a restart, let it connect before status says it has not.
		waitLive(3*time.Second, func(l peer.Live) bool { return l.Connected })
	}
}
