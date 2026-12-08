package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEachChatHasItsOwnPlace(t *testing.T) {
	for _, h := range harnessEnv {
		t.Setenv(h.env, "")
	}
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	if _, c := reader("ai", true); c != "claude" {
		t.Fatal("no chat id:", c)
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", "one")
	label, first := reader("ai", true)
	_, again := reader("ai", true)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "../two")
	_, second := reader("ai", true)
	if label != "claude" || first != again || first == second || len(second) != len("claude-12345678") || filepath.Base(second) != second {
		t.Fatal(label, first, again, second)
	}
}

func TestOpenCodeChats(t *testing.T) {
	for _, h := range harnessEnv {
		t.Setenv(h.env, "")
	}
	t.Setenv("OPENCODE", "1")
	t.Setenv("OPENCODE_SESSION_ID", "ses_abc")
	if label, c := reader("ai", true); label != "opencode" || len(c) != len("opencode-12345678") {
		t.Fatal(label, c)
	}
}

func TestOldChatPlacesAreDropped(t *testing.T) {
	home := t.TempDir()
	old := time.Now().Add(-oldChat - time.Hour)
	for _, n := range []string{"cursor.json", "cursor-claude.json", "cursor-claude-0000aaaa.json", "cursor-claude-0000bbbb.json"} {
		p := filepath.Join(home, n)
		os.WriteFile(p, []byte("{}"), 0o600)
		if n != "cursor-claude-0000bbbb.json" {
			os.Chtimes(p, old, old)
		}
	}
	dropOldCursors(home, time.Now())
	left, _ := filepath.Glob(filepath.Join(home, "*.json"))
	if len(left) != 3 {
		t.Fatal(left)
	}
}
