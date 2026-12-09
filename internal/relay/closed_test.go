package relay

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/RKelln/room/internal/wire"
)

func TestParseClosed(t *testing.T) {
	a, b := strings.Repeat("a", 32), strings.Repeat("b", 32)
	ids, all, bad := ParseClosed("# closed after the event\n" + a + "  # closed 17:00\n\n  " + b + "\r\nsix words of a code\n")
	if !ids[a] || !ids[b] || len(ids) != 2 || all || len(bad) != 1 {
		t.Fatalf("ids %v all %v bad %q", ids, all, bad)
	}
	if _, all, _ := ParseClosed(a + "\n*\n"); !all {
		t.Fatal("* not read as all rooms")
	}
}

type closeTest struct {
	t    *testing.T
	r    *Relay
	srv  *httptest.Server
	file string
	ctx  context.Context
}

func newCloseTest(t *testing.T) *closeTest {
	r := New(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	srv := httptest.NewServer(r)
	t.Cleanup(func() { srv.Close(); r.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	c := &closeTest{t: t, r: r, srv: srv, file: filepath.Join(t.TempDir(), "closed.txt"), ctx: ctx}
	if err := r.WatchClosed(ctx, c.file, 20*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	return c
}

func (c *closeTest) dial(room string) (*websocket.Conn, *http.Response, error) {
	ws, resp, err := websocket.Dial(c.ctx, "ws"+strings.TrimPrefix(c.srv.URL, "http")+"/v1/"+room, nil)
	if err == nil {
		c.t.Cleanup(func() { ws.CloseNow() })
		for c.r.count(room) == 0 { // ServeHTTP adds it just after the handshake
			time.Sleep(5 * time.Millisecond)
		}
	}
	return ws, resp, err
}

func (c *closeTest) write(text string) {
	os.WriteFile(c.file, []byte(text), 0o600)
}

// ended waits for the relay to close ws, and returns the status.
func ended(t *testing.T, ws *websocket.Conn) websocket.StatusCode {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err := ws.Read(ctx)
	if ctx.Err() != nil {
		t.Fatal("still open")
	}
	return websocket.CloseStatus(err)
}

func stillOpen(t *testing.T, ws *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, _, err := ws.Read(ctx); ctx.Err() == nil {
		t.Fatalf("closed: %v", err)
	}
}

func TestCloseOneRoom(t *testing.T) {
	c := newCloseTest(t)
	a, b := strings.Repeat("a", 32), strings.Repeat("b", 32)
	wa, _, err := c.dial(a)
	if err != nil {
		t.Fatal(err)
	}
	wb, _, err := c.dial(b)
	if err != nil {
		t.Fatal(err)
	}
	c.write(a + "\n")
	if got := ended(t, wa); got != wire.CloseRoomClosed {
		t.Fatalf("closed room ended with %v, want %d", got, wire.CloseRoomClosed)
	}
	_, resp, err := c.dial(a)
	if err == nil || resp == nil || resp.StatusCode != http.StatusGone {
		t.Fatalf("new connection to a closed room: %v %v", resp, err)
	}
	stillOpen(t, wb)
	if _, _, err := c.dial(b); err != nil {
		t.Fatalf("other room refused: %v", err)
	}

	// Deleting the file opens it again.
	os.Remove(c.file)
	deadline := time.Now().Add(5 * time.Second)
	for c.r.isClosed(a) {
		if time.Now().After(deadline) {
			t.Fatal("still closed after the file was deleted")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, _, err := c.dial(a); err != nil {
		t.Fatalf("reopened room refused: %v", err)
	}
}

func TestCloseAllRooms(t *testing.T) {
	c := newCloseTest(t)
	a, b := strings.Repeat("a", 32), strings.Repeat("b", 32)
	wa, _, _ := c.dial(a)
	wb, _, _ := c.dial(b)
	c.write("# the event is over\n*\n")
	for _, ws := range []*websocket.Conn{wa, wb} {
		if got := ended(t, ws); got != wire.CloseRoomClosed {
			t.Fatalf("ended with %v", got)
		}
	}
	if _, resp, _ := c.dial(strings.Repeat("c", 32)); resp == nil || resp.StatusCode != http.StatusGone {
		t.Fatalf("a room never seen: %v", resp)
	}
	if resp, err := http.Get(c.srv.URL + "/healthz"); err != nil || resp.StatusCode != 200 {
		t.Fatalf("healthz: %v %v", resp, err)
	}
}

// A file already there at start closes its rooms from the first connection.
func TestClosedAtStart(t *testing.T) {
	r := New(slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	file := filepath.Join(t.TempDir(), "closed.txt")
	os.WriteFile(file, []byte("*\n"), 0o600)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := r.WatchClosed(ctx, file, time.Hour); err != nil {
		t.Fatal(err)
	}
	if !r.isClosed(strings.Repeat("a", 32)) {
		t.Fatal("not closed at start")
	}
	if err := r.WatchClosed(ctx, t.TempDir(), time.Hour); err == nil {
		t.Fatal("a folder taken as a closed file")
	}
}
