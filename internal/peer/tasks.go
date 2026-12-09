package peer

// room task, take, drop and done: the team's to-do list. Like asks and
// claims, a task is a line in its author's own log, so two people adding
// tasks at the same moment can never overwrite each other, and the list is the
// same on every machine once the logs have synced.
//
//	task ben-3 for Mei: make the logo      work for one person
//	task ben-4: find a bus stop dataset    work for anyone
//	take ben-4.a5bf                        "I'll do it"
//	drop ben-4.a5bf                        "not me after all"
//	done ben-3.a5bf: logo in room/art/     finished; anyone may close a task
//	reopen ben-3.a5bf: after 1 done        not finished after all
//
// Asks and tasks share one counter, so a tag names one thing. Tags have no
// "#": in a shell it starts a comment, so "room done #ben-3" loses the tag.
//
// Take, drop, done and reopen name the task by its full tag: the short tag
// plus four characters of its author's key. Two people with the same name can
// write the same short tag before either sees the other's; the full tag still
// names one task, whatever order the logs arrive in.
//
// Nothing here depends on the clock. Log times are to the minute and in each
// laptop's own time zone, so they cannot order lines across laptops. Takes and
// drops change only the writer's own name and are read in that log's order. A
// reopen records how many dones its writer had seen, and a task is done while
// it has more dones than any reopen saw.

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/RKelln/room/internal/keys"
)

const tagPat = `#?[a-z][a-z0-9]{0,19}-\d+(?:\.[0-9a-f]{4})?`

// canon is a tag as room writes and compares it: lower case, no "#".
func canon(s string) string { return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(s), "#")) }

// shortOf is a tag without its author part: "ben-3.a5bf" is "ben-3".
func shortOf(tag string) string {
	if i := strings.IndexByte(tag, '.'); i > 0 {
		return tag[:i]
	}
	return tag
}

// nameOf is the name part of a tag: "ben" for "ben-3".
func nameOf(tag string) string {
	s := shortOf(tag)
	if i := strings.LastIndexByte(s, '-'); i > 0 {
		return s[:i]
	}
	return s
}

var (
	taskRE   = regexp.MustCompile(`^task (` + tagPat + `)(?: for ([^:]{1,40}))?: (.*)$`)
	doneRE   = regexp.MustCompile(`^done (` + tagPat + `)(?::|$)`)
	eventRE  = regexp.MustCompile(`^(take|drop|reopen|done) (` + tagPat + `)(?::|$)`)
	reopenRE = regexp.MustCompile(`after (\d+) done`)
)

// Task is one task as the logs tell it now.
type Task struct {
	Tag    string   // as shown: the short tag, or the full one when two tasks share it
	Short  string   // as written in the task line: "ben-3"
	Full   string   // short tag and author: "ben-3.a5bf"; what events write
	Line   LogLine  // the line that made it
	For    string   // name as written when it was made; "" for anyone
	Text   string   // what is to be done
	Takers []string // who says they are doing it
	Done   bool
	Dones  int // done lines so far; a reopen records it
	DoneBy string
	Note   string // what the latest done line said after the tag

	author string // id
	index  int    // the task line's place in its author's log
	doneAt string // time of the latest done, for the finished list
}

// Owner is who the task is with now: whoever took it, else whom it was for,
// else "anyone".
func (t Task) Owner() string {
	if len(t.Takers) > 0 {
		return strings.Join(t.Takers, " and ")
	}
	if t.For != "" {
		return t.For
	}
	return "anyone"
}

// String is the task as status and the list show it.
func (t Task) String() string {
	return fmt.Sprintf("%s %s [%s] for %s: %s", t.Tag, t.Line.Time, t.Line.Who, t.Owner(), t.Text)
}

// readTasks returns every task in the room, oldest first. A task line counts
// only in the log of the person whose name starts its tag, so nobody can
// define another person's task by logging a line that looks like one.
func readTasks(logs map[string][]LogLine) []Task {
	var all []*Task
	byFull := map[string]*Task{}
	byShort := map[string][]*Task{}
	for _, id := range sortedIDs(logs) {
		for i, l := range logs[id] {
			m := taskRE.FindStringSubmatch(l.Text)
			if m == nil {
				continue
			}
			short := shortOf(canon(m[1]))
			full := short + "." + shortTag(id)
			if nameOf(short) != plainOf(id) || byFull[full] != nil {
				continue // someone else's tag, or this person's tag twice: the first stands
			}
			t := &Task{Tag: short, Short: short, Full: full, Line: l, For: strings.TrimSpace(m[2]), Text: m[3], author: id, index: i}
			byFull[full] = t
			byShort[short] = append(byShort[short], t)
			all = append(all, t)
		}
	}
	for _, ts := range byShort {
		if len(ts) > 1 {
			for _, t := range ts {
				t.Tag = t.Full
			}
		}
	}
	find := func(tag string) []*Task {
		if t := byFull[tag]; t != nil {
			return []*Task{t}
		}
		if !strings.Contains(tag, ".") {
			return byShort[tag] // written by hand; the short tag is all there is
		}
		return nil
	}

	reopened := map[*Task]int{}
	for _, id := range sortedIDs(logs) {
		who := nameIn(logs, id)
		taking := map[*Task]bool{} // this person's latest word on each task
		var order []*Task
		for _, l := range logs[id] {
			m := eventRE.FindStringSubmatch(l.Text)
			if m == nil {
				continue
			}
			note := strings.TrimSpace(strings.TrimPrefix(l.Text[len(m[0]):], ":"))
			for _, t := range find(canon(m[2])) {
				switch m[1] {
				case "take", "drop":
					if _, seen := taking[t]; !seen {
						order = append(order, t)
					}
					taking[t] = m[1] == "take"
				case "done":
					t.Dones++
					if l.Time >= t.doneAt { // for showing only
						t.DoneBy, t.Note, t.doneAt = who, note, l.Time
					}
				case "reopen":
					if r := reopenRE.FindStringSubmatch(note); r != nil {
						if n, err := strconv.Atoi(r[1]); err == nil && n > reopened[t] {
							reopened[t] = n
						}
					}
				}
			}
		}
		for _, t := range order {
			if taking[t] && !hasName(t.Takers, who) {
				t.Takers = append(t.Takers, who)
			}
		}
	}
	for _, t := range all {
		t.Done = t.Dones > reopened[t]
	}
	sort.SliceStable(all, func(a, b int) bool { return all[a].Line.Time < all[b].Line.Time })
	out := make([]Task, 0, len(all))
	for _, t := range all {
		out = append(out, *t)
	}
	return out
}

// doneTags is every tag a "done <tag>" line names, so done closes asks too.
func doneTags(logs map[string][]LogLine) map[string]bool {
	out := map[string]bool{}
	for _, lines := range logs {
		for _, l := range lines {
			if m := doneRE.FindStringSubmatch(l.Text); m != nil {
				out[canon(m[1])] = true
			}
		}
	}
	return out
}

// isFor reports whether a task is with the person called display (shown name)
// whose plain name is plain.
func isFor(t Task, display, plain string) bool {
	match := func(n string) bool {
		if strings.EqualFold(n, display) {
			return true
		}
		c := keys.CleanName(n)
		if c == "" || c == keys.FallbackName {
			return false // "member" is everyone whose name has no Latin letters
		}
		if c == plain || c == keys.CleanName(display) {
			return true
		}
		// "--to mei" for someone who joined as "Mei Chen"
		if f := strings.Fields(display); len(f) > 1 && c == keys.CleanName(f[0]) {
			return true
		}
		return false
	}
	if len(t.Takers) > 0 {
		for _, n := range t.Takers {
			if match(n) {
				return true
			}
		}
		return false
	}
	return t.For != "" && match(t.For)
}

// plainOf is the plain name in an id.
func plainOf(id string) string {
	if i := strings.LastIndexByte(id, '-'); i > 0 {
		return id[:i]
	}
	return id
}

// nextTag is the next free "name-N" for this plain name, counted over asks
// and tasks in every log, so two people with the same name share the counter
// once either has seen the other's.
func nextTag(logs map[string][]LogLine, name string) string {
	n := 1
	prefix := name + "-"
	for _, lines := range logs {
		for _, l := range lines {
			var tag string
			if m := askRE.FindStringSubmatch(l.Text); m != nil {
				tag = shortOf(canon(m[1]))
			} else if m := taskRE.FindStringSubmatch(l.Text); m != nil {
				tag = shortOf(canon(m[1]))
			}
			if strings.HasPrefix(tag, prefix) {
				if k, err := strconv.Atoi(strings.TrimPrefix(tag, prefix)); err == nil && k >= n {
					n = k + 1
				}
			}
		}
	}
	return fmt.Sprintf("%s%d", prefix, n)
}

// CleanFor makes a name safe to sit between "for " and ": " in a log line.
func CleanFor(s string) string {
	s = keys.DisplayName(strings.TrimPrefix(strings.TrimSpace(s), "@"))
	s = strings.Join(strings.Fields(strings.ReplaceAll(s, ":", " ")), " ")
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40])
	}
	return s
}

// AddTask appends a task to id's log and returns its tag. to is the name of
// the person it is for, or "" for anyone.
func AddTask(roomDir, id, name, who, to, text string, now time.Time) (string, error) {
	if CleanLine(text) == "" {
		return "", errors.New(`say what needs doing: room task "make the logo" --to Mei`)
	}
	logs := readLogs(roomDir)
	tag := nextTag(logs, name)
	line := "task " + tag
	if to = CleanFor(to); to != "" && !strings.EqualFold(to, "anyone") {
		line += " for " + to
	}
	return tag, AppendLog(roomDir, id, who, line+": "+text, now)
}

// KnownName reports whether anyone in the room goes by name, and the names
// there are, for a note when it does not match.
func KnownName(roomDir, name string) (bool, []string) {
	logs := readLogs(roomDir)
	var names []string
	for _, id := range sortedIDs(logs) {
		n := nameIn(logs, id)
		if isFor(Task{For: name}, n, plainOf(id)) {
			return true, nil
		}
		if !hasName(names, n) {
			names = append(names, n)
		}
	}
	return false, names
}

// IsDisplayName reports whether someone in the room shows as exactly name.
func IsDisplayName(roomDir, name string) bool {
	logs := readLogs(roomDir)
	for id := range logs {
		if strings.EqualFold(nameIn(logs, id), name) {
			return true
		}
	}
	return false
}

// FindTask returns the tasks this tag names (two only when two people wrote
// the same short tag), and whether the tag is an ask.
func FindTask(roomDir, tag string) ([]Task, bool) {
	tag = canon(tag)
	logs := readLogs(roomDir)
	var found []Task
	for _, t := range readTasks(logs) {
		if t.Full == tag || t.Short == tag || t.Tag == tag {
			found = append(found, t)
		}
	}
	if len(found) > 0 {
		return found, false
	}
	for _, lines := range logs {
		for _, l := range lines {
			if m := askRE.FindStringSubmatch(l.Text); m != nil && shortOf(canon(m[1])) == shortOf(tag) {
				return nil, true
			}
		}
	}
	return nil, false
}

var wholeTag = regexp.MustCompile(`^` + tagPat + `$`)

// NormalTag turns "ben-3", "#Ben-3" or "ben-3," into "ben-3", or "" if it is
// not a tag ("ben-3x", "<ben-3>").
func NormalTag(s string) string {
	s = strings.TrimRight(canon(s), ",.;:!?")
	if wholeTag.MatchString(s) {
		return s
	}
	return ""
}

// TaskList is every open task, the person's own first, then those finished
// recently. It moves no cursor. agent is " --agent ai" when an agent asked, so
// the commands it suggests are the ones that agent should run.
func TaskList(roomDir, myID, roomCmd, agent string) string {
	logs := readLogs(roomDir)
	me := nameIn(logs, myID)
	var mine, others, done []string
	tasks := readTasks(logs)
	finished := append([]Task{}, tasks...)
	sort.SliceStable(finished, func(a, b int) bool { return finished[a].doneAt < finished[b].doneAt })
	for _, t := range finished {
		if t.Done {
			s := fmt.Sprintf("%s done by %s: %s", t.Tag, t.DoneBy, clip(t.Text, 80))
			if t.Note != "" {
				s += " (" + clip(t.Note, 80) + ")"
			}
			done = append(done, s)
		}
	}
	for _, t := range tasks {
		switch {
		case t.Done:
		case isFor(t, me, plainOf(myID)):
			mine = append(mine, t.String())
		default:
			others = append(others, t.String())
		}
	}
	if len(mine)+len(others)+len(done) == 0 {
		return fmt.Sprintf("no tasks yet. Add one with: %s task \"what needs doing\" [--to <name>]\n", roomCmd)
	}
	var out []string
	add := func(title string, items []string) {
		if len(items) > 0 {
			out = append(out, title)
			for _, s := range items {
				out = append(out, "  "+s)
			}
		}
	}
	add(fmt.Sprintf("open tasks for %s:", me), mine)
	add("other open tasks:", others)
	if len(done) > 10 {
		done = done[len(done)-10:]
	}
	add("finished (latest):", done)
	if len(mine)+len(others) == 0 {
		out = append(out, "nothing is open.")
	}
	out = append(out, fmt.Sprintf("only when your person says: take one with %s take%s <tag>, give it back with %s drop%s <tag>, finish it with %s done%s <tag> \"where it is\".", roomCmd, agent, roomCmd, agent, roomCmd, agent))
	return strings.Join(out, "\n") + "\n"
}
