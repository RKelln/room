package peer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (p *testPeer) status(t *testing.T) string {
	t.Helper()
	out, err := Status(p.cfg.Home, p.dir, p.ID(), "", "room", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("status on %s:\n%s", p.dev.Name, out)
	return out
}

// waitStatus polls status until it contains want. Each call moves the
// cursor, so it is only for things that stay listed (asks, owners, header).
func (p *testPeer) waitStatus(t *testing.T, want string) string {
	t.Helper()
	var out string
	waitFor(t, "status to say "+want, func() bool {
		out, _ = Status(p.cfg.Home, p.dir, p.ID(), "", "room", time.Now())
		return strings.Contains(out, want)
	})
	return out
}

func TestStatusAskClaim(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())

	if first := a.status(t); !strings.Contains(first, "first status") {
		t.Fatalf("first run should say so:\n%s", first)
	}
	a.waitStatus(t, "room: connected, 1 teammate")

	tag, err := Ask(b.dir, b.ID(), "dev", "dev/codex", "which map library?", time.Now())
	if err != nil || tag != "#dev-1" {
		t.Fatalf("ask: %q %v", tag, err)
	}
	if tag2, _ := Ask(b.dir, b.ID(), "dev", "dev", "and which colours?", time.Now()); tag2 != "#dev-2" {
		t.Fatalf("second ask got %q", tag2)
	}
	out := a.waitStatus(t, "#dev-1")
	if !strings.Contains(out, "[dev/codex] which map library?") || !strings.Contains(out, "#dev-2") {
		t.Fatalf("asks not listed:\n%s", out)
	}

	// Amira claims app/map, Dev changes a file in it, Amira answers one ask.
	if err := Claim(a.dir, a.ID(), "amira", "amira", "app/map", false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if page, _ := a.file("page.md"); !strings.Contains(page, "## Who owns what\n\n- room/app/map/: amira") {
		t.Fatalf("page.md not updated:\n%s", page)
	}
	waitFor(t, "claim on B", func() bool { return strings.Contains(b.read(a.ID()), "claim room/app/map") })
	b.write(t, "app/map/x.js", "x")
	a.say(t, "re #dev-1: leaflet, from the CDN")
	waitFor(t, "x.js on A", func() bool { return a.has("app/map/x.js", "x") })
	waitFor(t, "A's answer on B", func() bool { return strings.Contains(b.read(a.ID()), "re #dev-1") })
	time.Sleep(100 * time.Millisecond) // let A save state.json

	out = a.status(t)
	for _, want := range []string{
		"room/app/map/x.js  new, by dev",
		"(room/app/map/ is amira's)",
		"owners: room/app/map/ amira",
		"#dev-2",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("A's status lacks %q", want)
		}
	}
	if strings.Contains(out, "#dev-1 ") {
		t.Error("an answered ask is still open")
	}
	if again := a.status(t); !strings.Contains(again, "nothing new since") {
		t.Errorf("second status should be quiet:\n%s", again)
	}
	if bs := b.status(t); !strings.Contains(bs, "re #dev-1: leaflet") {
		t.Errorf("B should see the answer as a new line:\n%s", bs)
	}

	// Release removes the owner line from the page and from status.
	if err := Claim(a.dir, a.ID(), "amira", "amira", "app/map", true, time.Now()); err != nil {
		t.Fatal(err)
	}
	if page, _ := a.file("page.md"); strings.Contains(page, "app/map/: amira") {
		t.Fatalf("release left the page line:\n%s", page)
	}
	if out := a.status(t); strings.Contains(out, "owners:") {
		t.Errorf("released claim still listed:\n%s", out)
	}
}

func TestStatusNamesCollisionOnBothMachines(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	a.write(t, "app/index.html", "base")
	waitFor(t, "base on B", func() bool { return b.has("app/index.html", "base") })
	a.status(t)
	b.status(t)

	r.stop()
	waitFor(t, "peers to notice", func() bool { return !a.Connected() && !b.Connected() })
	a.write(t, "app/index.html", "amira's")
	b.write(t, "app/index.html", "dev's")
	time.Sleep(200 * time.Millisecond)
	if s := a.status(t); !strings.Contains(s, "not connected to the relay") {
		t.Errorf("status should say it is offline:\n%s", s)
	}
	startRelay(t, r.addr, nil)
	waitFor(t, "collision line on both", func() bool {
		return strings.Contains(a.read(a.ID())+a.read(b.ID()), "collision:") &&
			strings.Contains(b.read(a.ID())+b.read(b.ID()), "collision:")
	})
	for _, p := range []*testPeer{a, b} {
		if s := p.status(t); !strings.Contains(s, "collisions (") || !strings.Contains(s, "collision: room/app/index.html") {
			t.Errorf("%s's status does not name the collision:\n%s", p.dev.Name, s)
		}
	}
}

func TestStatusStaysUnderFortyLines(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	a.status(t)
	for i := 0; i < 60; i++ {
		b.say(t, fmt.Sprintf("note %d", i))
		b.write(t, fmt.Sprintf("f/%02d.txt", i), "x")
	}
	for i := 0; i < 15; i++ {
		Ask(b.dir, b.ID(), "dev", "dev", fmt.Sprintf("q %d", i), time.Now())
	}
	waitFor(t, "all on A", func() bool { return a.has("f/59.txt", "x") && strings.Contains(a.read(b.ID()), "q 14") })
	time.Sleep(100 * time.Millisecond)
	out := a.status(t)
	if n := strings.Count(out, "\n"); n > statusMaxLines {
		t.Fatalf("%d lines", n)
	}
	for _, want := range []string{"open asks", "files changed", "new log lines", "note 59", "... and"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q", want)
		}
	}
}

func TestStatusWhenNotRunning(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(dir, "log"), 0o755)
	out, err := Status(home, dir, "amira-00000000", "", "/x/room", time.Now())
	if err != nil || !strings.Contains(out, "not running on this machine") || !strings.Contains(out, "/x/room run") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestStatusSaysWhenARoomLooksOver(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(dir, "log"), 0o755)
	MarkSeen(home, time.Now().Add(-9*24*time.Hour))
	if out, _ := Status(home, dir, "amira-00000000", "", "room", time.Now()); !strings.Contains(out, "If it is over") {
		t.Fatalf("%s", out)
	}
}

func TestCleanFolder(t *testing.T) {
	for in, want := range map[string]string{"app/map": "app/map", "room/app/map/": "app/map", "./data": "data", `app\map`: "app/map"} {
		if got, err := CleanFolder(in); err != nil || got != want {
			t.Errorf("%q -> %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "/", "../x", "log", "history/x"} {
		if _, err := CleanFolder(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestResolveFolder(t *testing.T) {
	room := filepath.FromSlash("/home/a/project/room")
	for _, c := range []struct{ cwd, in, want string }{
		{"/home/a/project", "/home/a/project/room/app/map", "app/map"},
		{"/home/a/project", "room/app/map", "app/map"},
		{"/home/a/project/room/app", "map", "app/map"},
		{"/home/a/project/room/app", "./map/", "app/map"},
		{"/elsewhere", "app/map", "app/map"},
	} {
		got, err := ResolveFolder(room, filepath.FromSlash(c.cwd), filepath.FromSlash(c.in))
		if err != nil || got != c.want {
			t.Errorf("cwd %s, %q -> %q, %v", c.cwd, c.in, got, err)
		}
	}
	for _, bad := range []string{"/home/a/project/other", "/home/a/project/room", "/etc"} {
		if got, err := ResolveFolder(room, "/home/a/project", bad); err == nil {
			t.Errorf("%q accepted as %q", bad, got)
		}
	}
}

func TestOwnersOnExistingPage(t *testing.T) {
	dir := t.TempDir()
	page := "# Team\n\n## Decisions\n\n- use leaflet\n\n## Who owns what\n\n- app/shell/: dev\n\n## Still to do\n\n- tests\n"
	os.WriteFile(filepath.Join(dir, "page.md"), []byte(page), 0o644)
	if err := updateOwnersOnPage(dir, "app/map", "amira", false); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "page.md"))
	want := "## Who owns what\n\n- app/shell/: dev\n- room/app/map/: amira\n\n## Still to do"
	if !strings.Contains(string(b), want) {
		t.Fatalf("got:\n%s", b)
	}
	updateOwnersOnPage(dir, "app/map", "amira", false) // twice: still one line
	b, _ = os.ReadFile(filepath.Join(dir, "page.md"))
	if strings.Count(string(b), "app/map/: amira") != 1 {
		t.Fatalf("duplicated:\n%s", b)
	}
}

// A person reading status must not use up what their agent has yet to see.
func TestStatusCursorPerReader(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(dir, "log"), 0o755)
	now := time.Now()
	for _, r := range []string{"", "claude"} {
		Status(home, dir, "amira-00000000", r, "room", now)
	}
	if err := AppendLog(dir, "dev-11111111", "dev", "api is up", now); err != nil {
		t.Fatal(err)
	}
	if out, _ := Status(home, dir, "amira-00000000", "", "room", now); !strings.Contains(out, "api is up") {
		t.Fatalf("person did not see the line:\n%s", out)
	}
	if out, _ := Status(home, dir, "amira-00000000", "claude", "room", now); !strings.Contains(out, "api is up") {
		t.Fatalf("agent lost the line to the person's read:\n%s", out)
	}
	if out, _ := Status(home, dir, "amira-00000000", "claude", "room", now); !strings.Contains(out, "nothing new") {
		t.Fatalf("agent saw the line twice:\n%s", out)
	}
}
