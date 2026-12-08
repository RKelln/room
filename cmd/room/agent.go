package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Which AI tool is running this command, from what the tools put in the
// environment of their shells. Agents asked to name themselves guess
// differently from one chat to the next ("opencode", then the model's name),
// so the brief asks only for "--agent ai" and the name is read from here.
var harnessEnv = []struct{ env, name string }{
	{"OPENCODE", "opencode"},
	{"GEMINI_CLI", "gemini"},
	{"CODEX_THREAD_ID", "codex"},
	{"CODEX_SANDBOX", "codex"},
	{"CURSOR_AGENT", "cursor"},
	{"CLAUDECODE", "claude"},
}

func detectHarness() string {
	for _, h := range harnessEnv {
		if os.Getenv(h.env) != "" {
			return h.name
		}
	}
	return ""
}

// chatEnv is where a tool puts the id of the chat its shell belongs to, so
// that two chats of one tool do not use up each other's news. A tool that is
// not listed keeps one place for all its chats.
var chatEnv = map[string]string{
	"claude":   "CLAUDE_CODE_SESSION_ID",
	"codex":    "CODEX_THREAD_ID",
	"opencode": "OPENCODE_SESSION_ID",
}

// chatCursor names this chat's place: the tool, and a short form of the chat
// id that is safe in a file name.
func chatCursor(tool string) string {
	id := os.Getenv(chatEnv[tool])
	if id == "" {
		return tool
	}
	return fmt.Sprintf("%s-%x", tool, sha256.Sum256([]byte(id)))[:len(tool)+9]
}

// oldChat is how long a chat's place is kept after it last looked.
const oldChat = 3 * 24 * time.Hour

// dropOldCursors removes the places of chats that have not looked in a while,
// so they do not pile up. The person's and each tool's own are kept.
func dropOldCursors(home string, now time.Time) {
	found, _ := filepath.Glob(filepath.Join(home, "cursor-*-*.json"))
	for _, f := range found {
		if fi, err := os.Stat(f); err == nil && now.Sub(fi.ModTime()) > oldChat {
			os.Remove(f)
		}
	}
}

// reader says who is running a command. label goes after the person's name in
// log lines; cursor is where their place in status is kept. Both are "" for a
// person. An agent keeps the same cursor whatever it calls itself, and each
// chat has its own where the tool says which chat it is.
func reader(flag string, given bool) (label, cursor string) {
	found := detectHarness()
	if !given && found == "" {
		return "", ""
	}
	if found != "" {
		return found, chatCursor(found)
	}
	if label = agentLabel(flag); label == "" {
		label = "ai"
	}
	return label, "agent"
}

// agentLabel keeps a tool's name readable ("claude-code") and harmless.
func agentLabel(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.' {
			b.WriteRune(r)
		}
		if b.Len() == 24 {
			break
		}
	}
	return strings.Trim(b.String(), "-.")
}
