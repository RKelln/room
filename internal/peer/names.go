package peer

import (
	"strings"
)

// A person's name as they typed it lives in their log lines: the id (and the
// log's file name) carries only the plain form. So no message and no signature
// changes for it, and a teammate who has not written yet shows by id name.

// nameIn is how an author's name reads: from their latest log line, else the
// plain name in the id.
func nameIn(logs map[string][]LogLine, id string) string {
	if lines := logs[id]; len(lines) > 0 {
		if n, _, _ := strings.Cut(lines[len(lines)-1].Who, "/"); n != "" {
			return n
		}
	}
	if i := strings.LastIndexByte(id, '-'); i > 0 {
		return id[:i]
	}
	return id
}

// twins returns the ids whose name another id also uses, so they can be told
// apart where it matters.
func twins(logs map[string][]LogLine) map[string]bool {
	byName := map[string][]string{}
	for id := range logs {
		n := strings.ToLower(nameIn(logs, id))
		byName[n] = append(byName[n], id)
	}
	out := map[string]bool{}
	for _, ids := range byName {
		if len(ids) > 1 {
			for _, id := range ids {
				out[id] = true
			}
		}
	}
	return out
}

// shortTag is the first four characters of an id's key tag.
func shortTag(id string) string {
	t := id[strings.LastIndexByte(id, '-')+1:]
	return t[:min(len(t), 4)]
}

// Teammates lists the names of everyone else who has written in this room,
// and whether one of them uses my name.
func Teammates(roomDir, myID, myName string) (names []string, sameName bool) {
	logs := readLogs(roomDir)
	seen := map[string]bool{}
	for _, id := range sortedIDs(logs) {
		if id == myID {
			continue
		}
		n := nameIn(logs, id)
		if strings.EqualFold(n, myName) {
			sameName = true
		}
		if !seen[strings.ToLower(n)] {
			seen[strings.ToLower(n)] = true
			names = append(names, n)
		}
	}
	return names, sameName
}

// HasLog reports whether this id has written any line in the room folder.
func HasLog(roomDir, id string) bool { return len(readLogs(roomDir)[id]) > 0 }
