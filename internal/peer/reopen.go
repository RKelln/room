package peer

// The room folder is held open (os.Root) for as long as room runs. If the
// folder is deleted and made again at the same path (a `git switch` that
// removes and restores it, a restore from backup), the held handle still
// points at the deleted folder, and every read and write fails. Each scan
// compares the held folder with what is at the path now and, when they
// differ, opens the one at the path instead.

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"time"
)

// LogMissing is the file error while room/log/ cannot be found.
const LogMissing = "room/log is missing, so the folder may have moved, been unmounted or been removed by a git switch. Nothing is being shared until it is back; room picks it up again on its own."

// reopenIfReplaced opens the folder at cfg.RoomDir when it is no longer the
// one held, and reports whether it did. The new folder is taken only once it
// has a log/ folder and is not marked as another room's; until then the scan
// keeps reporting the folder as missing, and nothing is shared or deleted.
func (p *Peer) reopenIfReplaced() bool {
	now, err := os.Stat(p.cfg.RoomDir)
	if err != nil || !now.IsDir() {
		return false
	}
	if held, err := p.root.Stat("."); err == nil && os.SameFile(held, now) {
		return false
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
	// What was cached about the old folder's files says nothing about these.
	// The heads stay: a file that came back as it was matches its head's hash
	// and is not shared again; one that differs is an ordinary edit.
	p.candHash = map[string]candidate{}
	p.lastCands = ""
	p.ownSize, p.ownMod = 0, time.Time{}
	p.markFolder()
	p.log.Info("room folder is back; sharing again", "dir", p.cfg.RoomDir)
	return true
}
