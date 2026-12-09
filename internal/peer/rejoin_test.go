package peer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// waitLong is waitFor with a longer deadline, for holds that last seconds.
func waitLong(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

// A folder comes back with an old copy while the only teammate online is a
// newcomer with no files yet, whose state hash is the empty one, as mine is
// after the heads are dropped. That is not catching up: nothing of the old
// copy, file or log, is shared until the teammate who has the team's work is
// back, and then the team's versions win.
func TestRejoinEmptyTeammate(t *testing.T) {
	r := startRelay(t, "", nil)
	baseB := t.TempDir()
	a := startPeer(t, "ana", testCode, r.url())
	b := startPeerAt(t, baseB, "ben", testCode, r.url())
	a.write(t, "notes.md", "old notes")
	a.write(t, "app/gone.txt", "the team deletes this")
	a.say(t, "line one by ana")
	waitFor(t, "on ben", func() bool {
		return b.has("notes.md", "old notes") && b.has("app/gone.txt", "the team deletes this") &&
			strings.Contains(b.read(a.ID()), "line one by ana")
	})
	time.Sleep(200 * time.Millisecond)
	saved := filepath.Join(t.TempDir(), "saved")
	copyTree(t, a.dir, saved)
	b.write(t, "notes.md", "newer notes by ben")
	os.Remove(filepath.Join(b.dir, "app", "gone.txt"))
	a.say(t, "line two by ana, after the copy")
	waitFor(t, "ben's work on ana, ana's line on ben", func() bool {
		return a.has("notes.md", "newer notes by ben") && a.gone("app/gone.txt") &&
			strings.Contains(b.read(a.ID()), "line two by ana")
	})
	time.Sleep(300 * time.Millisecond)
	b.stop()

	if err := os.RemoveAll(a.dir); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "ana away", func() bool { return a.FileError() == LogMissing })
	c := startPeer(t, "cat", testCode, r.url())
	time.Sleep(time.Second)
	copyTree(t, saved, a.dir)
	// Longer than the timed hold, the old miss count for my log, and the
	// minute's worth of announcements it now also needs (12 at 150ms).
	time.Sleep(3 * time.Second)
	if l := readLiveAt(a.cfg.Home); !l.Rejoining {
		t.Errorf("ana stopped holding the old copy with only a newcomer online: %+v", l)
	}
	if c.has("notes.md", "old notes") || c.has("app/gone.txt", "the team deletes this") {
		t.Error("the old copy was shared with the newcomer")
	}

	b2 := startPeerAt(t, baseB, "ben", testCode, r.url())
	back := time.Now()
	waitFor(t, "ana caught up", func() bool { return caughtUp(a, back) })
	waitFor(t, "ana has the team's versions", func() bool {
		return a.has("notes.md", "newer notes by ben") && a.gone("app/gone.txt")
	})
	waitFor(t, "ana's own log is whole again", func() bool { return strings.Contains(a.read(a.ID()), "line two by ana") })
	time.Sleep(500 * time.Millisecond)
	if !b2.has("notes.md", "newer notes by ben") {
		s, _ := b2.file("notes.md")
		t.Errorf("ben's newer edit was undone: %q", s)
	}
	if !b2.gone("app/gone.txt") {
		t.Error("a file the team deleted came back")
	}
	if l := b2.read(a.ID()); !strings.Contains(l, "line two by ana") {
		t.Errorf("ana's log on ben lost a line:\n%s", l)
	}
	if e, _ := os.ReadDir(filepath.Join(b2.dir, "history", "log")); len(e) != 0 {
		t.Errorf("ben set aside ana's log: %v", e)
	}
	if !contains(a.history("notes.md"), "old notes") {
		t.Error("ana's differing copy of notes.md is not in her history")
	}
}

// When every teammate online has no files, and the ones who had them never
// come back, the hold does not last forever: once teammates have been online
// for rejoinWait, the copy here is shared, and so is the log here.
func TestRejoinAllEmptyTeamDoesNotHang(t *testing.T) {
	r := startRelay(t, "", nil)
	fast := func(c *Config) { c.AnnounceEvery = 40 * time.Millisecond } // rejoinWait 4.8s
	a := startPeer(t, "ana", testCode, r.url(), fast)
	b := startPeer(t, "ben", testCode, r.url())
	a.write(t, "notes.md", "ana's notes")
	a.say(t, "line one by ana")
	waitFor(t, "on ben", func() bool { return b.has("notes.md", "ana's notes") })
	time.Sleep(200 * time.Millisecond)
	saved := filepath.Join(t.TempDir(), "saved")
	copyTree(t, a.dir, saved)
	b.write(t, "notes.md", "ben's newer notes") // so the copy here differs from what ana had
	a.say(t, "line two by ana, after the copy")
	waitFor(t, "line two on ben, ben's notes on ana", func() bool {
		return strings.Contains(b.read(a.ID()), "line two by ana") && a.has("notes.md", "ben's newer notes")
	})
	time.Sleep(200 * time.Millisecond)
	b.stop() // and never comes back

	emptyDir(t, a.dir)
	waitFor(t, "ana away", func() bool { return a.FileError() == LogMissing })
	copyTree(t, saved, a.dir)
	waitFor(t, "ana holding", func() bool { return readLiveAt(a.cfg.Home).Rejoining })
	c := startPeer(t, "cat", testCode, r.url()) // after: ana has nothing to give it now
	time.Sleep(2 * time.Second)
	if c.has("notes.md", "ana's notes") {
		t.Fatal("shared before the wait was over")
	}
	waitLong(t, 10*time.Second, "the copy here shared with the newcomer", func() bool { return c.has("notes.md", "ana's notes") })
	waitLong(t, 10*time.Second, "ana's log shared as it is here", func() bool { return strings.Contains(c.read(a.ID()), "line one by ana") })
	if l := readLiveAt(a.cfg.Home); l.Rejoining {
		t.Errorf("ana still says she is waiting: %+v", l)
	}
}

// `room join` on a folder without log/, on a computer that has been in the
// room: join makes log/ itself before room starts, so room cannot see that the
// folder is new. ForgetFolder leaves the hold in the saved state instead, and
// the old copy is not shared over the team's newer work.
func TestJoinOverOldCopy(t *testing.T) {
	r := startRelay(t, "", nil)
	baseA, baseB := t.TempDir(), t.TempDir()
	a := startPeerAt(t, baseA, "ana", testCode, r.url())
	b := startPeerAt(t, baseB, "ben", testCode, r.url())
	a.write(t, "notes.md", "old notes")
	a.write(t, "app/gone.txt", "the team deletes this")
	waitFor(t, "on ben", func() bool { return b.has("notes.md", "old notes") && b.has("app/gone.txt", "the team deletes this") })
	time.Sleep(200 * time.Millisecond)
	saved := filepath.Join(t.TempDir(), "saved")
	copyTree(t, a.dir, saved)
	os.RemoveAll(filepath.Join(saved, "log")) // a copy of the files, without room's log/
	os.RemoveAll(filepath.Join(saved, "history"))
	b.write(t, "notes.md", "newer notes by ben")
	os.Remove(filepath.Join(b.dir, "app", "gone.txt"))
	waitFor(t, "ben's work on ana", func() bool { return a.has("notes.md", "newer notes by ben") && a.gone("app/gone.txt") })
	time.Sleep(300 * time.Millisecond)
	a.stop()
	b.stop()

	// What join does: the folder has no log/, so forget it, make log/, start.
	if err := os.RemoveAll(a.dir); err != nil {
		t.Fatal(err)
	}
	copyTree(t, saved, a.dir)
	rejoin, err := ForgetFolder(a.cfg.Home, testCode, a.dir)
	if err != nil || !rejoin {
		t.Fatalf("ForgetFolder = %v, %v; want a hold", rejoin, err)
	}
	if err := os.MkdirAll(filepath.Join(a.dir, "log"), 0o755); err != nil {
		t.Fatal(err)
	}
	a2 := startPeerAt(t, baseA, "ana", testCode, r.url())
	time.Sleep(2 * time.Second) // well past the timed hold of a fresh start
	if l := readLiveAt(a2.cfg.Home); !l.Rejoining {
		t.Errorf("ana is not holding the old copy: %+v", l)
	}

	b2 := startPeerAt(t, baseB, "ben", testCode, r.url())
	back := time.Now()
	waitFor(t, "ana caught up", func() bool { return caughtUp(a2, back) })
	waitFor(t, "ana has the team's versions", func() bool {
		return a2.has("notes.md", "newer notes by ben") && a2.gone("app/gone.txt")
	})
	time.Sleep(500 * time.Millisecond)
	if !b2.has("notes.md", "newer notes by ben") {
		s, _ := b2.file("notes.md")
		t.Errorf("ben's newer edit was undone: %q", s)
	}
	if !b2.gone("app/gone.txt") {
		t.Error("a file the team deleted came back")
	}
	if !contains(a2.history("notes.md"), "old notes") {
		t.Error("ana's differing copy of notes.md is not in her history")
	}
}

// On a computer that has never been in the room, ForgetFolder only forgets:
// the first to join shares what is in the folder after the usual short hold.
func TestForgetFolderFirstJoin(t *testing.T) {
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, "state.json"), []byte(`{"room":"x"}`), 0o600)
	rejoin, err := ForgetFolder(home, testCode, filepath.Join(home, "room"))
	if err != nil || rejoin {
		t.Fatalf("ForgetFolder = %v, %v; want no hold", rejoin, err)
	}
	if _, err := os.Stat(filepath.Join(home, "state.json")); !os.IsNotExist(err) {
		t.Error("state.json is still there")
	}
}

// While rejoining, status says to wait before editing; a teammate's version
// that cannot be put in place (a file open in another program) is named.
func TestStatusRejoinAndBlocked(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(dir, "log"), 0o755)
	b, _ := json.Marshal(Live{Time: time.Now(), PID: os.Getpid(), Connected: true, Rejoining: true, Blocked: "app/notes.docx"})
	os.WriteFile(filepath.Join(home, "live.json"), b, 0o600)
	out, err := Status(home, dir, "ana-00000000", "ai", "room", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Wait to edit files in room/ until this line goes.",
		"waiting to put the team's version of room/app/notes.docx in place: close it if it is open.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
}

// The fallback counts only time with a teammate online, and fires only while
// one is: a newcomer heard briefly, then nobody, must not end the hold.
func TestRejoinFallbackNeedsSomeoneOnline(t *testing.T) {
	r := startRelay(t, "", nil)
	fast := func(c *Config) { c.AnnounceEvery = 40 * time.Millisecond } // rejoinWait 4.8s
	baseB := t.TempDir()
	a := startPeer(t, "ana", testCode, r.url(), fast)
	b := startPeerAt(t, baseB, "ben", testCode, r.url())
	a.write(t, "notes.md", "old")
	waitFor(t, "on ben", func() bool { return b.has("notes.md", "old") })
	time.Sleep(300 * time.Millisecond)
	saved := filepath.Join(t.TempDir(), "saved")
	copyTree(t, a.dir, saved)
	b.write(t, "notes.md", "ben newer")
	waitFor(t, "on ana", func() bool { return a.has("notes.md", "ben newer") })
	time.Sleep(300 * time.Millisecond)
	b.stop()
	emptyDir(t, a.dir)
	waitFor(t, "ana away", func() bool { return a.FileError() == LogMissing })
	copyTree(t, saved, a.dir)
	waitFor(t, "ana holding", func() bool { return readLiveAt(a.cfg.Home).Rejoining })
	c := startPeer(t, "cat", testCode, r.url())
	time.Sleep(500 * time.Millisecond)
	c.stop()                    // a newcomer, heard, gone
	time.Sleep(7 * time.Second) // well past rejoinWait
	if !readLiveAt(a.cfg.Home).Rejoining {
		t.Fatal("the hold ended with nobody online")
	}
	b2 := startPeerAt(t, baseB, "ben", testCode, r.url())
	back := time.Now()
	waitFor(t, "ana caught up", func() bool { return caughtUp(a, back) })
	time.Sleep(500 * time.Millisecond)
	if !b2.has("notes.md", "ben newer") || !a.has("notes.md", "ben newer") {
		s, _ := b2.file("notes.md")
		t.Errorf("ben's newer edit was undone: %q", s)
	}
}

// A version only this computer had (the teammate was offline when it was
// made) comes back unchanged with the folder: it is mine and the newest, not
// an old copy. It stays in place, the hold ends without waiting out the
// fallback, and the teammate gets it, not an "out of date" note.
func TestRejoinKeepsMyUnsharedVersion(t *testing.T) {
	r := startRelay(t, "", nil)
	fast := func(c *Config) { c.AnnounceEvery = 40 * time.Millisecond } // rejoinWait 4.8s
	baseB := t.TempDir()
	a := startPeer(t, "ana", testCode, r.url(), fast)
	b := startPeerAt(t, baseB, "ben", testCode, r.url())
	a.write(t, "notes.md", "v1")
	waitFor(t, "v1 on ben", func() bool { return b.has("notes.md", "v1") })
	time.Sleep(300 * time.Millisecond)
	b.stop()
	a.write(t, "notes.md", "v2 only ana has")
	time.Sleep(500 * time.Millisecond)
	saved := filepath.Join(t.TempDir(), "saved")
	copyTree(t, a.dir, saved)
	emptyDir(t, a.dir)
	waitFor(t, "ana away", func() bool { return a.FileError() == LogMissing })
	copyTree(t, saved, a.dir)
	waitFor(t, "ana holding", func() bool { return readLiveAt(a.cfg.Home).Rejoining })
	b2 := startPeerAt(t, baseB, "ben", testCode, r.url())
	start := time.Now()
	waitLong(t, 3*time.Second, "the hold ends well before the fallback", func() bool { return caughtUp(a, start) })
	waitFor(t, "v2 on ben", func() bool { return b2.has("notes.md", "v2 only ana has") })
	time.Sleep(500 * time.Millisecond)
	if !a.has("notes.md", "v2 only ana has") {
		s, _ := a.file("notes.md")
		t.Errorf("ana's own newest version was replaced: %q", s)
	}
	if l := a.read(a.ID()); strings.Contains(l, "out of date") || strings.Contains(l, "collision") {
		t.Errorf("ana's log reports her own newest version as set aside:\n%s", l)
	}
	if l := b2.read(a.ID()); strings.Contains(l, "collision") {
		t.Errorf("a collision was logged:\n%s", l)
	}
}

// On a first join, a file already in the folder that the team also has is
// the person's own work, not an old copy: it is a collision to merge.
func TestFirstJoinFileIsCollisionNotOutOfDate(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "ana", testCode, r.url())
	a.write(t, "notes.md", "ana's notes")
	waitFor(t, "ana shares it", func() bool { return a.stateSnapshot()["notes.md"] != 0 })
	base := t.TempDir()
	dir := filepath.Join(base, "project", "room")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "notes.md"), []byte("cat's own notes"), 0o644)
	c := startPeerAt(t, base, "cat", testCode, r.url())
	waitFor(t, "cat logs it", func() bool { return strings.Contains(c.read(c.ID()), "notes.md") })
	l := c.read(c.ID())
	if !strings.Contains(l, "collision: room/notes.md") || strings.Contains(l, "out of date") {
		t.Errorf("cat's log:\n%s", l)
	}
	if !contains(c.history("notes.md"), "cat's own notes") {
		t.Error("cat's own notes are not in history")
	}
}
