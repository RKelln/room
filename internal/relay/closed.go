package relay

// Closing rooms while the relay runs. The operator lists room ids, or * for
// every room, in a file; the relay reads it again whenever it changes. For a
// closed room it answers new connections with 410 Gone and ends live ones
// with wire.CloseRoomClosed, and the laptops in it retire.
//
// The file is read again every few seconds, not on a signal: appending a
// line is the whole step, it works the same under systemd, in a container
// and on a laptop (Windows has no SIGHUP), and a mistake is undone by
// deleting the line.

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/RKelln/room/internal/wire"
)

// ClosedEvery is how often the closed file is read again.
const ClosedEvery = 2 * time.Second

// ParseClosed reads a closed file: one room id per line, or * for all
// rooms. Blank lines and anything after # are ignored. bad holds lines that
// are neither, so the operator can be told.
func ParseClosed(text string) (ids map[string]bool, all bool, bad []string) {
	ids = map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line, _, _ = strings.Cut(line, "#")
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case line == "*":
			all = true
		case roomIDRE.MatchString(line):
			ids[line] = true
		default:
			bad = append(bad, line)
		}
	}
	return ids, all, bad
}

// WatchClosed reads path now, then again whenever it changes, until ctx
// ends. A missing file closes nothing (and deleting it opens every room
// again). Only a file that exists and cannot be read is an error at start;
// later, a failed read keeps the rooms closed as they were.
func (r *Relay) WatchClosed(ctx context.Context, path string, every time.Duration) error {
	// The file is a few lines, so it is read whole each time and compared:
	// no reliance on modification times, which some file systems keep coarse.
	var last []byte
	seen := false
	check := func() error {
		b, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			if seen {
				r.setClosed(nil, false)
				r.log.Info("closed file gone: no room is closed", "file", path)
			}
			last, seen = nil, false
			return nil
		}
		if err != nil {
			return err
		}
		if seen && bytes.Equal(b, last) {
			return nil
		}
		last, seen = b, true
		ids, all, bad := ParseClosed(string(b))
		for _, l := range bad {
			r.log.Warn("closed file: not a room id or *, ignored", "line", l)
		}
		ended := r.setClosed(ids, all)
		r.log.Info("closed rooms", "file", path, "count", len(ids), "all", all, "connections_ended", ended)
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := check(); err != nil {
					r.log.Warn("cannot read the closed file; rooms stay as they were", "err", err.Error())
				}
			}
		}
	}()
	return nil
}

// setClosed replaces the closed rooms and ends the live connections of
// every room now closed. It returns how many it ended.
func (r *Relay) setClosed(ids map[string]bool, all bool) int {
	r.mu.Lock()
	r.closed, r.closedAll = ids, all
	var end []*conn
	for id, m := range r.rooms {
		if r.isClosedLocked(id) {
			for _, c := range m {
				if !c.roomClosed.Swap(true) {
					end = append(end, c)
				}
			}
		}
	}
	r.mu.Unlock()
	for _, c := range end {
		go func() {
			c.ws.Close(websocket.StatusCode(wire.CloseRoomClosed), "room closed")
			c.cancel()
		}()
	}
	return len(end)
}

func (r *Relay) isClosedLocked(roomID string) bool { return r.closedAll || r.closed[roomID] }

func (r *Relay) isClosed(roomID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.isClosedLocked(roomID)
}

// refuseClosed answers a handshake to a closed room. 410 is what every
// version of room takes as "closed for good".
func refuseClosed(w http.ResponseWriter) {
	http.Error(w, "this room has been closed", http.StatusGone)
}
