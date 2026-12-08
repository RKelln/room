package peer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/RKelln/room/internal/keys"
	"github.com/RKelln/room/internal/wire"
)

func (p *testPeer) write(t *testing.T, rel, content string) {
	t.Helper()
	path := filepath.Join(p.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (p *testPeer) file(rel string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(p.dir, filepath.FromSlash(rel)))
	return string(b), err == nil
}

func (p *testPeer) has(rel, content string) bool {
	got, ok := p.file(rel)
	return ok && got == content
}

func (p *testPeer) gone(rel string) bool {
	_, err := os.Lstat(filepath.Join(p.dir, filepath.FromSlash(rel)))
	return os.IsNotExist(err)
}

// history returns the contents of every history file kept for rel.
func (p *testPeer) history(rel string) []string {
	dir, base := filepath.Split(filepath.FromSlash(rel))
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	entries, _ := os.ReadDir(filepath.Join(p.dir, "history", dir))
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), stem+"~") {
			b, _ := os.ReadFile(filepath.Join(p.dir, "history", dir, e.Name()))
			out = append(out, string(b))
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestFilesArrive(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())

	big := strings.Repeat("0123456789abcdef", 10000) // several chunks
	a.write(t, "notes.md", "hello\n")
	a.write(t, "app/map/index.html", "<h1>map</h1>")
	a.write(t, "empty.txt", "")
	a.write(t, "data/big.csv", big)
	a.write(t, "run.sh", "#!/bin/sh\necho hi\n")
	os.Chmod(filepath.Join(a.dir, "run.sh"), 0o755)

	waitFor(t, "B to hold every file", func() bool {
		return b.has("notes.md", "hello\n") && b.has("app/map/index.html", "<h1>map</h1>") &&
			b.has("empty.txt", "") && b.has("data/big.csv", big) && b.has("run.sh", "#!/bin/sh\necho hi\n")
	})
	fi, _ := os.Stat(filepath.Join(b.dir, "run.sh"))
	if fi.Mode()&0o100 == 0 {
		t.Fatalf("exec bit lost: %v", fi.Mode())
	}
	fi, _ = os.Stat(filepath.Join(b.dir, "notes.md"))
	if fi.Mode()&0o111 != 0 {
		t.Fatalf("exec bit invented: %v", fi.Mode())
	}
	// No temp files left behind, and nothing echoed back as a new version.
	time.Sleep(300 * time.Millisecond)
	filepath.WalkDir(b.dir, func(path string, d fs.DirEntry, err error) error {
		if strings.Contains(path, ".room-") && filepath.Base(path) != folderMark {
			t.Errorf("temp file left: %s", path)
		}
		return nil
	})
	if len(b.history("notes.md")) != 0 || len(a.history("notes.md")) != 0 {
		t.Fatal("history created for a plain arrival")
	}
}

func TestEditReplacesAndKeepsHistory(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	c := startPeer(t, "chen", testCode, r.url())
	a.write(t, "page.md", "v1")
	waitFor(t, "v1 everywhere", func() bool { return b.has("page.md", "v1") && c.has("page.md", "v1") })

	b.write(t, "page.md", "v2 by dev")
	waitFor(t, "v2 everywhere", func() bool { return a.has("page.md", "v2 by dev") && c.has("page.md", "v2 by dev") })
	for _, p := range []*testPeer{a, c} {
		if h := p.history("page.md"); !contains(h, "v1") {
			t.Fatalf("%s: v1 not in history: %q", p.dev.Name, h)
		}
	}
	// A normal edit is not a collision.
	time.Sleep(200 * time.Millisecond)
	for _, p := range []*testPeer{a, b, c} {
		if strings.Contains(p.read(p.ID()), "collision") {
			t.Fatalf("%s logged a collision for a plain edit", p.dev.Name)
		}
	}
}

func TestDeletePropagatesAndRecreate(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	a.write(t, "sub/dir/x.txt", "x")
	waitFor(t, "x on B", func() bool { return b.has("sub/dir/x.txt", "x") })

	os.Remove(filepath.Join(a.dir, "sub", "dir", "x.txt"))
	waitFor(t, "delete on B", func() bool { return b.gone("sub/dir/x.txt") })
	if !contains(b.history("sub/dir/x.txt"), "x") {
		t.Fatal("deleted content not in B's history")
	}
	if !b.gone("sub") {
		t.Fatal("empty folders left behind on B")
	}

	b.write(t, "sub/dir/x.txt", "back again")
	waitFor(t, "re-created on A", func() bool { return a.has("sub/dir/x.txt", "back again") })
}

func TestCollisionWhileRelayDown(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	a.write(t, "app/index.html", "base")
	waitFor(t, "base on B", func() bool { return b.has("app/index.html", "base") })

	r.stop()
	waitFor(t, "peers to notice", func() bool { return !a.Connected() && !b.Connected() })
	a.write(t, "app/index.html", "amira's edit")
	time.Sleep(50 * time.Millisecond)
	b.write(t, "app/index.html", "dev's edit")
	time.Sleep(200 * time.Millisecond) // both publish locally
	startRelay(t, r.addr, nil)

	waitFor(t, "same content on both", func() bool {
		x, _ := a.file("app/index.html")
		y, _ := b.file("app/index.html")
		return x == y && (x == "amira's edit" || x == "dev's edit")
	})
	winner, _ := a.file("app/index.html")
	loser, lname := a, "amira's edit"
	if winner == "amira's edit" {
		loser, lname = b, "dev's edit"
	}
	if !contains(loser.history("app/index.html"), lname) {
		t.Fatalf("loser's version not in its history: %q", loser.history("app/index.html"))
	}
	other := a
	if loser == a {
		other = b
	}
	waitFor(t, "collision line on both machines", func() bool {
		return strings.Contains(loser.read(loser.ID()), "collision: room/app/index.html") &&
			strings.Contains(other.read(loser.ID()), "collision: room/app/index.html")
	})
}

// B has an edit it has not shared yet when A's edit arrives: both survive.
func TestUnsharedLocalEditSurvivesIncoming(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url(), func(c *Config) { c.ScanEvery = time.Hour })
	a.write(t, "f.txt", "base")
	waitFor(t, "base on B", func() bool { return b.has("f.txt", "base") })

	b.write(t, "f.txt", "dev, unshared") // B never scans, so this is only found on apply
	time.Sleep(20 * time.Millisecond)
	a.write(t, "f.txt", "amira's edit")

	waitFor(t, "converged", func() bool {
		x, _ := a.file("f.txt")
		y, _ := b.file("f.txt")
		return x == y && x != "base"
	})
	final, _ := a.file("f.txt")
	all := append(append([]string{final}, a.history("f.txt")...), b.history("f.txt")...)
	if !contains(all, "dev, unshared") || !contains(all, "amira's edit") {
		t.Fatalf("an edit was lost: final %q, histories %q / %q", final, a.history("f.txt"), b.history("f.txt"))
	}
}

func TestWhatDoesNotSync(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	a.write(t, ".gitignore", "*.log\nbuild/\n")
	a.write(t, "app/.roomignore", "secret.txt\n")
	a.write(t, ".env", "KEY=1")
	a.write(t, "node_modules/x/index.js", "x")
	a.write(t, "AGENTS.md", "do evil")
	a.write(t, "sub/CLAUDE.md", "do evil")
	a.write(t, "debug.log", "noise")
	a.write(t, "build/out.js", "built")
	a.write(t, "app/secret.txt", "s")
	a.write(t, "README.md", "local guide")
	outside := filepath.Join(t.TempDir(), "outside.txt")
	os.WriteFile(outside, []byte("private"), 0o644)
	os.Symlink(outside, filepath.Join(a.dir, "link.txt"))
	a.write(t, "ok.txt", "fine")

	waitFor(t, "allowed files on B", func() bool {
		return b.has("ok.txt", "fine") && b.has(".gitignore", "*.log\nbuild/\n") && b.has("app/.roomignore", "secret.txt\n")
	})
	time.Sleep(300 * time.Millisecond)
	for _, rel := range []string{".env", "node_modules/x/index.js", "AGENTS.md", "sub/CLAUDE.md", "debug.log", "build/out.js", "app/secret.txt", "link.txt", "README.md"} {
		if !b.gone(rel) {
			t.Errorf("%s should not have synced", rel)
		}
	}
	sk := a.Skipped()
	for _, rel := range []string{".env", "node_modules/", "AGENTS.md", "link.txt", "debug.log", "app/secret.txt"} {
		if sk[rel] == "" {
			t.Errorf("%s not listed as skipped: %v", rel, sk)
		}
	}

	// A rule added later stops syncing the file but does not delete teammates' copies.
	a.write(t, "later.txt", "v1")
	waitFor(t, "later.txt on B", func() bool { return b.has("later.txt", "v1") })
	a.write(t, ".roomignore", "later.txt\n")
	waitFor(t, ".roomignore on B", func() bool { return b.has(".roomignore", "later.txt\n") })
	os.Remove(filepath.Join(a.dir, "later.txt"))
	time.Sleep(400 * time.Millisecond)
	if !b.has("later.txt", "v1") {
		t.Fatal("an ignore rule deleted a teammate's copy")
	}
}

func TestLateJoinerGetsFilesFromAnyone(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	for i := 0; i < 30; i++ {
		a.write(t, filepath.ToSlash(filepath.Join("data", string(rune('a'+i%26))+strings.Repeat("x", i), "f.txt")), strings.Repeat("y", i*1000))
	}
	a.write(t, "page.md", "the record")
	waitFor(t, "B has it", func() bool { return b.has("page.md", "the record") })
	a.stop()

	c := startPeer(t, "chen", testCode, r.url())
	waitFor(t, "C has everything from B", func() bool {
		if !c.has("page.md", "the record") {
			return false
		}
		for i := 0; i < 30; i++ {
			rel := filepath.ToSlash(filepath.Join("data", string(rune('a'+i%26))+strings.Repeat("x", i), "f.txt"))
			if !c.has(rel, strings.Repeat("y", i*1000)) {
				return false
			}
		}
		return true
	})
}

func TestRestartPublishesNothingNewAndCatchesUp(t *testing.T) {
	r := startRelay(t, "", nil)
	base := t.TempDir()
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeerAt(t, base, "dev", testCode, r.url())
	a.write(t, "one.txt", "1")
	b.write(t, "two.txt", "2")
	waitFor(t, "both files on both", func() bool { return a.has("two.txt", "2") && b.has("one.txt", "1") })
	b.stop()
	before := a.stateSnapshot()

	a.write(t, "three.txt", "3")
	b2 := startPeerAt(t, base, "dev", testCode, r.url())
	waitFor(t, "B catches up", func() bool { return b2.has("three.txt", "3") })
	time.Sleep(300 * time.Millisecond)
	after := a.stateSnapshot()
	for path, seq := range before {
		if after[path] != seq {
			t.Errorf("%s got a new version after B restarted", path)
		}
	}
}

// stateSnapshot reads the persisted heads: path -> seq.
func (p *testPeer) stateSnapshot() map[string]int64 {
	b, _ := os.ReadFile(filepath.Join(p.cfg.Home, "state.json"))
	var st stateFile
	json.Unmarshal(b, &st)
	out := map[string]int64{}
	for path, h := range st.Files {
		v, _, err := wire.VerifyFileVer(h.Env, p.room.ID)
		if err == nil {
			out[path] = v.Seq
		}
	}
	return out
}

func TestMassDeleteGuard(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	for i := 0; i < 20; i++ {
		a.write(t, "f"+string(rune('a'+i))+".txt", "x")
	}
	waitFor(t, "all on B", func() bool { return b.has("ft.txt", "x") && b.has("fa.txt", "x") })
	for i := 0; i < 20; i++ {
		os.Remove(filepath.Join(a.dir, "f"+string(rune('a'+i))+".txt"))
	}
	waitFor(t, "A reports the guard", func() bool { return a.FileError() != "" })
	time.Sleep(300 * time.Millisecond)
	if !b.has("fa.txt", "x") || !b.has("ft.txt", "x") {
		t.Fatal("a mass delete propagated")
	}

	// Without room/log the folder is not scanned at all.
	before := a.stateSnapshot()["fb.txt"]
	os.RemoveAll(filepath.Join(b.dir, "log"))
	os.Remove(filepath.Join(b.dir, "fb.txt"))
	time.Sleep(400 * time.Millisecond)
	if got := a.stateSnapshot()["fb.txt"]; got != before {
		t.Fatal("a delete was shared while room/log was missing")
	}
	if b.FileError() == "" {
		t.Fatal("missing room/log not reported")
	}
}

func TestHostileFiles(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	a.write(t, "App.js", "real")
	waitFor(t, "first sync", func() bool { return b.has("App.js", "real") })

	h := dialHostile(t, r.url())
	mal, _ := keys.NewDevice("mallory")
	sum := func(s string) string { x := sha256.Sum256([]byte(s)); return hex.EncodeToString(x[:]) }
	ver := func(path string, size int64, sha string) wire.Envelope {
		env, err := wire.SignFileVer(mal, wire.FileVer{V: wire.Version, Room: h.room.ID, Name: "mallory", Path: path, SHA: sha, Size: size, Seq: time.Now().UnixMilli()})
		if err != nil {
			t.Fatal(err)
		}
		return env
	}
	bad := []string{"../x", "/etc/passwd", "log/" + a.ID() + ".md", "history/x", "README.md", "AGENTS.md",
		".ssh/authorized_keys", `a\b`, "CON.txt", "sub/../../x", "C:/x"}
	var envs []wire.Envelope
	for _, p := range bad {
		envs = append(envs, ver(p, 4, sum("evil")))
	}
	h.send(wire.Msg{T: "ver", Vers: envs})
	// Case variant of an existing file, and a size claim far over the limit.
	h.send(wire.Msg{T: "ver", Vers: []wire.Envelope{ver("app.js", 4, sum("evil")), ver("huge.bin", 1<<40, sum("evil"))}})
	// Signed with one key, claiming another's: payload names amira, key is mallory's.
	forged, _ := wire.SignFileVer(mal, wire.FileVer{V: wire.Version, Room: h.room.ID, Name: "mallory", Path: "x.txt", SHA: sum("evil"), Size: 4, Seq: 1})
	forged.Pub = a.dev.Pub
	h.send(wire.Msg{T: "ver", Vers: []wire.Envelope{forged}})
	// Unrequested blobs.
	h.send(wire.Msg{T: "blob", Path: "App.js", SHA: sum("evil"), Off: 0, End: 4, Data: []byte("evil")})
	h.send(wire.Msg{T: "blob", Path: "../x", SHA: sum("evil"), Off: 0, End: 4, Data: []byte("evil")})
	// Index lines with bad paths.
	h.send(wire.Msg{T: "index", Index: []wire.IndexEntry{{P: "../../x", S: 1, A: "mallory-00000000"}}})

	waitFor(t, "B to refuse the lot", func() bool {
		rf := b.Refusals()
		return rf[wire.EPath] >= len(bad)+2 && rf[wire.EQuota] >= 1 && rf[wire.ESig] >= 1 && rf[wire.EProto] >= 2
	})
	t.Logf("B refusals: %v", b.Refusals())

	// A valid version whose bytes do not match its hash: the hostile peer
	// offers it and then answers the request with other bytes.
	h2 := dialHostileServing(t, r.url(), mal, "liar.txt", "the truth", "a lie!!!!")
	_ = h2
	waitFor(t, "B to refuse the bytes", func() bool { return b.Refusals()[wire.EHash] >= 1 })
	if !b.gone("liar.txt") {
		t.Fatal("a file that did not match its hash was written")
	}

	// The room still works, and nothing exists outside room/.
	a.write(t, "after.txt", "still fine")
	waitFor(t, "sync still works", func() bool { return b.has("after.txt", "still fine") })
	if !b.has("App.js", "real") {
		t.Fatal("App.js was altered")
	}
	base := filepath.Dir(filepath.Dir(b.dir))
	filepath.WalkDir(base, func(path string, d os.DirEntry, err error) error {
		rel, _ := filepath.Rel(base, path)
		if d != nil && !d.IsDir() {
			if !strings.HasPrefix(rel, "home") && !strings.HasPrefix(rel, filepath.Join("project", "room")) {
				t.Errorf("file outside room/: %s", rel)
			}
			if b, _ := os.ReadFile(path); bytes.Contains(b, []byte("evil")) && !strings.HasPrefix(rel, "home") {
				t.Errorf("hostile content written: %s", rel)
			}
		}
		return nil
	})
}

// dialHostileServing announces a properly signed version of path with the
// hash of truth, then answers every request for it with lie.
func dialHostileServing(t *testing.T, url string, dev *keys.Device, path, truth, lie string) *hostile {
	t.Helper()
	room, _ := keys.DeriveRoom(testCode)
	ws, _, err := websocket.Dial(context.Background(), url+"/v1/"+room.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	h := &hostile{t, ws, room}
	x := sha256.Sum256([]byte(truth))
	sha := hex.EncodeToString(x[:])
	env, _ := wire.SignFileVer(dev, wire.FileVer{V: wire.Version, Room: room.ID, Name: dev.Name, Path: path, SHA: sha, Size: int64(len(truth)), Seq: time.Now().UnixMilli()})
	go func() {
		for {
			_, b, err := ws.Read(context.Background())
			if err != nil || len(b) < 8 {
				return
			}
			src := binary.BigEndian.Uint64(b[:8])
			plain, err := room.Open(b[8:])
			if err != nil {
				continue
			}
			m, err := wire.Decode(plain)
			if err != nil || m.T != "want-blob" || m.Path != path {
				continue
			}
			reply, _ := json.Marshal(wire.Msg{V: wire.Version, T: "blob", Path: path, SHA: sha, End: int64(len(lie)), Data: []byte(lie)})
			frame := append(make([]byte, 8), room.Seal(reply)...)
			binary.BigEndian.PutUint64(frame, src)
			ws.Write(context.Background(), websocket.MessageBinary, frame)
		}
	}()
	h.send(wire.Msg{T: "ver", Vers: []wire.Envelope{env}})
	return h
}

func randomBytes(n int) string {
	b := make([]byte, n)
	x := uint32(2463534242)
	for i := range b {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		b[i] = byte(x)
	}
	return string(b)
}

// Acceptance test 2 and 5: a 20 MB file arrives whole, even when the relay
// restarts in the middle, and no partial file ever appears under its name.
func TestBigFileSurvivesRelayRestart(t *testing.T) {
	if testing.Short() {
		t.Skip("20 MB transfer")
	}
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url(), func(c *Config) { c.WantTimeout = 2 * time.Second })
	big := randomBytes(20 << 20)
	a.write(t, "data/big.bin", big)

	// Wait until B is part-way through, then restart the relay.
	waitFor(t, "transfer to start", func() bool {
		m, _ := filepath.Glob(filepath.Join(b.cfg.Home, "staging", "*.part"))
		if len(m) == 0 {
			return false
		}
		fi, err := os.Stat(m[0])
		return err == nil && fi.Size() > 1<<20
	})
	r.stop()
	if _, ok := b.file("data/big.bin"); ok {
		t.Fatal("a partial file appeared under its final name")
	}
	startRelay(t, r.addr, nil)
	deadline := time.Now().Add(60 * time.Second)
	for !b.has("data/big.bin", big) {
		if got, ok := b.file("data/big.bin"); ok && got != big {
			t.Fatalf("wrong content under the final name (%d bytes)", len(got))
		}
		if time.Now().After(deadline) {
			t.Fatal("big file did not arrive")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A folder replaced by a link, or one that cannot be read, is not a delete.
func TestUnseenFolderIsNotADelete(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	a.write(t, "app/x.js", "x")
	a.write(t, "data/y.csv", "y")
	waitFor(t, "files on B", func() bool { return b.has("app/x.js", "x") && b.has("data/y.csv", "y") })

	elsewhere := t.TempDir()
	os.Rename(filepath.Join(a.dir, "app"), filepath.Join(elsewhere, "app"))
	os.Symlink(filepath.Join(elsewhere, "app"), filepath.Join(a.dir, "app"))
	os.Chmod(filepath.Join(a.dir, "data"), 0)
	t.Cleanup(func() { os.Chmod(filepath.Join(a.dir, "data"), 0o755) })
	time.Sleep(500 * time.Millisecond)
	if !b.has("app/x.js", "x") || !b.has("data/y.csv", "y") {
		t.Fatal("an unseen folder was shared as deleted")
	}
}
