package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/RKelln/room/brief"
	"github.com/RKelln/room/internal/keys"
)

// Nothing here may touch the real state folder of whoever runs the tests.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "room-test")
	if err != nil {
		panic(err)
	}
	os.Setenv("ROOM_HOME", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestParseJoin(t *testing.T) {
	const code = "alpha-bravo-charlie-delta-echo-foxtrot"
	for _, c := range []struct{ line, name string }{
		{code + " --as Ana", "Ana"},
		{"alpha bravo charlie delta echo foxtrot --as Mei Chen", "Mei Chen"},
		{"--as Zoë " + code, "Zoë"},
		{code + " —as Dee", "Dee"}, // long dash from a word processor
		{code + " -as=Dee", "Dee"}, // one dash
		{"Alpha, bravo, charlie – delta, echo, foxtrot. --AS 李伟", "李伟"},
		{code + " --as \"[x]/y\n\" --relay ws://127.0.0.1:1", "xy"},
	} {
		a, err := parseJoin(strings.Split(c.line, " "))
		if err != nil || a.code != code || a.name != c.name {
			t.Errorf("%q -> code %q name %q %v", c.line, a.code, a.name, err)
		}
	}
	if _, err := parseJoin([]string{code, "--as"}); err != errNoName {
		t.Errorf("--as with nothing after it: %v", err)
	}
}

func TestPlainName(t *testing.T) {
	for in, want := range map[string]string{"Ana": "ana", "Zoë": "zoe", "Éric": "eric", "Mei Chen": "meichen", "O'Brien": "obrien", "李伟": "", "3PO": "po"} {
		if got := keys.CleanName(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestCodeHelp(t *testing.T) {
	if s := codeHelp("abacus-abdomn-abdominal-abide"); !strings.Contains(s, `did you mean "abdomen"`) {
		t.Errorf("%s", s)
	}
	if s := codeHelp("abacus-abdomen-abdominal-abide-ability"); !strings.Contains(s, "5 words") {
		t.Errorf("%s", s)
	}
}

func TestNotAProject(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("USERPROFILE", h)
	for _, d := range []string{"Desktop/team", "Documents", "OneDrive - X/Desktop", "work"} {
		os.MkdirAll(filepath.Join(h, filepath.FromSlash(d)), 0o755)
	}
	for d, bad := range map[string]bool{"": true, "Documents": true, "OneDrive - X/Desktop": true, "Desktop/team": false, "work": false} {
		if got := notAProject(filepath.Join(h, filepath.FromSlash(d))); (got != "") != bad {
			t.Errorf("%q -> %q", d, got)
		}
	}
}

func TestQuoteCmd(t *testing.T) {
	for _, c := range []struct{ goos, in, want string }{
		{"linux", "/home/a/.room/bin/room", "/home/a/.room/bin/room"},
		{"darwin", "/Users/Jo Lee/.room/bin/room", "'/Users/Jo Lee/.room/bin/room'"},
		{"windows", `C:\Users\ana\.room\bin\room.exe`, "C:/Users/ana/.room/bin/room.exe"},
		{"windows", `C:\Users\Jo Lee\.room\bin\room.exe`, `"C:/Users/Jo Lee/.room/bin/room.exe"`},
	} {
		if got := quoteCmd(c.goos, c.in); got != c.want {
			t.Errorf("%s %q -> %s", c.goos, c.in, got)
		}
	}
	if s := blockText("windows", `"C:/Users/Jo Lee/room.exe"`); !strings.Contains(s, "PowerShell") {
		t.Error("no PowerShell note")
	}
}

func TestReader(t *testing.T) {
	for _, h := range harnessEnv {
		t.Setenv(h.env, "")
	}
	for _, id := range chatEnv {
		t.Setenv(id, "")
	}
	if l, c := reader("", false); l != "" || c != "" {
		t.Errorf("a person: %q %q", l, c)
	}
	// Whatever an unknown tool calls itself, it keeps one place.
	_, c1 := reader("opencode", true)
	_, c2 := reader("deepseek", true)
	if c1 != c2 || c1 == "" {
		t.Errorf("cursors %q %q", c1, c2)
	}
	t.Setenv("OPENCODE", "1")
	if l, c := reader("deepseek", true); l != "opencode" || c != "opencode" {
		t.Errorf("detected: %q %q", l, c)
	}
}

func TestLockIsExclusive(t *testing.T) {
	t.Setenv("ROOM_HOME", t.TempDir())
	if lockHeld() {
		t.Fatal("held before anyone took it")
	}
	release, err := takeLock()
	if err != nil {
		t.Fatal(err)
	}
	if !lockHeld() {
		t.Fatal("not held")
	}
	release()
	if lockHeld() {
		t.Fatal("still held")
	}
	// A pid left behind by a restart, now another program's, is not room.
	os.WriteFile(pidPath(), []byte("1\n"), 0o600)
	if pid := runningPID(); pid != 0 {
		t.Fatalf("took process %d for room", pid)
	}
	os.WriteFile(pidPath(), []byte(strconv.Itoa(os.Getppid())+"\n"), 0o600) // alive, and not room
	release, err = takeLock()
	if err != nil {
		t.Fatalf("a reused pid stopped room starting: %v", err)
	}
	release()
}

func TestLogStaysSmall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.log")
	l, err := openCapped(path, 1000)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for range 500 {
		l.Write([]byte(strings.Repeat("x", 99) + "\n"))
	}
	for _, p := range []string{path, path + ".old"} {
		if fi, err := os.Stat(p); err != nil || fi.Size() > 1100 {
			t.Errorf("%s: %v", p, err)
		}
	}
}

func TestOwnReadmeIsKept(t *testing.T) {
	c := config{Dir: filepath.Join(t.TempDir(), "room")}
	os.MkdirAll(c.Dir, 0o755)
	os.WriteFile(filepath.Join(c.Dir, "README.md"), []byte("# Ours\n"), 0o644)
	removeBrief(c)
	if err := writeBrief(c, true); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(c.Dir, "README-before-room.md")); err != nil || string(b) != "# Ours\n" {
		t.Fatalf("%q %v", b, err)
	}
}

// What is left of a block cut in half, and the text after it, are the person's.
func TestHalfABlockKeepsTheirText(t *testing.T) {
	c := config{Dir: filepath.Join(t.TempDir(), "room")}
	agents := filepath.Join(filepath.Dir(c.Dir), "AGENTS.md")
	os.WriteFile(agents, []byte("# Mine\n"+brief.Start+"\nhalf\n\nMY NOTES\n"), 0o600)
	for range 2 { // join, then a restart refreshing the block
		if err := writeBrief(c, true); err != nil {
			t.Fatal(err)
		}
	}
	removeBrief(c)
	b, _ := os.ReadFile(agents)
	if !strings.Contains(string(b), "MY NOTES") || strings.Contains(string(b), brief.End) {
		t.Fatalf("%q", b)
	}
	if fi, _ := os.Stat(agents); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("mode became %v", fi.Mode().Perm())
	}
}

func TestLinkedInstructionFiles(t *testing.T) {
	project, elsewhere := t.TempDir(), filepath.Join(t.TempDir(), "global.md")
	c := config{Dir: filepath.Join(project, "room")}
	agents, claude := filepath.Join(project, "AGENTS.md"), filepath.Join(project, "CLAUDE.md")
	os.WriteFile(agents, []byte("# rules\n"), 0o644)
	if err := os.Symlink("AGENTS.md", claude); err != nil {
		t.Skip("cannot make links here:", err)
	}
	check := func(link, want string) {
		t.Helper()
		if err := writeBrief(c, true); err != nil {
			t.Fatal(err)
		}
		removeBrief(c)
		if got, err := os.Readlink(link); err != nil || got != want {
			t.Fatalf("%s is no longer a link to %s: %q %v", link, want, got, err)
		}
	}
	check(claude, "AGENTS.md")
	if b, _ := os.ReadFile(agents); string(b) != "# rules\n" {
		t.Fatalf("%q", b)
	}
	// A link out of the project is not followed.
	os.Remove(claude)
	os.WriteFile(elsewhere, []byte("# everywhere\n"), 0o644)
	os.Symlink(elsewhere, claude)
	if err := writeBrief(c, true); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(elsewhere); string(b) != "# everywhere\n" {
		t.Fatalf("wrote outside the project: %q", b)
	}
	check(claude, elsewhere)
}

func TestReadmeWordsAreNeverLost(t *testing.T) {
	t.Setenv("ROOM_HOME", t.TempDir())
	c := config{Dir: filepath.Join(t.TempDir(), "room")}
	os.MkdirAll(c.Dir, 0o755)
	readme := filepath.Join(c.Dir, "README.md")
	write := func() {
		t.Helper()
		if err := writeBrief(c, true); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(readme, []byte("FIRST\n"), 0o644)
	write()
	os.WriteFile(readme, []byte("SECOND\n"), 0o644)
	write()
	os.WriteFile(readme, []byte(brief.Guide(roomCmd())+"ADDED\n"), 0o644)
	write()
	os.WriteFile(readme, []byte(brief.Guide(roomCmd())+"ADDED LATER\n"), 0o644)
	removeBrief(c)
	var all []byte
	found, _ := filepath.Glob(filepath.Join(c.Dir, "*.md"))
	for _, f := range found {
		b, _ := os.ReadFile(f)
		all = append(all, b...)
	}
	for _, want := range []string{"FIRST", "SECOND", "ADDED\n", "ADDED LATER"} {
		if !strings.Contains(string(all), want) {
			t.Errorf("lost %q (files %v)", want, found)
		}
	}
	// An untouched guide is removed.
	write()
	removeBrief(c)
	if _, err := os.Stat(readme); err == nil {
		t.Error("the guide stayed")
	}
}

func TestLeaveRemovesOnlyTheProgram(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "bin")
	os.MkdirAll(bin, 0o755)
	for _, f := range []string{"room", "room.exe.old.1", "theirs"} {
		os.WriteFile(filepath.Join(bin, f), nil, 0o755)
	}
	if left := removeProgram(bin); left != "" {
		t.Fatal(left)
	}
	if found, _ := os.ReadDir(bin); len(found) != 1 || found[0].Name() != "theirs" {
		t.Fatalf("%v", found)
	}
}

// Two commands looking at the lock at once must not take each other for room.
func TestLookingDoesNotHoldTheLock(t *testing.T) {
	t.Setenv("ROOM_HOME", t.TempDir())
	os.WriteFile(lockPath(), nil, 0o600)
	look, err := os.OpenFile(lockPath(), os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer look.Close()
	if err := lockFile(look, false); err != nil {
		t.Fatal(err)
	}
	if lockHeld() {
		t.Fatal("another command's look read as a running room")
	}
}

// The tool is for any team. To keep one event's words out of what it ships,
// list them in .avoid-words at the top of the repository (not committed), one
// per line. Whole words, any case.
func TestAvoidWords(t *testing.T) {
	list, err := os.ReadFile("../../.avoid-words")
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("no .avoid-words file")
	} else if err != nil {
		t.Fatal(err)
	}
	var quoted []string
	for _, line := range strings.Split(string(list), "\n") {
		if w := strings.TrimSpace(line); w != "" && !strings.HasPrefix(w, "#") {
			quoted = append(quoted, regexp.QuoteMeta(w))
		}
	}
	if len(quoted) == 0 {
		t.Skip(".avoid-words is empty")
	}
	words := regexp.MustCompile(`(?i)\b(` + strings.Join(quoted, "|") + `)\b`)
	for _, dir := range []string{".", "../../internal", "../../brief"} {
		filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.HasSuffix(path, "_test.go") || !(strings.HasSuffix(path, ".go") || strings.HasSuffix(path, ".md")) {
				return nil
			}
			b, _ := os.ReadFile(path)
			if m := words.FindString(string(b)); m != "" {
				t.Errorf("%s names %q", path, m)
			}
			return nil
		})
	}
}
