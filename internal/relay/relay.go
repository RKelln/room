// Package relay forwards encrypted frames between the machines in a room.
// It keeps no frame after forwarding it and cannot read what it carries. The
// only thing it reads and keeps is a bug report a person chose to send, and
// only when the operator turned that on (bugs.go).
//
// Framing, the only part the relay understands:
//
//	client -> relay:  8 bytes destination connection id (0 = everyone else), then payload
//	relay -> client:  8 bytes source connection id, then payload
package relay

import (
	"context"
	"encoding/binary"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/RKelln/room/internal/wire"
)

const (
	defaultPerRoom = 32
	sendQueue      = 64
	deliverTimeout = 10 * time.Second
	maxFramesPerS  = 2000
	pingEvery      = 30 * time.Second
)

var roomIDRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

type conn struct {
	id     uint64
	ws     *websocket.Conn
	send   chan []byte
	done   chan struct{}
	cancel context.CancelFunc

	roomClosed atomic.Bool // ended because the operator closed the room
}

// Relay is an http.Handler.
type Relay struct {
	// MaxPerRoom is how many connections one room may hold. Set it before
	// serving.
	MaxPerRoom int

	log     *slog.Logger
	allowed map[string]bool // nil means any well-formed room id

	mu        sync.Mutex
	rooms     map[string]map[uint64]*conn
	next      atomic.Uint64
	closed    map[string]bool // rooms the operator closed (closed.go)
	closedAll bool

	frames atomic.Uint64
	bytes  atomic.Uint64

	bugMu    sync.Mutex
	bugPath  string // "": reports are refused
	bugTimes map[string][]time.Time
}

// New makes a relay. allowed is the list of room ids minted for the day; nil
// accepts any well-formed id (for tests and the hotspot fallback).
func New(log *slog.Logger, allowed []string) *Relay {
	r := &Relay{MaxPerRoom: defaultPerRoom, log: log, rooms: map[string]map[uint64]*conn{}}
	if allowed != nil {
		r.allowed = map[string]bool{}
		for _, id := range allowed {
			r.allowed[id] = true
		}
	}
	return r
}

func short(roomID string) string { return roomID[:8] }

func (r *Relay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path == "/healthz" {
		w.Write([]byte("ok\n"))
		return
	}
	roomID, ok := strings.CutPrefix(req.URL.Path, "/v1/")
	roomID, bug := strings.CutSuffix(roomID, "/bug")
	if !ok || !roomIDRE.MatchString(roomID) {
		http.NotFound(w, req)
		return
	}
	if !bug && r.isClosed(roomID) {
		r.log.Info("refused", "why", "room closed", "room", short(roomID))
		refuseClosed(w)
		return
	}
	if r.allowed != nil && !r.allowed[roomID] {
		r.log.Warn("refused", "why", "room id not minted", "room", short(roomID), "remote", req.RemoteAddr)
		http.Error(w, "unknown room", http.StatusForbidden)
		return
	}
	if bug {
		r.takeBug(w, req, roomID)
		return
	}
	ws, err := websocket.Accept(w, req, nil)
	if err != nil {
		r.log.Warn("accept failed", "err", err.Error())
		return
	}
	ws.SetReadLimit(wire.MaxFrame)

	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	c := &conn{id: r.next.Add(1), ws: ws, send: make(chan []byte, sendQueue), done: make(chan struct{}), cancel: cancel}
	switch r.add(roomID, c) {
	case addFull:
		r.log.Warn("refused", "why", "room full", "room", short(roomID))
		ws.Close(websocket.StatusTryAgainLater, "room is full")
		return
	case addClosed: // closed between the check above and now
		r.log.Info("refused", "why", "room closed", "room", short(roomID))
		ws.Close(websocket.StatusCode(wire.CloseRoomClosed), "room closed")
		return
	}
	start := time.Now()
	var in, out uint64
	r.log.Info("connect", "room", short(roomID), "conn", c.id, "peers", r.count(roomID))

	reason := "closed"
	defer func() {
		r.remove(roomID, c)
		close(c.done)
		ws.CloseNow()
		r.log.Info("disconnect", "room", short(roomID), "conn", c.id, "reason", reason,
			"secs", int(time.Since(start).Seconds()), "frames_in", in, "bytes_in", out)
	}()

	go func() { // writer
		ping := time.NewTicker(pingEvery)
		defer ping.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case b := <-c.send:
				wctx, wcancel := context.WithTimeout(ctx, deliverTimeout)
				err := ws.Write(wctx, websocket.MessageBinary, b)
				wcancel()
				if err != nil {
					cancel()
					return
				}
			case <-ping.C:
				pctx, pcancel := context.WithTimeout(ctx, deliverTimeout)
				err := ws.Ping(pctx)
				pcancel()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	windowStart, windowN := time.Now(), 0
	for {
		typ, b, err := ws.Read(ctx)
		if err != nil {
			switch {
			case c.roomClosed.Load():
				reason = "room closed"
			case ctx.Err() != nil:
				reason = "dropped"
			default:
				reason = "read: " + err.Error()
			}
			return
		}
		if typ != websocket.MessageBinary || len(b) < 8 {
			reason = "bad frame"
			ws.Close(websocket.StatusPolicyViolation, "bad frame")
			return
		}
		if time.Since(windowStart) > time.Second {
			windowStart, windowN = time.Now(), 0
		}
		if windowN++; windowN > maxFramesPerS {
			reason = "rate limit"
			ws.Close(websocket.StatusPolicyViolation, "too many frames")
			return
		}
		in++
		out += uint64(len(b))
		r.frames.Add(1)
		r.bytes.Add(uint64(len(b)))

		dst := binary.BigEndian.Uint64(b[:8])
		binary.BigEndian.PutUint64(b[:8], c.id) // the receiver sees who sent it
		for _, t := range r.targets(roomID, c.id, dst) {
			select {
			case t.send <- b:
			case <-t.done:
			case <-ctx.Done():
			case <-time.After(deliverTimeout):
				// The receiver is not draining. Drop it; it will reconnect
				// and catch up from the next manifest round.
				r.log.Warn("dropping slow receiver", "room", short(roomID), "conn", t.id)
				t.cancel()
			}
		}
	}
}

const (
	addOK = iota
	addFull
	addClosed
)

func (r *Relay) add(roomID string, c *conn) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.isClosedLocked(roomID) {
		return addClosed
	}
	m := r.rooms[roomID]
	if m == nil {
		m = map[uint64]*conn{}
		r.rooms[roomID] = m
	}
	if len(m) >= r.MaxPerRoom {
		return addFull
	}
	m[c.id] = c
	return addOK
}

func (r *Relay) remove(roomID string, c *conn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.rooms[roomID], c.id)
	if len(r.rooms[roomID]) == 0 {
		delete(r.rooms, roomID)
	}
}

func (r *Relay) count(roomID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.rooms[roomID])
}

func (r *Relay) targets(roomID string, from, dst uint64) []*conn {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.rooms[roomID]
	if dst != 0 {
		if t := m[dst]; t != nil && t.id != from {
			return []*conn{t}
		}
		return nil
	}
	out := make([]*conn, 0, len(m))
	for id, t := range m {
		if id != from {
			out = append(out, t)
		}
	}
	return out
}

// Close drops every connection. http.Server.Close does not, because
// WebSocket connections are hijacked from it.
func (r *Relay) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, m := range r.rooms {
		for _, c := range m {
			c.cancel()
			c.ws.CloseNow()
		}
	}
}

// Stats is what the relay can see: rooms, connections, and how much it carried.
type Stats struct {
	Rooms  map[string]int `json:"rooms"` // shortened room id -> connections
	Frames uint64         `json:"frames"`
	Bytes  uint64         `json:"bytes"`
}

// Stats returns a snapshot.
func (r *Relay) Stats() Stats {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := Stats{Rooms: map[string]int{}, Frames: r.frames.Load(), Bytes: r.bytes.Load()}
	for id, m := range r.rooms {
		s.Rooms[short(id)] = len(m)
	}
	return s
}
