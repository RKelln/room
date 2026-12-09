package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RKelln/room/internal/peer"
)

func TestKeepOutOfGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed") // room needs no git; the test checks git agrees
	}
	t.Setenv("ROOM_HOME", t.TempDir())
	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@x"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q")
	exclude := filepath.Join(repo, ".git", "info", "exclude")
	own, _ := os.ReadFile(exclude) // git init's own template, if any
	c := config{Dir: filepath.Join(repo, "my project", "room")}
	os.MkdirAll(filepath.Join(c.Dir, "app"), 0o755)
	os.WriteFile(filepath.Join(c.Dir, "app", "a.txt"), []byte("theirs"), 0o644)
	os.WriteFile(filepath.Join(repo, "my project", "main.go"), []byte("mine"), 0o644)

	notes := keepOutOfGit(c, true)
	if len(notes) != 1 || !strings.Contains(notes[0], "leave room/ out of commits") {
		t.Fatalf("join notes: %q", notes)
	}
	if st := git("status", "--porcelain", "-uall"); strings.Contains(st, "room") || !strings.Contains(st, "main.go") {
		t.Fatalf("git status after join:\n%s", st)
	}
	if again := keepOutOfGit(c, true); len(again) != 0 {
		t.Fatalf("second join said: %q", again)
	}

	// Taken out by hand: a restart does not put it back, and doctor says so.
	os.WriteFile(exclude, own, 0o644)
	if n := keepOutOfGit(c, false); len(n) != 1 || !strings.Contains(n[0], "does not leave it out") {
		t.Fatalf("after removal by hand: %q", n)
	}
	if b, _ := os.ReadFile(exclude); string(b) != string(own) {
		t.Fatal("line put back without a join")
	}

	// Already committed: the line still goes in, and the way to untrack is given.
	git("add", "-A")
	git("commit", "-qm", "oops")
	notes = keepOutOfGit(c, true)
	if len(notes) != 2 || !strings.Contains(notes[1], "rm -r --cached 'my project/room'") {
		t.Fatalf("tracked notes: %q", notes)
	}

	// leave takes out exactly what join added.
	if got := removeGitExclude(c); got != exclude {
		t.Fatalf("removeGitExclude = %q", got)
	}
	if b, _ := os.ReadFile(exclude); string(b) != string(own) {
		t.Fatalf("exclude after leave: %q, want %q", b, own)
	}
	if _, err := os.Stat(gitRecord()); err == nil {
		t.Fatal("record left behind")
	}
}

func TestKeepOutOfGitNoRepo(t *testing.T) {
	t.Setenv("ROOM_HOME", t.TempDir())
	c := config{Dir: filepath.Join(t.TempDir(), "room")}
	os.MkdirAll(c.Dir, 0o755)
	if n := keepOutOfGit(c, true); n != nil {
		t.Fatalf("notes without a repository: %q", n)
	}
	if removeGitExclude(c) != "" {
		t.Fatal("removed something with no repository")
	}
}

// A retired laptop keeps room/ out of git, and keeps the record, so a later
// leave or join still finds the line.
func TestRetireKeepsGitExclude(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("ROOM_HOME", t.TempDir())
	repo := t.TempDir()
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	exclude := filepath.Join(repo, ".git", "info", "exclude")
	c := config{Dir: filepath.Join(repo, "room")}
	os.MkdirAll(c.Dir, 0o755)
	os.WriteFile(filepath.Join(c.Dir, "theirs.txt"), []byte("theirs"), 0o644)
	writeBrief(c, true)
	keepOutOfGit(c, true)
	before, _ := os.ReadFile(exclude)

	if err := retire(c, peer.ErrClosed); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exclude); string(b) != string(before) || !strings.Contains(string(b), peer.ExcludeMarker) {
		t.Fatalf("exclude after retiring: %q", b)
	}
	if _, _, ok := readGitRecord(); !ok {
		t.Fatal("record gone after retiring")
	}
	if b, err := os.ReadFile(filepath.Join(repo, "AGENTS.md")); err == nil {
		t.Fatalf("instructions left after retiring: %q", b)
	}
	if _, err := os.Stat(filepath.Join(c.Dir, "theirs.txt")); err != nil {
		t.Fatal("a teammate's file went with retiring")
	}
	if note := closedNote(); !strings.Contains(note, "removed its instructions for AI tools") || !strings.Contains(note, c.Dir) {
		t.Fatalf("closed sentence: %q", note)
	}
	if got := gitExcludeKept(c); got != exclude {
		t.Fatalf("gitExcludeKept = %q", got)
	}
}

// Lines written under the earlier marker are still room's, and still removed.
func TestOldExcludeMarkerRemoved(t *testing.T) {
	t.Setenv("ROOM_HOME", t.TempDir())
	repo := t.TempDir()
	os.MkdirAll(filepath.Join(repo, ".git", "info"), 0o755)
	os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	c := config{Dir: filepath.Join(repo, "room")}
	os.MkdirAll(c.Dir, 0o755)
	exclude := filepath.Join(repo, ".git", "info", "exclude")
	os.WriteFile(exclude, []byte("# mine\n# added by room join; removed by room leave\n/room/\n"), 0o644)
	if gitExcludeKept(c) != exclude {
		t.Fatal("old marker not recognised")
	}
	if removeGitExclude(c) != exclude {
		t.Fatal("old marker not removed")
	}
	if b, _ := os.ReadFile(exclude); string(b) != "# mine\n" {
		t.Fatalf("after removal: %q", b)
	}
}

// In a linked worktree the line goes in the repository's shared
// info/exclude, and the note says it applies in every worktree.
func TestKeepOutOfGitWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("ROOM_HOME", t.TempDir())
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@x"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("commit", "-q", "--allow-empty", "-m", "one")
	wt := filepath.Join(t.TempDir(), "feature")
	git("worktree", "add", "-q", wt)
	c := config{Dir: filepath.Join(wt, "room")}
	os.MkdirAll(c.Dir, 0o755)
	notes := keepOutOfGit(c, true)
	if len(notes) != 1 || !strings.Contains(notes[0], "shared by every worktree of this repository") {
		t.Fatalf("worktree notes: %q", notes)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, ".git", "info", "exclude")); !strings.Contains(string(b), "/room/") {
		t.Fatalf("not in the shared exclude: %q", b)
	}
	// In the main work tree the note does not say it.
	os.Remove(gitRecord())
	removeGitExclude(c)
	c = config{Dir: filepath.Join(repo, "room")}
	os.MkdirAll(c.Dir, 0o755)
	if notes := keepOutOfGit(c, true); len(notes) != 1 || strings.Contains(notes[0], "worktree") {
		t.Fatalf("main tree notes: %q", notes)
	}
}
