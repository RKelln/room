package peer

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/RKelln/room/internal/wire"
)

// runPeer runs a peer that is expected to stop by itself, or not.
func runPeer(t *testing.T, url string, tweak func(*Config)) (<-chan error, *Peer) {
	t.Helper()
	base := t.TempDir()
	cfg := Config{
		Home: filepath.Join(base, "home"), RoomDir: filepath.Join(base, "room"), Code: testCode, Name: "amira",
		RelayURL: url, ScanEvery: 20 * time.Millisecond, AnnounceEvery: 50 * time.Millisecond,
		RetireTrying: time.Millisecond, RetireTries: 1,
	}
	os.MkdirAll(cfg.Home, 0o700)
	if tweak != nil {
		tweak(&cfg)
	}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() { done <- p.Run(ctx); close(finished) }()
	t.Cleanup(func() { cancel(); <-finished })
	return done, p
}

// answering is a web server that answers everything with one status.
func answering(t *testing.T, status int) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return "ws://" + ln.Addr().String()
}

func stops(t *testing.T, done <-chan error, want error) {
	t.Helper()
	select {
	case err := <-done:
		if !errors.Is(err, want) {
			t.Fatalf("stopped with %v, want %v", err, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("did not stop; want %v", want)
	}
}

func keepsGoing(t *testing.T, done <-chan error, d time.Duration) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("stopped: %v", err)
	case <-time.After(d):
	}
}

func TestGoneClosesTheRoom(t *testing.T) {
	done, _ := runPeer(t, answering(t, http.StatusGone), nil)
	stops(t, done, ErrClosed)
}

// A refused code, a server error and a sign-in page are waited out.
func TestOtherAnswersDoNotRetire(t *testing.T) {
	for _, status := range []int{200, 403, 404, 502, 511} {
		done, _ := runPeer(t, answering(t, status), nil)
		keepsGoing(t, done, 1500*time.Millisecond)
	}
}

// A sign-in page that redirects somewhere answering 410 is not the operator.
func TestGoneFromAnotherHostIsIgnored(t *testing.T) {
	other := "http" + answering(t, http.StatusGone)[2:]
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.RedirectHandler(other+"/signin", http.StatusFound)}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	done, p := runPeer(t, "ws://"+ln.Addr().String(), nil)
	keepsGoing(t, done, 1500*time.Millisecond)
	// The redirect was followed to the 410, so it is the host check that held.
	waitFor(t, "the 410 seen", func() bool {
		b, _ := os.ReadFile(filepath.Join(p.cfg.Home, "live.json"))
		return strings.Contains(string(b), "410")
	})
}

func TestUnreachedForDaysRetires(t *testing.T) {
	done, _ := runPeer(t, "ws://127.0.0.1:1", func(c *Config) {
		MarkSeen(c.Home, time.Now().Add(-8*24*time.Hour))
	})
	stops(t, done, ErrStale)
}

func TestRecentRoomIsNotRetiredByAnOutage(t *testing.T) {
	r := startRelay(t, "", nil)
	done, p := runPeer(t, r.url(), nil)
	waitFor(t, "connected", p.Connected)
	r.stop()
	keepsGoing(t, done, 2*time.Second)
	startRelay(t, r.addr, nil)
	waitFor(t, "back", p.Connected)
}

// Old but reachable: connecting wins over retiring, as when a laptop is opened
// again after a week and the relay is still there.
func TestOldButReachableStays(t *testing.T) {
	r := startRelay(t, "", nil)
	done, p := runPeer(t, r.url(), func(c *Config) { MarkSeen(c.Home, time.Now().Add(-30*24*time.Hour)) })
	waitFor(t, "connected", p.Connected)
	r.stop()
	keepsGoing(t, done, 1500*time.Millisecond)
}

// A clock set forward during a short outage makes every wall time look old.
// The steady clock says room has not been trying for long.
func TestClockJumpDoesNotRetire(t *testing.T) {
	p := &Peer{cfg: Config{Home: t.TempDir()}}
	p.cfg.defaults()
	now := time.Now()
	MarkSeen(p.cfg.Home, now.Add(-8*24*time.Hour))
	f := failure{since: now.Add(-8 * 24 * time.Hour), began: now, tries: 100}
	if p.stale(f, now) {
		t.Fatal("retired on a clock jump")
	}
	f.began = now.Add(-time.Hour)
	if !p.stale(f, now) {
		t.Fatal("did not retire after trying for real")
	}
}

func TestRetryPauseGrows(t *testing.T) {
	now := time.Now()
	for since, want := range map[time.Duration]time.Duration{
		time.Minute: maxBackoff, 3 * time.Hour: 30 * time.Second, 48 * time.Hour: 5 * time.Minute,
	} {
		f := failure{since: now.Add(-since), tries: 9}
		if got := f.ceiling(now); got != want {
			t.Errorf("failing for %v: pause up to %v, want %v", since, got, want)
		}
	}
}

// The operator closes the room while the laptop is connected: it retires at
// once, without waiting to reconnect.
func TestLiveCloseRetires(t *testing.T) {
	r := startRelay(t, "", nil)
	file := filepath.Join(t.TempDir(), "closed.txt")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := r.rel.WatchClosed(ctx, file, 20*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	done, p := runPeer(t, r.url(), nil)
	waitFor(t, "connected", p.Connected)
	os.WriteFile(file, []byte(p.room.ID+"\n"), 0o600)
	stops(t, done, ErrClosed)
}

// closingWith is a WebSocket server that accepts and then closes with status.
func closingWith(t *testing.T, status websocket.StatusCode) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ws, err := websocket.Accept(w, req, nil)
		if err != nil {
			return
		}
		ws.Close(status, "bye")
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return "ws://" + ln.Addr().String()
}

// Only the relay's own "room closed" status retires: a full room, a restart,
// a policy close or a neighbouring private code is waited out.
func TestOtherClosesDoNotRetire(t *testing.T) {
	for _, status := range []websocket.StatusCode{
		websocket.StatusTryAgainLater, websocket.StatusGoingAway, websocket.StatusNormalClosure,
		websocket.StatusPolicyViolation, websocket.StatusInternalError, 4000, wire.CloseRoomClosed + 1,
	} {
		done, _ := runPeer(t, closingWith(t, status), nil)
		keepsGoing(t, done, 1500*time.Millisecond)
	}
	done, _ := runPeer(t, closingWith(t, wire.CloseRoomClosed), nil)
	stops(t, done, ErrClosed)
}
