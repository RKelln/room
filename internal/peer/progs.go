package peer

// Everyone in a room should run the same program. The protocol number is the
// hard gate (a different one cannot talk at all); a different program version
// can still talk, so it is only a warning, naming who should update.

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// semver parses "1.2.3" (a leading "v" and anything after "-" or "+" are
// ignored). ok is false for anything else, such as "dev" or "".
func semver(s string) (v [3]int, ok bool) {
	s = strings.TrimPrefix(s, "v")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func older(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// versionNotes compares this machine's program with each teammate's and
// returns at most two lines: one if this machine is behind, one naming who
// is. Nothing when a version is unknown (old teammates do not say theirs).
func versionNotes(mine string, progs map[string]string, logs map[string][]LogLine, roomCmd string) []string {
	me, ok := semver(mine)
	if !ok {
		return nil
	}
	same := twins(logs)
	name := func(id string) string {
		if same[id] {
			return nameIn(logs, id) + " (key " + shortTag(id) + ")"
		}
		return nameIn(logs, id)
	}
	var newest string
	var nv [3]int
	var behind []string
	ids := make([]string, 0, len(progs))
	for id := range progs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		v, ok := semver(progs[id])
		if !ok {
			continue
		}
		switch {
		case older(me, v) && (newest == "" || older(nv, v)):
			newest, nv = id, v
		case older(v, me):
			behind = append(behind, fmt.Sprintf("%s (%s)", name(id), CleanLine(progs[id])))
		}
	}
	var out []string
	if newest != "" {
		out = append(out, fmt.Sprintf("this computer runs room %s, but %s runs %s. Your person should run the install line again (settings and files stay), then: %s doctor", mine, name(newest), CleanLine(progs[newest]), roomCmd))
	}
	if len(behind) > 0 {
		more := ""
		if len(behind) > 3 {
			more = fmt.Sprintf(" and %d more", len(behind)-3)
			behind = behind[:3]
		}
		out = append(out, fmt.Sprintf("older room than this computer's %s: %s%s. Tell them to run the install line again (settings and files stay).", mine, strings.Join(behind, ", "), more))
	}
	return out
}

// VersionNotes is versionNotes for what the running process last reported.
func VersionNotes(roomDir string, l Live, roomCmd string) []string {
	if len(l.Progs) == 0 {
		return nil
	}
	return versionNotes(l.Version, l.Progs, readLogs(roomDir), roomCmd)
}
