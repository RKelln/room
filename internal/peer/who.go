package peer

// who: a snapshot of the room as it stands right now, for a person or an
// agent asking "who is here, and what did each of them last do?".
//
// status answers the other question ("what changed since I last looked") and
// moves a cursor. who moves nothing and answers a question that has no
// cursor: it reads the room folder as it is.
//
// Two honest limits, because this is easy to over-read:
//   - The last line in someone's log is the last thing their machine wrote.
//     It is not a heartbeat. A person whose line is hours old may well be
//     here.
//   - Whether a machine is online is only known in aggregate (live.json counts
//     connections). The daemon does not record which person each connection
//     belongs to, so this cannot say "amira is online".

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	whoMaxPeople = 20
	whoMaxText   = 100
)

// Who returns a snapshot: the header (are we connected), one line per person,
// and who owns what.
func Who(home, roomDir, myID, roomCmd string, now time.Time) (string, error) {
	if _, err := os.Stat(roomDir); err != nil {
		return "", fmt.Errorf("the shared folder is not there: %s", roomDir)
	}
	var out []string

	// Are teammates' changes arriving at all?
	var live Live
	lb, lerr := os.ReadFile(filepath.Join(home, "live.json"))
	running := lerr == nil && json.Unmarshal(lb, &live) == nil && now.Sub(live.Time) <= liveStale && ProcessAlive(live.PID)
	switch {
	case !running:
		out = append(out, fmt.Sprintf("room is not running on this machine, so this is the copy as it last synced. Start it with: %s run", roomCmd))
	case !live.Connected:
		out = append(out, fmt.Sprintf("room is running but not connected to the relay; this is the local copy. If it lasts, run: %s doctor", roomCmd))
	case live.Online == 0:
		out = append(out, "room: connected, no teammate machine online right now")
	default:
		out = append(out, "room: connected, "+computers(live.Online)+" online")
	}

	logs := readLogs(roomDir)
	if running && len(live.Progs) > 0 {
		out = append(out, versionNotes(live.Version, live.Progs, logs, roomCmd)...)
	}
	if len(logs) == 0 {
		out = append(out, "nobody has written a log line yet.")
		return strings.Join(out, "\n") + "\n", nil
	}

	// One line per person: their last log line. Newest first, so the people
	// most likely to be around are at the top.
	type person struct {
		id   string
		line LogLine
	}
	var people []person
	for id, lines := range logs {
		if len(lines) == 0 {
			continue
		}
		people = append(people, person{id: id, line: lines[len(lines)-1]})
	}
	sort.SliceStable(people, func(i, j int) bool {
		if people[i].line.Time != people[j].line.Time {
			return people[i].line.Time > people[j].line.Time
		}
		return people[i].line.Who < people[j].line.Who
	})
	if len(people) > whoMaxPeople {
		people = people[:whoMaxPeople]
	}

	same := twins(logs)
	out = append(out, "people (each one's last log line; not proof they are still here):")
	for _, p := range people {
		text := clip(p.line.Text, whoMaxText)
		name := p.line.Who
		if same[p.id] {
			name += " (key " + shortTag(p.id) + ")" // two people use this name
		}
		if p.id == myID {
			name += " (you)"
		}
		out = append(out, fmt.Sprintf("  %-16s %s  %s", name, p.line.Time, text))
	}

	if own := owners(logs); len(own) > 0 {
		var parts []string
		for _, f := range sortedFolders(own) {
			parts = append(parts, RoomPath(roomDir, f)+": "+strings.Join(own[f], " and "))
		}
		out = append(out, clip("owners: "+strings.Join(parts, "; "), 300))
	}

	open, mine := 0, 0
	for _, t := range readTasks(logs) {
		if !t.Done {
			open++
			if isFor(t, nameIn(logs, myID), plainOf(myID)) {
				mine++
			}
		}
	}
	if open > 0 {
		out = append(out, fmt.Sprintf("tasks: %d open, %d of them for you. The list: %s task", open, mine, roomCmd))
	}

	out = append(out, fmt.Sprintf("this is the room as it is. What changed since you last looked: %s status", roomCmd))
	return strings.Join(out, "\n") + "\n", nil
}
