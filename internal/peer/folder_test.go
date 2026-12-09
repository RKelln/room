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
