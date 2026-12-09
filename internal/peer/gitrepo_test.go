package peer

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeRepo makes dir a work tree with a bare-minimum git dir.
func fakeRepo(t *testing.T, dir string) string {
	t.Helper()
	g := filepath.Join(dir, ".git")
	if err := os.MkdirAll(g, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(g, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return g
}

func TestFindGitRepo(t *testing.T) {
	top := t.TempDir()
	room := filepath.Join(top, "sub", "my project", "room")
	if err := os.MkdirAll(room, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, ok := FindGitRepo(room); ok {
		t.Fatal("found a repository where there is none")
	}

	g := fakeRepo(t, top)
	r, ok := FindGitRepo(room)
	if !ok {
		t.Fatal("enclosing repository not found")
	}
	if r.Rel != "sub/my project/room" || r.Pattern() != "/sub/my project/room/" {
		t.Fatalf("rel %q pattern %q", r.Rel, r.Pattern())
	}
	realG, _ := filepath.EvalSymlinks(g)
	if got, _ := filepath.EvalSymlinks(filepath.Dir(filepath.Dir(r.Exclude))); got != realG {
		t.Fatalf("exclude %s is not in %s", r.Exclude, realG)
	}

	// A .git without HEAD is not a repository: git looks further up, and so do we.
	if err := os.MkdirAll(filepath.Join(top, "sub", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r, _ := FindGitRepo(room); r.Rel != "sub/my project/room" {
		t.Fatalf("stopped at a .git that is not a repository: %+v", r)
	}

	// A room folder that is itself the top of a repository is GitDirs's case.
	fakeRepo(t, room)
	if r, _ := FindGitRepo(room); r.Rel != "sub/my project/room" {
		t.Fatalf("room/.git taken as the enclosing repository: %+v", r)
	}
}

func TestFindGitRepoWorktree(t *testing.T) {
	top := t.TempDir()
	main := filepath.Join(top, "main")
	g := fakeRepo(t, main)
	wt := filepath.Join(g, "worktrees", "feature")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(wt, "HEAD"), []byte("ref: refs/heads/feature\n"), 0o644)
	os.WriteFile(filepath.Join(wt, "commondir"), []byte("../..\n"), 0o644)
	tree := filepath.Join(top, "feature")
	os.MkdirAll(filepath.Join(tree, "room"), 0o755)
	os.WriteFile(filepath.Join(tree, ".git"), []byte("gitdir: "+wt+"\n"), 0o644)

	r, ok := FindGitRepo(filepath.Join(tree, "room"))
	if !ok {
		t.Fatal("worktree not found")
	}
	if r.GitDir != wt || r.Exclude != filepath.Join(g, "info", "exclude") || r.Rel != "room" {
		t.Fatalf("worktree read wrong: %+v", r)
	}

	// A submodule: a relative gitdir, no commondir.
	sub := filepath.Join(main, "lib")
	mod := filepath.Join(g, "modules", "lib")
	os.MkdirAll(mod, 0o755)
	os.WriteFile(filepath.Join(mod, "HEAD"), []byte("x\n"), 0o644)
	os.MkdirAll(filepath.Join(sub, "room"), 0o755)
	os.WriteFile(filepath.Join(sub, ".git"), []byte("gitdir: ../.git/modules/lib\n"), 0o644)
	r, ok = FindGitRepo(filepath.Join(sub, "room"))
	if !ok || r.Exclude != filepath.Join(mod, "info", "exclude") {
		t.Fatalf("submodule read wrong: %+v", r)
	}
}

func TestExcludeAddRemove(t *testing.T) {
	top := t.TempDir()
	room := filepath.Join(top, "proj", "room")
	os.MkdirAll(room, 0o755)
	fakeRepo(t, top)
	r, _ := FindGitRepo(room)
	if r.Ignored() || r.HasExclude() {
		t.Fatal("ignored before anything was added")
	}

	// info/ is missing in a fresh fake repo: it is made.
	if err := r.AddExclude(); err != nil {
		t.Fatal(err)
	}
	if !r.Ignored() || !r.HasExclude() {
		t.Fatal("not ignored after adding the line")
	}
	r.AddExclude() // twice adds once
	b, _ := os.ReadFile(r.Exclude)
	if strings.Count(string(b), ExcludeMarker) != 1 || !strings.Contains(string(b), "\n/proj/room/\n") {
		t.Fatalf("exclude file: %q", b)
	}

	// Somebody's own lines, before and after, survive removal untouched.
	own := "# mine\n*.log" // no final newline
	os.WriteFile(r.Exclude, []byte(own), 0o644)
	r.AddExclude()
	os.WriteFile(r.Exclude, append(must(os.ReadFile(r.Exclude)), "build/\n"...), 0o644)
	if ok, err := RemoveExclude(r.Exclude, r.Pattern()); !ok || err != nil {
		t.Fatalf("remove: %v %v", ok, err)
	}
	if got := string(must(os.ReadFile(r.Exclude))); got != own+"\nbuild/\n" {
		t.Fatalf("after remove: %q", got)
	}

	// A marker whose next line was edited is not room's any more.
	os.WriteFile(r.Exclude, []byte(ExcludeMarker+"\n/other/\n"), 0o644)
	if ok, _ := RemoveExclude(r.Exclude, r.Pattern()); ok {
		t.Fatal("removed a line room did not write")
	}

	// Already ignored by the project's .gitignore: nothing to add.
	os.WriteFile(r.Exclude, nil, 0o644)
	os.WriteFile(filepath.Join(top, "proj", ".gitignore"), []byte("room/\n"), 0o644)
	if !r.Ignored() {
		t.Fatal(".gitignore in a folder on the way down not read")
	}
	os.WriteFile(filepath.Join(top, "proj", ".gitignore"), []byte("room/\n!room/\n"), 0o644)
	if r.Ignored() {
		t.Fatal("re-included folder taken as ignored")
	}
}

func TestExcludeRefusesLinks(t *testing.T) {
	top := t.TempDir()
	room := filepath.Join(top, "room")
	os.MkdirAll(room, 0o755)
	g := fakeRepo(t, top)
	elsewhere := filepath.Join(t.TempDir(), "x")
	os.WriteFile(elsewhere, []byte("keep\n"), 0o644)
	os.MkdirAll(filepath.Join(g, "info"), 0o755)
	if err := os.Symlink(elsewhere, filepath.Join(g, "info", "exclude")); err != nil {
		t.Skip("no symbolic links here")
	}
	r, _ := FindGitRepo(room)
	if err := r.AddExclude(); err == nil {
		t.Fatal("wrote through a link")
	}
	if string(must(os.ReadFile(elsewhere))) != "keep\n" {
		t.Fatal("file behind the link changed")
	}
}

func TestTracked(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	for _, v := range []string{"2", "3", "4"} {
		top := t.TempDir()
		git := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", append([]string{"-C", top, "-c", "user.name=t", "-c", "user.email=t@x", "-c", "index.version=" + v}, args...)...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		git("init", "-q")
		room := filepath.Join(top, "proj", "room")
		os.MkdirAll(filepath.Join(room, "app"), 0o755)
		os.WriteFile(filepath.Join(top, "proj", "main.go"), []byte("x"), 0o644)
		os.WriteFile(filepath.Join(top, "proj", "roomy.txt"), []byte("x"), 0o644)
		git("add", "-A")
		git("commit", "-qm", "one")
		r, ok := FindGitRepo(room)
		if !ok {
			t.Fatal("not found")
		}
		if r.Tracked() {
			t.Fatalf("v%s: tracked with nothing of room/ committed", v)
		}
		os.WriteFile(filepath.Join(room, "app", "a.txt"), []byte("x"), 0o644)
		git("add", "-A")
		git("update-index", "--index-version", v)
		if !r.Tracked() {
			t.Fatalf("v%s: room/app/a.txt in the index, not seen", v)
		}
	}
}

func must(b []byte, _ error) []byte { return b }

// A sha256 repository's index has longer object ids; Tracked reads it too,
// in index versions 2 and 4.
func TestTrackedSHA256(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	for _, v := range []string{"2", "4"} {
		top := t.TempDir()
		git := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", append([]string{"-C", top, "-c", "user.name=t", "-c", "user.email=t@x", "-c", "index.version=" + v}, args...)...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Skipf("git %v: %v (a git without sha256?)\n%s", args, err, out)
			}
		}
		git("init", "-q", "--object-format=sha256")
		room := filepath.Join(top, "proj", "room")
		os.MkdirAll(filepath.Join(room, "app"), 0o755)
		for _, f := range []string{"a-long-name-first.txt", "b.txt", "proj/main.go", "proj/roomy.txt"} {
			os.WriteFile(filepath.Join(top, filepath.FromSlash(f)), []byte("x"), 0o644)
		}
		git("add", "-A")
		git("commit", "-qm", "one")
		r, ok := FindGitRepo(room)
		if !ok {
			t.Fatal("not found")
		}
		if r.Tracked() {
			t.Fatalf("sha256 v%s: tracked with nothing of room/ committed", v)
		}
		os.WriteFile(filepath.Join(room, "app", "a.txt"), []byte("x"), 0o644)
		git("add", "-A")
		git("update-index", "--index-version", v)
		if !r.Tracked() {
			t.Fatalf("sha256 v%s: room/app/a.txt in the index, not seen", v)
		}
	}
}
