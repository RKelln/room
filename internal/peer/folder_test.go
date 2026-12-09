package peer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A project folder renamed while room was stopped (then a restart) must not
// read as "this person deleted everything".
func TestMovedFolderDeletesNothing(t *testing.T) {
	r := startRelay(t, "", nil)
	base := t.TempDir()
	a := startPeerAt(t, base, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	a.write(t, "app/x.txt", "keep me")
	waitFor(t, "file on B", func() bool { return b.has("app/x.txt", "keep me") })
	a.cancel()
	<-a.done
	if err := os.Rename(a.dir, a.dir+"-moved"); err != nil {
		t.Fatal(err)
	}
	a2 := startPeerAt(t, base, "amira", testCode, r.url())
	waitFor(t, "file fetched again", func() bool { return a2.has("app/x.txt", "keep me") })
	time.Sleep(500 * time.Millisecond)
	if !b.has("app/x.txt", "keep me") {
		t.Fatal("the teammate's copy was deleted")
	}
}

// An author who lost their folder starts a new, shorter log, and teammates
// take it, keeping the old lines in history.
func TestRestartedLogReachesTeammates(t *testing.T) {
	r := startRelay(t, "", nil)
	base := t.TempDir()
	a := startPeerAt(t, base, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	a.say(t, "a first line, long enough that the next one is shorter than it")
	waitFor(t, "line on B", func() bool { return strings.Contains(b.read(a.ID()), "a first line") })
	a.cancel()
	<-a.done
	if err := os.RemoveAll(a.dir); err != nil {
		t.Fatal(err)
	}
	a2 := startPeerAt(t, base, "amira", testCode, r.url())
	a2.say(t, "again")
	waitFor(t, "new line on B", func() bool { return strings.Contains(b.read(a2.ID()), "again") })
}

func TestClaimKeepsWhatTheTeamWrote(t *testing.T) {
	dir := t.TempDir()
	page := "## Who owns what\n\nWe split it like this:\n\n| who | what |\n|---|---|\n| Ana | words |\n\n## Next\n"
	os.WriteFile(filepath.Join(dir, "page.md"), []byte(page), 0o644)
	updateOwnersOnPage(dir, "words", "Ana", false)
	updateOwnersOnPage(dir, "app", "Ben", false)
	b, _ := os.ReadFile(filepath.Join(dir, "page.md"))
	want := "## Who owns what\n\nWe split it like this:\n\n| who | what |\n|---|---|\n| Ana | words |\n\n- room/words/: Ana\n- room/app/: Ben\n\n## Next\n"
	if string(b) != want {
		t.Fatalf("got:\n%q\nwant:\n%q", b, want)
	}
	updateOwnersOnPage(dir, "words", "Ana", true)
	updateOwnersOnPage(dir, "app", "Ben", true)
	if b, _ = os.ReadFile(filepath.Join(dir, "page.md")); !strings.Contains(string(b), "| Ana | words |") || strings.Contains(string(b), "room/") {
		t.Fatalf("after release:\n%s", b)
	}
}

func TestClaimKeepsWindowsLineEndings(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "page.md"), []byte("# T\r\n\r\n## Who owns what\r\n"), 0o644)
	updateOwnersOnPage(dir, "app", "Ben", false)
	b, _ := os.ReadFile(filepath.Join(dir, "page.md"))
	if strings.Count(string(b), "\r\n") != strings.Count(string(b), "\n") || !strings.Contains(string(b), "- room/app/: Ben") {
		t.Fatalf("%q", b)
	}
}

func TestMentionsOutsideRoom(t *testing.T) {
	project := t.TempDir()
	room := filepath.Join(project, "room")
	for _, f := range []string{"app/design/design.css", "sketch.html", "room/words/words.js", "AGENTS.md"} {
		p := filepath.Join(project, filepath.FromSlash(f))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("x"), 0o644)
	}
	for text, want := range map[string]string{
		"design is in app/design/ now":           "app/design is only on this computer",
		"see (app/design/design.css).":           "Move it to room/app/design/design.css",
		"open sketch.html":                       "sketch.html is only on this computer",
		"added room/poster/poster.png":           "room/poster/poster.png is not there",
		"saved " + project + "/sketch.html":      "sketch.html is only on this computer",
		"words are in room/words/words.js":       "",
		"words/words.js has the EN/ES text":      "",
		"updated AGENTS.md, see https://x.y/a/b": "",
		"and/or 3.5 e.g. re ana-1":               "",
	} {
		got := strings.Join(Mentions(room, project, text), "\n")
		if want == "" && got != "" || !strings.Contains(got, want) {
			t.Errorf("%q -> %q, want %q", text, got, want)
		}
	}
	if note := Unshared(room, "app/design"); !strings.Contains(note, "only this computer has") {
		t.Errorf("claimed folder with files outside: %q", note)
	}
	if note := Unshared(room, "words"); note != "" {
		t.Errorf("shared folder flagged: %q", note)
	}
}

func TestNamesAsTypedAndTwins(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(dir, "log"), 0o755)
	now := time.Now()
	AppendLog(dir, "ana-11111111", "Ana", "joined", now)
	AppendLog(dir, "ana-22222222", "Ana/claude", "joined", now)
	AppendLog(dir, "member-33333333", "李伟", "joined", now)
	out, _ := Who(home, dir, "member-33333333", "room", now)
	for _, want := range []string{"Ana (key 1111)", "Ana/claude (key 2222)", "李伟 (you)"} {
		if !strings.Contains(out, want) {
			t.Errorf("who lacks %q:\n%s", want, out)
		}
	}
	names, same := Teammates(dir, "ana-11111111", "ana")
	if !same || len(names) != 2 {
		t.Errorf("teammates %q, same %v", names, same)
	}
	// Two people called Ana do not both get ana-1.
	first, _ := Ask(dir, "ana-11111111", "ana", "Ana", "one?", now)
	second, _ := Ask(dir, "ana-22222222", "ana", "Ana", "two?", now)
	if first != "ana-1" || second != "ana-2" {
		t.Errorf("tags %s %s", first, second)
	}
	AppendLog(dir, "member-33333333", "李伟", "Re: ana-1 yes", now)
	if s, _ := Status(home, dir, "member-33333333", "", "room", now); strings.Contains(s, "ana-1 ") || !strings.Contains(s, "ana-2 ") {
		t.Errorf("answered ask still open, or the other closed:\n%s", s)
	}
}

func TestOwnersAfterRejoinAndProse(t *testing.T) {
	logs := map[string][]LogLine{
		"ana-11111111": {{Who: "Ana", Text: "claim room/words"}},                                        // before leaving
		"ana-22222222": {{Who: "Ana", Text: "claim room/words"}},                                        // after joining again
		"ben-33333333": {{Who: "Ben", Text: "release notes are done"}, {Who: "Ben", Text: "claim app"}}, // older form still read
	}
	own := owners(logs)
	if len(own["words"]) != 1 || len(own["app"]) != 1 || len(own) != 2 {
		t.Fatalf("%v", own)
	}
	logs["ana-22222222"] = append(logs["ana-22222222"], LogLine{Who: "Ana", Text: "release room/words"})
	if own = owners(logs); len(own["words"]) != 0 {
		t.Fatalf("release did not free the earlier claim: %v", own)
	}
}

// copyTree copies the regular files under src to dst.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A room folder deleted and made again at the same path while room runs (git
// switch to a branch without it, then back) is picked up again: what came
// back unchanged is not shared again, an edit made once room has caught up is
// shared, and while it was gone nothing was shared, deleted or set aside.
func TestFolderReplacedWhileRunning(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	for i := 0; i < 15; i++ { // over the mass-delete minimum
		a.write(t, "app/f"+string(rune('a'+i))+".txt", "x")
	}
	a.write(t, "app/notes.md", "before")
	a.say(t, "a line from amira")
	b.say(t, "a line from dev")
	waitFor(t, "files and logs on both", func() bool {
		return b.has("app/notes.md", "before") && b.has("app/fo.txt", "x") &&
			strings.Contains(b.read(a.ID()), "a line from amira") && strings.Contains(a.read(b.ID()), "a line from dev")
	})
	time.Sleep(200 * time.Millisecond) // let the stat cache settle
	before := a.stateSnapshot()

	saved := filepath.Join(t.TempDir(), "saved")
	copyTree(t, a.dir, saved)
	if err := os.RemoveAll(a.dir); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "A reports the folder missing", func() bool { return a.FileError() == LogMissing })
	b.say(t, "said while amira's folder was gone")
	time.Sleep(500 * time.Millisecond)
	if !b.has("app/fa.txt", "x") || !b.has("app/notes.md", "before") {
		t.Fatal("a delete was shared while the folder was missing")
	}
	if !strings.Contains(b.read(a.ID()), "a line from amira") {
		t.Fatal("the teammate set aside amira's log while her folder was missing")
	}

	back := time.Now()
	copyTree(t, saved, a.dir) // new mtimes, as git writes them
	waitFor(t, "A caught up again", func() bool { return a.FileError() == "" && caughtUp(a, back) })
	waitFor(t, "B's line reaches A's new folder", func() bool {
		return strings.Contains(a.read(b.ID()), "said while amira's folder was gone")
	})
	a.write(t, "app/notes.md", "after")
	waitFor(t, "the real edit reaches B", func() bool { return b.has("app/notes.md", "after") })
	a.say(t, "back again")
	waitFor(t, "A's new line reaches B", func() bool { return strings.Contains(b.read(a.ID()), "back again") })
	after := a.stateSnapshot()
	for path, seq := range before {
		if path != "app/notes.md" && after[path] != seq {
			t.Errorf("%s was shared again though it came back unchanged", path)
		}
	}
	if after["app/notes.md"] == before["app/notes.md"] {
		t.Error("the edit to app/notes.md was not shared")
	}
	if l := a.read(a.ID()); strings.Contains(l, "collision") {
		t.Errorf("a copy that came back unchanged was taken as a collision:\n%s", l)
	}
}

// caughtUp reports whether p's process says, in a live.json written after
// since by a scan that found room/log/, that it has caught up with the team
// and is not waiting to compare a folder that came back. A live.json from
// before the folder came back still says synced.
func caughtUp(p *testPeer, since time.Time) bool {
	l := readLiveAt(p.cfg.Home)
	return l.Time.After(since) && l.FileError == "" && l.Synced && !l.Rejoining && l.Waiting == 0
}

// emptyDir removes everything inside dir and keeps dir itself.
func emptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
}

// A folder that comes back as an old copy (git switch back to a commit, a
// backup) is not shared as my edits: the team's newer edit and new file
// survive, a file the team deleted stays deleted, my log on teammates keeps
// what I wrote after the copy was made, and my copies that differed are kept
// in history. Both ways it can come back: a new folder at the path, and the
// same folder emptied and filled again.
func TestStaleFolderComesBack(t *testing.T) {
	for _, how := range []string{"replaced", "refilled"} {
		t.Run(how, func(t *testing.T) {
			r := startRelay(t, "", nil)
			a := startPeer(t, "ana", testCode, r.url())
			b := startPeer(t, "ben", testCode, r.url())
			a.write(t, "notes.md", "old notes")
			a.write(t, "app/keep.txt", "unchanged")
			a.write(t, "app/gone.txt", "the team deletes this")
			a.say(t, "line one by ana")
			waitFor(t, "ana's files on ben", func() bool {
				return b.has("notes.md", "old notes") && b.has("app/gone.txt", "the team deletes this") &&
					strings.Contains(b.read(a.ID()), "line one by ana")
			})
			time.Sleep(200 * time.Millisecond)
			saved := filepath.Join(t.TempDir(), "saved")
			copyTree(t, a.dir, saved) // the commit

			b.write(t, "notes.md", "newer notes by ben")
			b.write(t, "app/new.txt", "ben's new file")
			os.Remove(filepath.Join(b.dir, "app", "gone.txt"))
			a.say(t, "line two by ana, after the commit")
			waitFor(t, "ben's work on ana, ana's line on ben", func() bool {
				return a.has("notes.md", "newer notes by ben") && a.has("app/new.txt", "ben's new file") && a.gone("app/gone.txt") &&
					strings.Contains(b.read(a.ID()), "line two by ana")
			})
			time.Sleep(200 * time.Millisecond)

			if how == "replaced" {
				if err := os.RemoveAll(a.dir); err != nil {
					t.Fatal(err)
				}
			} else {
				emptyDir(t, a.dir)
			}
			waitFor(t, "ana reports the folder missing", func() bool { return a.FileError() == LogMissing })
			back := time.Now()
			copyTree(t, saved, a.dir) // git switch back: the committed, older copy
			waitFor(t, "ana caught up again", func() bool { return a.FileError() == "" && caughtUp(a, back) })
			waitFor(t, "ana has the team's versions", func() bool {
				return a.has("notes.md", "newer notes by ben") && a.has("app/new.txt", "ben's new file") && a.gone("app/gone.txt")
			})
			waitFor(t, "ana's own log is whole again", func() bool { return strings.Contains(a.read(a.ID()), "line two by ana") })
			a.say(t, "line three by ana")
			waitFor(t, "line three on ben", func() bool { return strings.Contains(b.read(a.ID()), "line three by ana") })
			time.Sleep(500 * time.Millisecond)

			if !b.has("notes.md", "newer notes by ben") {
				t.Error("ben's newer edit was undone")
			}
			if !b.has("app/new.txt", "ben's new file") {
				t.Error("ben's new file was deleted")
			}
			if !b.gone("app/gone.txt") || !a.gone("app/gone.txt") {
				t.Error("a file the team deleted came back")
			}
			if !b.has("app/keep.txt", "unchanged") || !a.has("app/keep.txt", "unchanged") {
				t.Error("an unchanged file was lost")
			}
			if l := b.read(a.ID()); !strings.Contains(l, "line one by ana") || !strings.Contains(l, "line two by ana") || strings.Count(l, "line two by ana") != 1 {
				t.Errorf("ana's log on ben lost or repeated lines:\n%s", l)
			}
			if e, _ := os.ReadDir(filepath.Join(b.dir, "history", "log")); len(e) != 0 {
				t.Errorf("ben set aside ana's log: %v", e)
			}
			if !contains(a.history("notes.md"), "old notes") {
				t.Error("ana's differing copy of notes.md is not in her history")
			}
			if !contains(a.history("app/gone.txt"), "the team deletes this") {
				t.Error("ana's copy of the deleted file is not in her history")
			}
			if l := a.read(a.ID()); !strings.Contains(l, "out of date: 2 copies here were not the team's when room caught up") {
				t.Errorf("ana's log does not say what happened:\n%s", l)
			}
			out, _ := Status(a.cfg.Home, a.dir, a.ID(), "ai", "room", time.Now())
			if !strings.Contains(out, "out-of-date copies set aside") || !strings.Contains(out, "copies here were not the team's") {
				t.Errorf("ana's status does not say what happened:\n%s", out)
			}
			if strings.Contains(out, "collisions (") {
				t.Errorf("an out-of-date copy is listed as a collision to merge:\n%s", out)
			}
		})
	}
}

// A folder that comes back marked as another room's, or without log/, is
// not taken: nothing is shared from it and nothing is deleted.
func TestReopenRefusesWrongFolder(t *testing.T) {
	for _, how := range []string{"other room", "no log"} {
		t.Run(how, func(t *testing.T) {
			r := startRelay(t, "", nil)
			a := startPeer(t, "ana", testCode, r.url())
			b := startPeer(t, "ben", testCode, r.url())
			a.write(t, "app/x.txt", "ana's")
			waitFor(t, "file on ben", func() bool { return b.has("app/x.txt", "ana's") })
			if err := os.RemoveAll(a.dir); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "ana reports the folder missing", func() bool { return a.FileError() == LogMissing })
			if how == "other room" {
				os.MkdirAll(filepath.Join(a.dir, "log"), 0o755)
				os.WriteFile(filepath.Join(a.dir, folderMark), []byte("0123456789abcdef0123456789abcdef\n"), 0o644)
			} else {
				os.MkdirAll(filepath.Join(a.dir, "app"), 0o755)
			}
			os.WriteFile(filepath.Join(a.dir, "app", "y.txt"), []byte("not for this room"), 0o644)
			time.Sleep(time.Second)
			if a.FileError() != LogMissing {
				t.Fatalf("took the folder: %q", a.FileError())
			}
			if !b.has("app/x.txt", "ana's") || !b.gone("app/y.txt") {
				t.Fatal("something was shared from the wrong folder")
			}
			if how == "other room" {
				if m, _ := os.ReadFile(filepath.Join(a.dir, folderMark)); !strings.HasPrefix(string(m), "0123") {
					t.Fatal("the other room's mark was overwritten")
				}
			}
		})
	}
}

// On filesystems without stable inodes the folder at the path can look like
// a different one at every scan. While the held folder still sees log/, it
// is never reopened.
func TestNoReopenWhileLogIsSeen(t *testing.T) {
	held, other := t.TempDir(), t.TempDir()
	for _, d := range []string{held, other} {
		os.MkdirAll(filepath.Join(d, "log"), 0o755)
	}
	root, err := os.OpenRoot(held)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	p := &Peer{cfg: Config{RoomDir: other}, root: root, log: testLog(t)}
	if p.reopenIfReplaced() {
		t.Fatal("reopened though the held folder still has log/")
	}
}
