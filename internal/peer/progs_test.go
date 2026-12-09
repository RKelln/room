package peer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readLiveAt(home string) Live {
	var l Live
	b, _ := os.ReadFile(filepath.Join(home, "live.json"))
	json.Unmarshal(b, &l)
	return l
}

func withVersion(v string) func(*Config) { return func(c *Config) { c.Version = v } }

// A teammate on another program version still syncs; both sides are told who
// is behind. Updating, with no new log line, clears it for everyone.
func TestVersionWarning(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url(), withVersion("0.3.1"))
	base := t.TempDir()
	b := startPeerAt(t, base, "dev", testCode, r.url(), withVersion("0.3.0"))
	a.say(t, "joined")
	b.say(t, "joined")
	waitFor(t, "A to hear B's version", func() bool { return readLiveAt(a.cfg.Home).Progs[b.ID()] == "0.3.0" })
	waitFor(t, "B to hear A's version", func() bool { return readLiveAt(b.cfg.Home).Progs[a.ID()] == "0.3.1" })

	out, _ := Status(a.cfg.Home, a.dir, a.ID(), "", "room", time.Now())
	if !strings.Contains(out, "older room than this computer's 0.3.1: dev (0.3.0). They should run the install line again") {
		t.Fatalf("A's status:\n%s", out)
	}
	out, _ = Who(b.cfg.Home, b.dir, b.ID(), "room", time.Now())
	if !strings.Contains(out, "this computer runs room 0.3.0, but amira runs 0.3.1. Your person should run the install line again") {
		t.Fatalf("B's who:\n%s", out)
	}
	if !strings.Contains(b.read(a.ID()), "joined") {
		t.Fatal("different versions must still sync")
	}

	b.stop()
	b = startPeerAt(t, base, "dev", testCode, r.url(), withVersion("0.3.1"))
	waitFor(t, "A to hear B updated", func() bool { return readLiveAt(a.cfg.Home).Progs[b.ID()] == "0.3.1" })
	out, _ = Status(a.cfg.Home, a.dir, a.ID(), "", "room", time.Now())
	if strings.Contains(out, "install line") {
		t.Fatalf("warning after update:\n%s", out)
	}
}

func TestVersionNotes(t *testing.T) {
	logs := map[string][]LogLine{
		benID: {{Author: benID, Who: "Ben", Text: "joined"}},
		meiID: {{Author: meiID, Who: "Mei Chen/ai", Text: "joined"}},
	}
	cases := []struct {
		mine  string
		progs map[string]string
		want  []string
	}{
		{"0.3.1", map[string]string{benID: "0.3.1", meiID: "0.3.1"}, nil},
		{"", map[string]string{benID: "0.3.0"}, nil},
		{"dev", map[string]string{benID: "0.3.0"}, nil},
		{"0.3.1", map[string]string{benID: "dev", meiID: ""}, nil},
		{"0.3.1", map[string]string{benID: "0.3.0", meiID: "0.2.9"}, []string{"older room than this computer's 0.3.1: Ben (0.3.0), Mei Chen (0.2.9)."}},
		{"0.3.1", map[string]string{benID: "0.3.2", meiID: "0.10.0"}, []string{"this computer runs room 0.3.1, but Mei Chen runs 0.10.0."}},
		{"v0.3.1", map[string]string{benID: "0.3.0", meiID: "0.4.0"}, []string{"but Mei Chen runs 0.4.0", "Ben (0.3.0)"}},
	}
	for i, c := range cases {
		got := versionNotes(c.mine, c.progs, logs, "room")
		if len(got) != len(c.want) {
			t.Fatalf("case %d: %q", i, got)
		}
		for j, w := range c.want {
			if !strings.Contains(got[j], w) {
				t.Fatalf("case %d line %d: %q lacks %q", i, j, got[j], w)
			}
		}
	}
}
