package main

import (
	"os"
	"strings"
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

// reader says who is running a command. label goes after the person's name in
// log lines; cursor is where their place in status is kept. Both are "" for a
// person. An agent keeps the same cursor whatever it calls itself.
func reader(flag string, given bool) (label, cursor string) {
	found := detectHarness()
	if !given && found == "" {
		return "", ""
	}
	if found != "" {
		return found, found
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
