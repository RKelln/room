package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RKelln/room/brief"
)

func TestBriefWriteAndRemove(t *testing.T) {
	project := t.TempDir()
	c := config{Dir: filepath.Join(project, "room")}
	own := "# My project\n\nUse tabs.\n"
	os.WriteFile(filepath.Join(project, "AGENTS.md"), []byte(own), 0o644)

	for range 2 { // writing twice must not add a second block
		if err := writeBrief(c, true); err != nil {
			t.Fatal(err)
		}
	}
	agents, _ := os.ReadFile(filepath.Join(project, "AGENTS.md"))
	claude, _ := os.ReadFile(filepath.Join(project, "CLAUDE.md"))
	guide, _ := os.ReadFile(filepath.Join(c.Dir, "README.md"))
	if !strings.HasPrefix(string(agents), own) || strings.Count(string(agents), brief.Start) != 1 {
		t.Fatalf("AGENTS.md:\n%s", agents)
	}
	if !strings.Contains(string(agents), "status --agent ai") || !strings.Contains(string(claude), "status --agent ai") {
		t.Fatalf("agent flag missing:\n%s\n%s", agents, claude)
	}
	for name, b := range map[string][]byte{"AGENTS.md": agents, "CLAUDE.md": claude, "README.md": guide} {
		if strings.Contains(string(b), "{{") {
			t.Errorf("%s has an unfilled placeholder", name)
		}
		if !strings.Contains(string(b), roomCmd()) {
			t.Errorf("%s does not name the program's path", name)
		}
	}

	// A block removed by hand is not put back when room starts.
	os.Remove(filepath.Join(project, "CLAUDE.md"))
	if err := writeBrief(c, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(project, "CLAUDE.md")); err == nil {
		t.Fatal("CLAUDE.md came back after the person removed it")
	}

	// Text the person adds after the block survives leave.
	f, _ := os.OpenFile(filepath.Join(project, "AGENTS.md"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("\n## Later\n\nMore rules.\n")
	f.Close()
	writeBrief(c, true)
	removeBrief(c)
	agents, _ = os.ReadFile(filepath.Join(project, "AGENTS.md"))
	if want := own + "\n## Later\n\nMore rules.\n"; string(agents) != want {
		t.Fatalf("after leave:\n%q\nwant\n%q", agents, want)
	}
	if _, err := os.Stat(filepath.Join(project, "CLAUDE.md")); err == nil {
		t.Fatal("CLAUDE.md that room created was left behind")
	}
	if _, err := os.Stat(filepath.Join(c.Dir, "README.md")); err == nil {
		t.Fatal("guide left behind")
	}
}

func TestCutBlockHalfBlockLeftAlone(t *testing.T) {
	if _, ok := cutBlock("x\n" + brief.Start + " ...\nno end\n"); ok {
		t.Fatal("a block with no end marker was cut")
	}
}
