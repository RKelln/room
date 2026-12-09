package peer

// The room folder is held open (os.Root) for as long as room runs. If the
// folder is deleted and made again at the same path (a `git switch` that
// removes and restores it, a restore from backup), the held handle still
// points at the deleted folder, and every read and write fails. Each scan
// that finds room/log missing through the held handle looks at the path, and
// opens the folder there instead when it is a different one.
//
// A folder that comes back, at the same path or as the same folder refilled,
// is likely an old copy: git restores what was last committed, a backup what
// was saved. So coming back is a fresh join (backFromAway): the team's
// versions win, and nothing here is shared until room has caught up.

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"time"
)

// LogMissing is the file error while room/log/ cannot be found.
const LogMissing = "room/log is missing, so the folder may have moved, been unmounted or been removed by a git switch. Nothing is being shared until it is back. If it is back and this does not clear within a minute, run: room run"

// reopenIfReplaced opens the folder at cfg.RoomDir when the one held has lost
// its log/ and the path now names a different folder, and reports whether it
// did. The new folder is taken only once it has a log/ folder and is not
// marked as another room's; until then the scan keeps reporting the folder as
// missing, and nothing is shared or deleted. A folder whose identity merely
// looks different (some network and FUSE filesystems give no stable inode)
// is never reopened while the held handle still sees log/.
func (p *Peer) reopenIfReplaced() bool {
	if fi, err := p.root.Stat("log"); err == nil && fi.IsDir() {
		return false
	}
	now, err := os.Stat(p.cfg.RoomDir)
	if err != nil || !now.IsDir() {
		return false
	}
	if held, err := p.root.Stat("."); err == nil && os.SameFile(held, now) {
		return false // the same folder, emptied: backFromAway handles its return
	}
	root, err := os.OpenRoot(p.cfg.RoomDir)
	if err != nil {
		return false
	}
	if fi, err := root.Stat("log"); err != nil || !fi.IsDir() {
		root.Close()
		return false
	}
	if b, err := root.ReadFile(folderMark); err == nil && strings.TrimSpace(string(b)) != p.room.ID {
		root.Close() // another room's folder: never carry this room into it
		return false
	}
	for _, d := range []string{"history", "history/log"} {
		if err := root.Mkdir(d, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			root.Close()
			return false
		}
	}
	old := p.root
	p.root = root
	old.Close()
	p.markFolder()
	p.log.Info("room folder is back", "dir", p.cfg.RoomDir)
	return true
}

// backFromAway starts over as a fresh join when room/ comes back: from what
// is on disk nobody can tell an old copy from new work, and an old copy
// shared as edits would undo the team's work and delete their new files.
//
// The heads are dropped, as when room starts on a folder without log/ (New):
//   - every file the team has arrives again: one that matches is kept as it
//     is, one that differs goes to room/history/ with a collision line and
//     the team's version takes its place (apply, while not synced);
//   - a file the team deleted arrives as a delete, so a copy here goes to
//     history and is not brought back to life;
//   - nothing is shared until room has caught up with a teammate, and with no
//     heads there is nothing it could share as deleted;
//   - after that, a file only this copy has is shared as new.
//
// My own log is the same: scanOwn will not sign one shorter than, or
// different from, what I last shared, and gets mine back from a teammate.
func (p *Peer) backFromAway() {
	p.files = map[string]*head{}
	p.filesChanged()
	p.rejoining = true
	p.synced = false
	p.indexDone = false
	p.askedIdx = map[uint64]time.Time{}
	p.sessionStart = time.Now()
	p.candHash = map[string]candidate{}
	p.lastCands = ""
	p.ownSize, p.ownMod = 0, time.Time{}
	p.log.Info("room folder is back; catching up with the team before sharing anything from it")
}

// othersKnown reports whether anyone but me has been in this room.
func (p *Peer) othersKnown() bool {
	for id := range p.man {
		if id != p.id {
			return true
		}
	}
	return false
}
