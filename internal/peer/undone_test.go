package peer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RKelln/room/internal/wire"
)

// A teammate who had my version and then brought back an earlier one (a git
// reset in their room/, say) undid my work without a collision. My status
// says so; a normal edit on top of mine does not.
func TestUndoneByRevertAndDelete(t *testing.T) {
	r := startRelay(t, "", nil)
	ana := startPeer(t, "ana", testCode, r.url())
	ben := startPeer(t, "ben", testCode, r.url())
	ana.write(t, "app/a.txt", "v1")
	waitFor(t, "v1 on ben", func() bool { return ben.has("app/a.txt", "v1") })
	ben.write(t, "app/a.txt", "v2 by ben")
	ben.write(t, "app/c.txt", "ben's new file")
	ben.write(t, "app/m.txt", "ben's file to move")
	waitFor(t, "ben's edits on ana", func() bool {
		return ana.has("app/a.txt", "v2 by ben") && ana.has("app/c.txt", "ben's new file") && ana.has("app/m.txt", "ben's file to move")
	})

	// ana's checkout: a.txt back to v1, c.txt gone; and a move, which is not undoing.
	ana.write(t, "app/a.txt", "v1")
	os.Remove(filepath.Join(ana.dir, "app", "c.txt"))
	os.MkdirAll(filepath.Join(ana.dir, "moved"), 0o755)
	os.Rename(filepath.Join(ana.dir, "app", "m.txt"), filepath.Join(ana.dir, "moved", "m.txt"))
	waitFor(t, "ana's checkout on ben", func() bool {
		return ben.has("app/a.txt", "v1") && ben.gone("app/c.txt") && ben.has("moved/m.txt", "ben's file to move")
	})
	waitFor(t, "undone lines in ben's log", func() bool {
		l := ben.read(ben.ID())
		return strings.Contains(l, "undone: room/app/a.txt: ana put back an earlier version over mine. Mine is kept at room/history/app/a~") &&
			strings.Contains(l, "undone: room/app/c.txt: ana deleted my file. Mine is kept at room/history/app/c~")
	})
	if l := ben.read(ben.ID()); strings.Contains(l, "m.txt") || strings.Contains(l, "collision") {
		t.Fatalf("a move or a collision logged:\n%s", l)
	}
	if !contains(ben.history("app/a.txt"), "v2 by ben") {
		t.Fatal("ben's version not in his history")
	}
	out, _ := Status(ben.cfg.Home, ben.dir, ben.ID(), "", "room", time.Now())
	if !strings.Contains(out, "your work undone by a teammate") || !strings.Contains(out, "undone: room/app/a.txt") {
		t.Fatalf("ben's status:\n%s", out)
	}
	if strings.Contains(ana.read(ana.ID()), "undone") {
		t.Fatal("ana logged an undone line")
	}

	// Ben edits ana's v1 normally: ana's version was replaced, but built on.
	ben.write(t, "app/a.txt", "v3 by ben")
	waitFor(t, "v3 on ana", func() bool { return ana.has("app/a.txt", "v3 by ben") })
	time.Sleep(200 * time.Millisecond)
	if strings.Contains(ana.read(ana.ID()), "undone") {
		t.Fatal("a normal edit logged as undone")
	}
	out, _ = Status(ana.cfg.Home, ana.dir, ana.ID(), "", "room", time.Now())
	if strings.Contains(out, "your work undone") {
		t.Fatalf("ana's status:\n%s", out)
	}
}

func TestUndoesRule(t *testing.T) {
	p := &Peer{files: map[string]*head{}, incoming: map[string]*incoming{}}
	now := time.Now()
	mine := wire.FileVer{Path: "a.txt", SHA: "b2", Anc: []string{"a1"}, Seq: now.Add(-time.Hour).UnixMilli()}
	if !p.undoes(mine, wire.FileVer{Path: "a.txt", SHA: "a1"}, now) {
		t.Error("an earlier version back is undoing")
	}
	if p.undoes(mine, wire.FileVer{Path: "a.txt", SHA: "c3"}, now) {
		t.Error("new content is an edit, not undoing")
	}
	if !p.undoes(mine, wire.FileVer{Path: "a.txt", Deleted: true}, now) {
		t.Error("deleting a recent version is undoing")
	}
	if p.undoes(mine, wire.FileVer{Path: "a.txt", Deleted: true}, now.Add(undoneWindow)) {
		t.Error("deleting an old version is not news")
	}
	p.incoming["b/a.txt"] = &incoming{v: wire.FileVer{Path: "b/a.txt", SHA: "b2"}}
	if p.undoes(mine, wire.FileVer{Path: "a.txt", Deleted: true}, now) {
		t.Error("a move is not undoing")
	}
}

// Many of my files deleted in one go is one line, not one per file; a move
// whose add arrives in a later set than its delete is not undoing.
func TestUndoneNoticesSummed(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "log"), 0o755)
	p := &Peer{
		cfg:   Config{RoomDir: dir, Display: "ben", AnnounceEvery: 50 * time.Millisecond},
		id:    "ben-11111111",
		log:   testLog(t),
		files: map[string]*head{}, incoming: map[string]*incoming{},
	}
	for _, f := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		p.note(notice{kind: noticeDeleted, path: "app/old/" + f + ".js", by: "ana", kept: "history/app/old/" + f + "~1-ben.js", sha: "sha-" + f})
	}
	p.note(notice{kind: noticeDeleted, path: "app/m.js", by: "ana", kept: "history/app/m~1-ben.js", sha: "sha-m"})
	p.note(notice{kind: noticeReverted, path: "app/r.js", by: "ana", kept: "history/app/r~1-ben.js", sha: "sha-r"})
	p.flushNotices(false)
	mine := func() string { b, _ := os.ReadFile(filepath.Join(dir, "log", p.id+".md")); return string(b) }
	if l := mine(); !strings.Contains(l, "undone: room/app/r.js: ana put back an earlier version over mine. Mine is kept at room/history/app/r~1-ben.js") || strings.Contains(l, "deleted") {
		t.Fatalf("after the first set:\n%s", l)
	}
	// The move's add arrives in the next set.
	p.files["app/new/m.js"] = &head{v: wire.FileVer{Path: "app/new/m.js", SHA: "sha-m"}}
	time.Sleep(120 * time.Millisecond)
	p.flushNotices(false)
	l := mine()
	if !strings.Contains(l, "undone: 7 of my files deleted by ana (room/app/old/a.js, room/app/old/b.js, room/app/old/c.js and 4 more). Mine are kept in room/history/") {
		t.Fatalf("no summary line:\n%s", l)
	}
	if strings.Count(l, "undone:") != 2 || strings.Contains(l, "m.js") {
		t.Fatalf("one line per file, or a move logged:\n%s", l)
	}
}
