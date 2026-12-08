package peer

// The in-process harness: a real relay on a real local port, several peers
// with their own folders, and a hostile client that holds the team code.

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/RKelln/room/internal/keys"
	"github.com/RKelln/room/internal/relay"
	"github.com/RKelln/room/internal/wire"
)

const testCode = "alpha-bravo-charlie-delta-echo-foxtrot"

func testLog(t *testing.T) *slog.Logger {
	return slog.New(slog.NewTextHandler(testWriter{t}, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(b []byte) (int, error) {
	w.t.Log(strings.TrimSpace(string(b)))
	return len(b), nil
}

type testRelay struct {
	t    *testing.T
	addr string
	srv  *http.Server
	rel  *relay.Relay
}

func startRelay(t *testing.T, addr string, allowed []string) *testRelay {
	t.Helper()
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	var ln net.Listener
	var err error
	for i := 0; i < 50; i++ { // a restarted relay may need a moment for its port
		if ln, err = net.Listen("tcp", addr); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	r := &testRelay{t: t, addr: ln.Addr().String()}
	r.rel = relay.New(testLog(t).With("side", "relay"), allowed)
	r.srv = &http.Server{Handler: r.rel}
	go r.srv.Serve(ln)
	t.Cleanup(r.stop)
	return r
}

func (r *testRelay) stop()       { r.srv.Close(); r.rel.Close() }
func (r *testRelay) url() string { return "ws://" + r.addr }

type testPeer struct {
	*Peer
	dir    string
	cancel context.CancelFunc
	done   chan struct{}
}

func startPeer(t *testing.T, name, code, url string, tweak ...func(*Config)) *testPeer {
	t.Helper()
	return startPeerAt(t, t.TempDir(), name, code, url, tweak...)
}

// startPeerAt runs a peer whose state and folder live under base, so a test
// can stop it and start it again on the same machine.
func startPeerAt(t *testing.T, base, name, code, url string, tweak ...func(*Config)) *testPeer {
	t.Helper()
	cfg := Config{
		Home: filepath.Join(base, "home"), RoomDir: filepath.Join(base, "project", "room"),
		Code: code, Name: name, RelayURL: url,
		ScanEvery: 30 * time.Millisecond, AnnounceEvery: 150 * time.Millisecond,
		PingEvery: time.Second, WantTimeout: 500 * time.Millisecond,
		IndexEvery: 100 * time.Millisecond, ApplyWait: time.Second,
		Log: testLog(t).With("peer", name),
	}
	for _, f := range tweak {
		f(&cfg)
	}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	tp := &testPeer{Peer: p, dir: p.cfg.RoomDir, cancel: cancel, done: make(chan struct{})}
	go func() { p.Run(ctx); close(tp.done) }()
	t.Cleanup(tp.stop)
	return tp
}

func (p *testPeer) stop() {
	p.cancel()
	<-p.done
}

func (p *testPeer) say(t *testing.T, text string) {
	t.Helper()
	if err := AppendLog(p.dir, p.ID(), p.dev.Name, text, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func (p *testPeer) read(id string) string {
	b, _ := os.ReadFile(filepath.Join(p.dir, "log", id+".md"))
	return string(b)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func TestLogLineReachesTeammate(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())

	a.say(t, "scraped ward 18")
	waitFor(t, "B to hold A's line", func() bool { return strings.Contains(b.read(a.ID()), "scraped ward 18") })
	b.say(t, "thanks, using it")
	a.say(t, "second line")
	waitFor(t, "both directions", func() bool {
		return strings.Contains(a.read(b.ID()), "thanks, using it") && b.read(a.ID()) == a.read(a.ID())
	})
}

func TestLateJoinerGetsItFromAnyone(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	a.say(t, "written before C existed")
	waitFor(t, "B to hold A's line", func() bool { return strings.Contains(b.read(a.ID()), "before C existed") })
	want := a.read(a.ID())
	a.stop() // the author has gone home

	c := startPeer(t, "chen", testCode, r.url())
	waitFor(t, "C to get A's log from B", func() bool { return c.read(a.ID()) == want })
}

func TestRelayRestartHeals(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	a.say(t, "one")
	waitFor(t, "first sync", func() bool { return strings.Contains(b.read(a.ID()), "one") })

	r.stop()
	waitFor(t, "peers to notice", func() bool { return !a.Connected() && !b.Connected() })
	a.say(t, "written while the relay was down")
	r2 := startRelay(t, r.addr, nil)
	_ = r2
	waitFor(t, "catch-up after restart", func() bool { return b.read(a.ID()) == a.read(a.ID()) })
}

func TestOtherRoomSeesNothing(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	x := startPeer(t, "mallory", "some-other-team-code-entirely-different", r.url())
	a.say(t, "team secret")
	waitFor(t, "B to sync", func() bool { return strings.Contains(b.read(a.ID()), "team secret") })
	time.Sleep(400 * time.Millisecond)
	entries, _ := os.ReadDir(filepath.Join(x.dir, "log"))
	if len(entries) != 0 {
		t.Fatalf("other room received files: %v", entries)
	}
}

func TestRelayRefusesUnmintedRoom(t *testing.T) {
	good, _ := keys.DeriveRoom(testCode)
	r := startRelay(t, "", []string{good.ID})
	a := startPeer(t, "amira", testCode, r.url())
	waitFor(t, "minted room to connect", a.Connected)
	x := startPeer(t, "mallory", "not-a-minted-code-at-all-nope", r.url())
	time.Sleep(300 * time.Millisecond)
	if x.Connected() {
		t.Fatal("relay accepted an unminted room")
	}
}

// hostile is a client that holds the team code (a teammate's machine gone
// bad) and speaks the protocol by hand.
type hostile struct {
	t    *testing.T
	ws   *websocket.Conn
	room *keys.Room
}

func dialHostile(t *testing.T, url string) *hostile {
	t.Helper()
	room, _ := keys.DeriveRoom(testCode)
	ws, _, err := websocket.Dial(context.Background(), url+"/v1/"+room.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	go func() { // drain
		for {
			if _, _, err := ws.Read(context.Background()); err != nil {
				return
			}
		}
	}()
	return &hostile{t, ws, room}
}

func (h *hostile) send(m wire.Msg) {
	m.V = wire.Version
	plain, _ := json.Marshal(m)
	frame := append(make([]byte, 8), h.room.Seal(plain)...)
	binary.BigEndian.PutUint64(frame, 0)
	if err := h.ws.Write(context.Background(), websocket.MessageBinary, frame); err != nil {
		h.t.Fatal(err)
	}
}

func (h *hostile) manifest(dev *keys.Device, m wire.Manifest) wire.Envelope {
	m.V, m.Room = wire.Version, h.room.ID
	env, err := wire.SignManifest(dev, m)
	if err != nil {
		h.t.Fatal(err)
	}
	return env
}

func TestHostileTeammate(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	a.say(t, "line one")
	waitFor(t, "first sync", func() bool { return strings.Contains(b.read(a.ID()), "line one") })
	oldEnv := a.man[a.ID()].env // racy read is fine: A is idle here
	a.say(t, "line two")
	waitFor(t, "second sync", func() bool { return b.read(a.ID()) == a.read(a.ID()) })
	truth := a.read(a.ID())

	h := dialHostile(t, r.url())
	mal, _ := keys.NewDevice("mallory")
	big := strings.Repeat("f", 64)

	// 1. Claim to be Amira: her public key, a longer log, a made-up signature.
	forged := h.manifest(mal, wire.Manifest{Name: "amira", Seq: 1 << 60, LogLen: 9999, LogSHA: big})
	forged.Pub = a.dev.Pub
	h.send(wire.Msg{T: "have", Have: []wire.Envelope{forged}, Held: map[string]int64{a.ID(): 9999}})

	// 2. Replay Amira's own older manifest.
	h.send(wire.Msg{T: "have", Have: []wire.Envelope{oldEnv}, Held: map[string]int64{a.ID(): 1}})

	// 3. Names that try to leave the folder.
	for _, name := range []string{"../../evil", "/etc/passwd", "a/b", "CON", "x\x00y", ""} {
		bad := h.manifest(mal, wire.Manifest{Name: name, Seq: 1, LogLen: 5, LogSHA: big})
		h.send(wire.Msg{T: "have", Have: []wire.Envelope{bad}})
	}

	// 4. A size claim meant to exhaust memory or disk.
	h.send(wire.Msg{T: "have", Have: []wire.Envelope{
		h.manifest(mal, wire.Manifest{Name: "mallory", Seq: 1, LogLen: 1 << 40, LogSHA: big}),
	}})

	// 5. Bytes nobody asked for, aimed at Amira's log, and at a path.
	h.send(wire.Msg{T: "data", Author: a.ID(), Off: int64(len(truth)), End: int64(len(truth)) + 4, Data: []byte("evil")})
	h.send(wire.Msg{T: "data", Author: "../../evil", Off: 0, End: 4, Data: []byte("evil")})

	// 6. Requests for files outside the folder.
	h.send(wire.Msg{T: "want", Author: "../../../etc/passwd", Off: 0, End: 100})

	// 7. A properly signed manifest whose bytes will not match its hash.
	liar := h.manifest(mal, wire.Manifest{Name: "mallory", Seq: 2, LogLen: 4, LogSHA: big})
	h.send(wire.Msg{T: "have", Have: []wire.Envelope{liar}, Held: map[string]int64{keys.ID("mallory", mal.Pub): 4}})

	// 8. Garbage that does not decrypt, and JSON that is not a message.
	junk := append(make([]byte, 8), bytes.Repeat([]byte{7}, 100)...)
	h.ws.Write(context.Background(), websocket.MessageBinary, junk)

	waitFor(t, "B to refuse the lot", func() bool {
		rf := b.Refusals()
		return rf[wire.ESig] >= 1 && rf[wire.EPath] >= 6 && rf[wire.EQuota] >= 1 && rf[wire.EProto] >= 2 && rf[wire.ERoom] >= 1
	})
	t.Logf("B refusals: %v", b.Refusals())

	// The room still works, and nothing changed that should not have.
	a.say(t, "line three, after the attack")
	waitFor(t, "sync still works", func() bool { return b.read(a.ID()) == a.read(a.ID()) })
	if !strings.HasPrefix(b.read(a.ID()), truth) || strings.Contains(b.read(a.ID()), "evil") {
		t.Fatal("Amira's log on B was altered")
	}

	// Nothing exists outside room/: B's temp tree holds only what room made.
	base := filepath.Dir(filepath.Dir(b.dir))
	filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
		rel, _ := filepath.Rel(base, path)
		if d != nil && !d.IsDir() {
			okPrefix := strings.HasPrefix(rel, filepath.Join("home")) || strings.HasPrefix(rel, filepath.Join("project", "room", "log"))
			if rel == filepath.Join("project", "room", folderMark) {
				okPrefix = true
			}
			if !okPrefix || strings.Contains(rel, "evil") {
				t.Errorf("unexpected file: %s", rel)
			}
		}
		return nil
	})
	for _, e := range mustReadDir(t, filepath.Join(b.dir, "log")) {
		if !keys.ValidID(strings.TrimSuffix(e.Name(), ".md")) {
			t.Errorf("unexpected log file name: %q", e.Name())
		}
	}
}

func mustReadDir(t *testing.T, dir string) []os.DirEntry {
	t.Helper()
	e, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestLocalEditOfTeammateLogHeals(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	a.say(t, "original line")
	waitFor(t, "first sync", func() bool { return b.read(a.ID()) == a.read(a.ID()) && a.read(a.ID()) != "" })

	// B's agent rewrites Amira's log on B's machine.
	path := filepath.Join(b.dir, "log", a.ID()+".md")
	if err := os.WriteFile(path, []byte("- 00:00 [amira] I never said this\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.say(t, "next line")
	waitFor(t, "B's copy to be restored", func() bool { return b.read(a.ID()) == a.read(a.ID()) })
	if kept := mustReadDir(t, filepath.Join(b.dir, "history", "log")); len(kept) != 1 {
		t.Fatalf("the edited copy should be kept in history, found %d", len(kept))
	}
}

func TestCleanLine(t *testing.T) {
	got := CleanLine("ok\x1b[31m red\nnext\x00 ‮ end")
	if strings.ContainsAny(got, "\x1b\n\x00‮") {
		t.Fatalf("control characters survived: %q", got)
	}
	if len(CleanLine(strings.Repeat("x", 5000))) != maxLineLen {
		t.Fatal("line not capped")
	}
}
