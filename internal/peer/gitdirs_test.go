package peer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitDirs(t *testing.T) {
	dir := t.TempDir()
	mk := func(rel string, asFile bool) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if asFile {
			if err := os.WriteFile(p, []byte("gitdir: /elsewhere\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			return
		}
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	mk(".git", false)                      // a clone at the top of room/
	mk("project/.git", true)               // a worktree: .git is a file
	mk("project/node_modules/.git", false) // heavy, skipped
	mk("history/.git", false)              // room's own store, skipped
	mk("a/b/c/.git", false)                // too deep to matter

	got := GitDirs(dir)
	joined := strings.Join(got, ",")
	if !strings.Contains(joined, ".git") {
		t.Fatalf("top-level .git missed: %v", got)
	}
	if !strings.Contains(joined, "project/.git") {
		t.Fatalf("worktree file missed: %v", got)
	}
	if strings.Contains(joined, "node_modules") || strings.Contains(joined, "history") {
		t.Fatalf("skipped directories were scanned: %v", got)
	}
	if strings.Contains(joined, "a/b/c") {
		t.Fatalf("scan went deeper than %d levels: %v", gitScanDepth, got)
	}
	if len(got) != 2 {
		t.Fatalf("want 2 repositories, got %v", got)
	}
}

func TestGitDirsCleanRoom(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "log"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := GitDirs(dir); len(got) != 0 {
		t.Fatalf("a room with no repository should report none, got %v", got)
	}
}
