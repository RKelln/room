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
		return strings.Contains(l, "undone: room/app/a.txt: my version was replaced by ana's, which is an earlier version. Mine is kept at room/history/app/a~") &&
			strings.Contains(l, "undone: room/app/c.txt: my version was deleted by ana. Mine is kept at room/history/app/c~")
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
