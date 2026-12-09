package peer

// When a room is over, the program must not go on for ever on a laptop whose
// owner has forgotten it. Two ways it learns that:
//
//   - The operator closes the room: the relay ends a live connection with
//     close status wire.CloseRoomClosed, and answers new ones with 410 Gone.
//     Any web server can send the 410, so a relay that has gone still can.
//   - Nothing answers: the room has not been reached for RetireAfter, and
//     has failed for a while now, in this run, too.
//
// Anything else (refused, unreachable, a sign-in page, a full room, a restart,
// any other close) is waited out. The caller decides what retiring means:
// cmd/room stops, removes its instructions, and keeps the git exclude line.

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrClosed: the relay says this room is closed for good.
	ErrClosed = errors.New("this room has been closed")
	// ErrStale: the room has not been reached for a long time.
	ErrStale = errors.New("this room has not been reached for a long time")
)

const (
	// DefaultRetireAfter is how long a room may go unreached before room stops.
	DefaultRetireAfter = 7 * 24 * time.Hour
	retireTrying       = 5 * time.Minute // and this long of failing in this run
	retireTries        = 20              // over at least this many attempts
)

// SeenFile holds when this machine last reached its room.
func SeenFile(home string) string { return filepath.Join(home, "last-connected") }

// MarkSeen records that the room was reached (or joined) at t.
func MarkSeen(home string, t time.Time) {
	os.WriteFile(SeenFile(home), []byte(strconv.FormatInt(t.Unix(), 10)+"\n"), 0o600)
}

func lastSeen(home string) (time.Time, bool) {
	b, err := os.ReadFile(SeenFile(home))
	if err != nil {
		return time.Time{}, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(n, 0), true
}

// failure tracks one unbroken run of failed connections.
type failure struct {
	since time.Time // wall clock: it must count time asleep as a gap, not as trying
	began time.Time // the same moment on the steady clock, which setting the clock does not move
	tries int
}

func (f *failure) add(now time.Time) {
	if f.tries == 0 {
		f.since, f.began = now, time.Now()
	}
	f.tries++
}

// ceiling is the longest pause before the next attempt: short at first, so a
// dropped wifi or a restarted relay is over in seconds, then longer, so a
// relay that has gone costs nearly nothing.
func (f *failure) ceiling(now time.Time) time.Duration {
	switch d := now.Sub(f.since); {
	case d < 10*time.Minute:
		return maxBackoff
	case d < 12*time.Hour:
		return 30 * time.Second
	}
	return 5 * time.Minute
}

func (p *Peer) stale(f failure, now time.Time) bool {
	seen, ok := lastSeen(p.cfg.Home)
	return ok && now.Sub(seen) > p.cfg.RetireAfter &&
		f.tries >= p.cfg.RetireTries && now.Sub(f.since) >= p.cfg.RetireTrying &&
		time.Since(f.began) >= p.cfg.RetireTrying
}
