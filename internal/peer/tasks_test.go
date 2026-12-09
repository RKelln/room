package peer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A room folder with logs and no network, for the parsing rules.
func taskRoom(t *testing.T) (dir, home string) {
	t.Helper()
	base := t.TempDir()
	dir = filepath.Join(base, "room")
	home = filepath.Join(base, "home")
	for _, d := range []string{filepath.Join(dir, "log"), home} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir, home
}

const (
	benID = "ben-0000aaaa"
	meiID = "meichen-1111bbbb"
	ziID  = "zi-2222cccc"
)

func logAt(t *testing.T, dir, id, who, text, hhmm string) {
	t.Helper()
	at, _ := time.Parse("15:04", hhmm)
	if err := AppendLog(dir, id, who, text, at); err != nil {
		t.Fatal(err)
	}
}

func TestTaskLifecycle(t *testing.T) {
	dir, home := taskRoom(t)
	logAt(t, dir, benID, "Ben", "joined", "10:00")
	logAt(t, dir, meiID, "Mei Chen", "joined", "10:00")
	logAt(t, dir, ziID, "Zi", "joined", "10:00")

	// Asks and tasks share one counter.
	if tag, _ := Ask(dir, benID, "ben", "Ben", "which map?", time.Now()); tag != "ben-1" {
		t.Fatalf("ask got %q", tag)
	}
	tag, err := AddTask(dir, benID, "ben", "Ben/ai", "@mei", "make the logo", time.Now())
	if err != nil || tag != "ben-2" {
		t.Fatalf("task: %q %v", tag, err)
	}
	if tag, _ := AddTask(dir, benID, "ben", "Ben", "anyone", "find bus stop data", time.Now()); tag != "ben-3" {
		t.Fatalf("second task got %q", tag)
	}
	if tag, _ := Ask(dir, benID, "ben", "Ben", "colours?", time.Now()); tag != "ben-4" {
		t.Fatalf("ask after tasks got %q", tag)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "log", benID+".md")); !strings.Contains(string(b), "task ben-2 for mei: make the logo") ||
		!strings.Contains(string(b), "task ben-3: find bus stop data") {
		t.Fatalf("log lines:\n%s", b)
	}

	// "--to mei" reaches Mei Chen; the other task is for anyone.
	out, _ := Status(home, dir, meiID, "", "room", time.Now())
	if !strings.Contains(out, "tasks for Mei Chen") || !strings.Contains(out, "ben-2") {
		t.Fatalf("Mei's status lacks her task:\n%s", out)
	}
	if !strings.Contains(out, "open tasks (") || !strings.Contains(out, "for anyone: find bus stop data") {
		t.Fatalf("Mei's status lacks the open task:\n%s", out)
	}
	if strings.Contains(out, "new log lines:") && strings.Contains(out, "] task #") {
		t.Fatalf("a task is also listed as a log line:\n%s", out)
	}
	zi, _ := Status(home, dir, ziID, "zi", "room", time.Now())
	if strings.Contains(zi, "tasks for Zi") {
		t.Fatalf("Zi has no task:\n%s", zi)
	}

	// Zi takes the open one: it moves to Zi's own list.
	logAt(t, dir, ziID, "Zi/ai", "take ben-3", "10:05")
	zi, _ = Status(home, dir, ziID, "zi", "room", time.Now())
	if !strings.Contains(zi, "tasks for Zi") || !strings.Contains(zi, "for Zi: find bus stop data") {
		t.Fatalf("Zi's take not shown:\n%s", zi)
	}

	// A comment is not done; a done line is.
	logAt(t, dir, meiID, "Mei Chen", "re ben-2: working on it", "10:06")
	if ts := readTasks(readLogs(dir)); ts[0].Done {
		t.Fatal("re closed a task")
	}
	logAt(t, dir, meiID, "Mei Chen/ai", "done ben-2: room/art/logo.svg", "10:20")
	ts := readTasks(readLogs(dir))
	if !ts[0].Done || ts[0].DoneBy != "Mei Chen" || ts[0].Note != "room/art/logo.svg" {
		t.Fatalf("done not read: %+v", ts[0])
	}
	out, _ = Status(home, dir, meiID, "", "room", time.Now())
	if strings.Contains(out, "tasks for Mei Chen") {
		t.Fatalf("finished task still listed:\n%s", out)
	}

	// done closes an ask too.
	logAt(t, dir, ziID, "Zi", "done ben-1", "10:21")
	out, _ = Status(home, dir, ziID, "", "room", time.Now())
	if strings.Contains(out, "which map?") {
		t.Fatalf("ask closed by done still open:\n%s", out)
	}

	list := TaskList(dir, ziID, "room", "")
	for _, want := range []string{"open tasks for Zi:", "ben-3", "finished (latest):", "ben-2 done by Mei Chen: make the logo (room/art/logo.svg)"} {
		if !strings.Contains(list, want) {
			t.Errorf("list lacks %q:\n%s", want, list)
		}
	}
	if w, _ := Who(home, dir, ziID, "room", time.Now()); !strings.Contains(w, "tasks: 1 open, 1 of them for you") {
		t.Errorf("who lacks the count:\n%s", w)
	}

	// Two takers are both shown; a plain take does not undo a done, a reopen
	// does; drop gives it back.
	logAt(t, dir, benID, "Ben", "take ben-3", "10:30")
	logAt(t, dir, benID, "Ben", "take ben-2", "10:31")
	ts = readTasks(readLogs(dir))
	if ts[1].Owner() != "Ben and Zi" || !ts[0].Done {
		t.Fatalf("takes: %q, done=%v", ts[1].Owner(), ts[0].Done)
	}
	logAt(t, dir, benID, "Ben", "reopen ben-2: after 1 done", "10:32")
	logAt(t, dir, ziID, "Zi", "drop ben-3", "10:33")
	ts = readTasks(readLogs(dir))
	if ts[0].Done || ts[1].Owner() != "Ben" {
		t.Fatalf("reopen/drop: done=%v owner=%q", ts[0].Done, ts[1].Owner())
	}
}

func TestTaskLookups(t *testing.T) {
	dir, _ := taskRoom(t)
	logAt(t, dir, meiID, "Mei Chen", "joined", "10:00")
	logAt(t, dir, benID, "Ben", "joined", "10:00")
	AddTask(dir, benID, "ben", "Ben", "Mei: Chen", "x", time.Now()) // a colon cannot break the line
	Ask(dir, benID, "ben", "Ben", "q?", time.Now())

	if ts := readTasks(readLogs(dir)); len(ts) != 1 || ts[0].For != "Mei Chen" || ts[0].Text != "x" {
		t.Fatalf("tasks: %+v", ts)
	}
	if task, ask := FindTask(dir, "Ben-1"); len(task) != 1 || ask {
		t.Fatal("FindTask by bare tag")
	}
	if task, ask := FindTask(dir, "#ben-2"); task != nil || !ask {
		t.Fatal("FindTask on an ask")
	}
	for in, want := range map[string]string{"ben-3": "ben-3", "#Ben-3": "ben-3", "Ben-3,": "ben-3", "ben-3x": "", "<ben-3>": "", "ben": "", "#3": "", "": ""} {
		if got := NormalTag(in); got != want {
			t.Errorf("NormalTag(%q) = %q, want %q", in, got, want)
		}
	}
	for name, want := range map[string]bool{"mei": true, "Mei Chen": true, "MEICHEN": true, "ben": true, "zi": false} {
		if ok, _ := KnownName(dir, name); ok != want {
			t.Errorf("KnownName(%q) = %v", name, ok)
		}
	}
	if _, err := AddTask(dir, benID, "ben", "Ben", "", "  ", time.Now()); err == nil {
		t.Error("empty task accepted")
	}
}

// Across two machines: a task made on one shows first in the other's status.
func TestTaskAcrossMachines(t *testing.T) {
	r := startRelay(t, "", nil)
	a := startPeer(t, "amira", testCode, r.url())
	b := startPeer(t, "dev", testCode, r.url())
	a.say(t, "joined")
	b.say(t, "joined")

	tag, err := AddTask(b.dir, b.ID(), "dev", "dev/codex", "amira", "clean the stop list", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	a.waitStatus(t, "tasks for amira")
	if err := AppendLog(a.dir, a.ID(), "amira/ai", "done "+tag+": room/data/stops.json", time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "done on B", func() bool { return strings.Contains(b.read(a.ID()), "done "+tag) })
	if l := TaskList(b.dir, b.ID(), "room", ""); !strings.Contains(l, tag+" done by amira") {
		t.Fatalf("B's list:\n%s", l)
	}
}

// Lines from room 0.3.0 carry a "#" before the tag; they still read, and an
// answer or done written either way closes them.
func TestOldHashTagsStillRead(t *testing.T) {
	dir, home := taskRoom(t)
	logAt(t, dir, benID, "Ben", "joined", "10:00")
	logAt(t, dir, meiID, "Mei Chen", "joined", "10:00")
	logAt(t, dir, benID, "Ben", "ask #ben-1: which map?", "10:01")
	logAt(t, dir, benID, "Ben", "task #ben-2 for Mei: logo", "10:02")
	logAt(t, dir, benID, "Ben", "ask #ben-3: colours?", "10:03")
	if tag := nextTag(readLogs(dir), "ben"); tag != "ben-4" {
		t.Fatalf("next tag after old ones: %q", tag)
	}
	logAt(t, dir, meiID, "Mei Chen", "re ben-1: leaflet", "10:04")
	logAt(t, dir, meiID, "Mei Chen", "re: #ben-3 blue", "10:04")
	logAt(t, dir, meiID, "Mei Chen", "done #ben-2", "10:05")
	out, _ := Status(home, dir, meiID, "", "room", time.Now())
	if strings.Contains(out, "which map?") || strings.Contains(out, "colours?") || strings.Contains(out, "logo") {
		t.Fatalf("old asks or task still open:\n%s", out)
	}
	if task, _ := FindTask(dir, "#ben-2"); len(task) != 1 || !task[0].Done || task[0].Tag != "ben-2" {
		t.Fatalf("old task: %+v", task)
	}
}

// Order needs no clock: a laptop on the wrong time zone cannot undo a done,
// and a reopen counts the dones it saw.
func TestOrderNeedsNoClock(t *testing.T) {
	dir, _ := taskRoom(t)
	logAt(t, dir, meiID, "Mei Chen", "task meichen-1: x", "10:00")
	logAt(t, dir, meiID, "Mei Chen", "done meichen-1.1111", "10:05")
	logAt(t, dir, benID, "Ben", "take meichen-1.1111", "04:00") // UTC laptop, had not seen the done
	if ts := readTasks(readLogs(dir)); !ts[0].Done || ts[0].Owner() != "Ben" {
		t.Fatalf("a take undid a done: %+v", ts[0])
	}
	logAt(t, dir, ziID, "Zi", "reopen meichen-1.1111: after 1 done", "02:57")
	if ts := readTasks(readLogs(dir)); ts[0].Done {
		t.Fatal("a reopen written with an earlier clock did not reopen")
	}
	logAt(t, dir, meiID, "Mei Chen", "done meichen-1.1111: really", "10:06")
	if ts := readTasks(readLogs(dir)); !ts[0].Done || ts[0].Note != "really" {
		t.Fatalf("a later done did not close it: %+v", ts[0])
	}

	// Within one log, the order written: take, drop, take in one minute is taken.
	logAt(t, dir, ziID, "Zi", "take meichen-1.1111", "11:00")
	logAt(t, dir, ziID, "Zi", "drop meichen-1.1111", "11:00")
	logAt(t, dir, ziID, "Zi", "take meichen-1.1111", "11:00")
	logAt(t, dir, benID, "Ben", "drop meichen-1.1111", "11:00")
	if ts := readTasks(readLogs(dir)); ts[0].Owner() != "Zi" {
		t.Fatalf("takers: %q", ts[0].Owner())
	}
	// Prose is not an event.
	logAt(t, dir, ziID, "Zi", "Take meichen-1's data and drop meichen-1.1111's colours", "11:01")
	logAt(t, dir, ziID, "Zi", "done meichen-1.1111's part, next", "11:01")
	if ts := readTasks(readLogs(dir)); ts[0].Owner() != "Zi" || ts[0].Dones != 2 {
		t.Fatalf("prose read as an event: %+v", ts[0])
	}
}

// Two people called Ben both write "ben-13" before seeing each other: both
// tasks stay, shown by full tag, and an event on a full tag hits only one.
func TestSameShortTagFromTwoPeople(t *testing.T) {
	dir, _ := taskRoom(t)
	a, b := "ben-0000aaaa", "ben-ffffcccc"
	logAt(t, dir, a, "Ben", "task ben-13: first ben's", "10:00")
	logAt(t, dir, b, "Ben", "task ben-13: second ben's", "10:00")
	ts := readTasks(readLogs(dir))
	if len(ts) != 2 || ts[0].Tag != "ben-13.0000" || ts[1].Tag != "ben-13.ffff" {
		t.Fatalf("tasks: %+v", ts)
	}
	if found, _ := FindTask(dir, "ben-13"); len(found) != 2 {
		t.Fatalf("short tag should name both: %d", len(found))
	}
	logAt(t, dir, meiID, "Mei Chen", "done ben-13.ffff", "10:01")
	ts = readTasks(readLogs(dir))
	if ts[0].Done || !ts[1].Done {
		t.Fatalf("done on a full tag: %v %v", ts[0].Done, ts[1].Done)
	}
	if tag := nextTag(readLogs(dir), "ben"); tag != "ben-14" {
		t.Fatalf("shared counter: %q", tag)
	}
	// One Ben's task alone shows short, and events still name it fully.
	dir2, _ := taskRoom(t)
	logAt(t, dir2, a, "Ben", "task ben-1: solo", "10:00")
	if ts := readTasks(readLogs(dir2)); ts[0].Tag != "ben-1" || ts[0].Full != "ben-1.0000" {
		t.Fatalf("solo: %+v", ts[0])
	}
	// --to member is nobody in particular.
	if isFor(Task{For: "member"}, "王芳", "member") {
		t.Fatal("--to member matched a person")
	}
	if !isFor(Task{For: "王芳"}, "王芳", "member") {
		t.Fatal("--to 王芳 did not match")
	}
}

// A new task shows in status however long the list, and the old ones do not
// repeat on every status.
func TestStatusShowsNewTasksNotTheWholeList(t *testing.T) {
	dir, home := taskRoom(t)
	logAt(t, dir, meiID, "Mei Chen", "joined", "10:00")
	logAt(t, dir, benID, "Ben", "joined", "10:00")
	for i := 1; i <= 9; i++ {
		AddTask(dir, benID, "ben", "Ben", "", fmt.Sprintf("old task %d", i), time.Now())
	}
	AddTask(dir, benID, "ben", "Ben", "Mei Chen", "mine", time.Now())
	Status(home, dir, meiID, "", "room", time.Now()) // first look
	out, _ := Status(home, dir, meiID, "", "room", time.Now())
	if !strings.Contains(out, "nothing new") || strings.Contains(out, "old task") || !strings.Contains(out, "9 other open task(s)") {
		t.Fatalf("second status repeats the list:\n%s", out)
	}
	if !strings.Contains(out, "tasks for Mei Chen") {
		t.Fatalf("own tasks should stay listed:\n%s", out)
	}
	AddTask(dir, benID, "ben", "Ben", "", "URGENT new: fix the build", time.Now())
	out, _ = Status(home, dir, meiID, "", "room", time.Now())
	if !strings.Contains(out, "URGENT new") || strings.Contains(out, "nothing new") {
		t.Fatalf("new task hidden:\n%s", out)
	}
}

// A task line counts only in its tag-owner's log, and a task's text answers no ask.
func TestTaskLinesCannotBeForged(t *testing.T) {
	dir, home := taskRoom(t)
	logAt(t, dir, benID, "Ben", "joined", "10:00")
	logAt(t, dir, ziID, "Zi", "ask zi-1: which map?", "10:00")
	logAt(t, dir, benID, "Ben", "task zi-2: not Ben's to make", "10:01")
	logAt(t, dir, benID, "Ben", "task ben-1: check re zi-1 later", "10:01")
	ts := readTasks(readLogs(dir))
	if len(ts) != 1 || ts[0].Tag != "ben-1" {
		t.Fatalf("tasks: %+v", ts)
	}
	if out, _ := Status(home, dir, ziID, "", "room", time.Now()); !strings.Contains(out, "which map?") {
		t.Fatalf("a task's text answered an ask:\n%s", out)
	}
	if _, unknown := Answers(dir, "re: covid-19 data looks thin"); len(unknown) != 0 {
		t.Fatalf("prose read as a tag: %v", unknown)
	}
	if _, unknown := Answers(dir, "re zi-9: hm"); len(unknown) != 1 {
		t.Fatalf("a mistyped tag should be noted: %v", unknown)
	}
}
