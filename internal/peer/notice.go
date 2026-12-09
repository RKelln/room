package peer

// Notices are the lines room writes into my log when applying teammates'
// versions took something of mine out of the folder: a copy here that was not
// the team's (when catching up), or my version undone by a teammate who had
// it. A cleanup or a regenerated folder can touch many files at once, and each
// line goes to everyone, so they are written as one line per kind and author
// for each applied set. Genuine collisions (collision in files.go) stay one
// line per file: each needs its own merge.

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	noticeStale    = iota // my copy differed from the team's when catching up; theirs is in place
	noticeReverted        // a teammate who had mine brought back an earlier version
	noticeDeleted         // a teammate who had mine deleted it
)

// noticePaths is how many paths a summary line names.
const noticePaths = 3

type notice struct {
	kind int
	path string
	by   string // the teammate's name
	kept string // where mine is, under room/
	sha  string // my version's content (deletes: to tell a move from a delete)
	at   time.Time
}

func (p *Peer) note(n notice) {
	n.at = time.Now()
	p.notices = append(p.notices, n)
}

// noticeDelay is how long a delete notice waits before it is written. A
// teammate's move travels as a delete and an add, which may arrive in
// different sets; if the add turns up meanwhile, it was a move, not undoing.
func (p *Peer) noticeDelay() time.Duration { return 2 * p.cfg.AnnounceEvery }

// flushNotices writes what is due: everything but deletes at once, deletes
// once they have waited noticeDelay (all of them when force, on stop).
func (p *Peer) flushNotices(force bool) {
	if len(p.notices) == 0 || p.away && !force {
		return
	}
	now := time.Now()
	var due, keep []notice
	for _, n := range p.notices {
		switch {
		case n.kind != noticeDeleted || force || now.Sub(n.at) >= p.noticeDelay():
			if n.kind == noticeDeleted && p.movedElsewhere(n.path, n.sha) {
				continue
			}
			due = append(due, n)
		default:
			keep = append(keep, n)
		}
	}
	p.notices = keep
	type group struct {
		kind int
		by   string
	}
	groups := map[group][]notice{}
	var order []group
	for _, n := range due {
		g := group{n.kind, n.by}
		if n.kind == noticeStale {
			g.by = "" // the team's versions, whoever made each
		}
		if groups[g] == nil {
			order = append(order, g)
		}
		groups[g] = append(groups[g], n)
	}
	for _, g := range order {
		ns := groups[g]
		sort.Slice(ns, func(i, j int) bool { return ns[i].path < ns[j].path })
		text := noticeText(g.kind, ns)
		if err := AppendLog(p.cfg.RoomDir, p.id, p.cfg.Display, text, now); err != nil {
			p.log.Error("cannot log what happened to my files", "err", err.Error())
		}
		p.log.Info("logged", "text", text)
	}
}

// movedElsewhere reports whether content sha is now at a path other than path.
func (p *Peer) movedElsewhere(path, sha string) bool {
	for q, h := range p.files {
		if q != path && !h.v.Deleted && h.v.SHA == sha {
			return true
		}
	}
	for q, in := range p.incoming {
		if q != path && !in.v.Deleted && in.v.SHA == sha {
			return true
		}
	}
	return false
}

// noticeText is one log line for notices of one kind (and one author, except
// for stale copies). The line starts with "out of date: " or "undone: ",
// which is how status finds it. Out-of-date copies are not collisions: there
// is nothing to merge, so they must not be listed with them.
func noticeText(kind int, ns []notice) string {
	by := ns[0].by
	if len(ns) == 1 {
		n := ns[0]
		switch kind {
		case noticeStale:
			return fmt.Sprintf("out of date: room/%s: the copy here was not the team's when room caught up, so the team's version (by %s) is in place. The copy here is kept at room/%s", n.path, by, n.kept)
		case noticeReverted:
			return fmt.Sprintf("undone: room/%s: %s put back an earlier version over mine. Mine is kept at room/%s", n.path, by, n.kept)
		default:
			return fmt.Sprintf("undone: room/%s: %s deleted my file. Mine is kept at room/%s", n.path, by, n.kept)
		}
	}
	var paths []string
	for _, n := range ns[:min(len(ns), noticePaths)] {
		paths = append(paths, "room/"+n.path)
	}
	list := strings.Join(paths, ", ")
	if more := len(ns) - noticePaths; more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}
	switch kind {
	case noticeStale:
		return fmt.Sprintf("out of date: %d copies here were not the team's when room caught up (%s), so the team's versions are in place. The copies here are kept in room/history/", len(ns), list)
	case noticeReverted:
		return fmt.Sprintf("undone: %d of my files put back to earlier versions by %s (%s). Mine are kept in room/history/", len(ns), by, list)
	default:
		return fmt.Sprintf("undone: %d of my files deleted by %s (%s). Mine are kept in room/history/", len(ns), by, list)
	}
}
