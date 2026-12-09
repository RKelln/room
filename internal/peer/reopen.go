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
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RKelln/room/internal/keys"
	"github.com/RKelln/room/internal/wire"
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
	p.floor = addFloor(p.floor, p.files)
	p.floorSeen = map[string]string{}
	p.files = map[string]*head{}
	p.filesChanged()
	p.rejoining = true
	p.synced = false
	p.indexDone, p.rejoinOnline = false, 0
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

// ForgetFolder is for `join` on a folder without log/: what was remembered
// about the folder no longer holds, so the saved heads go. If this computer
// has been in the room before (it holds a manifest for it), what is in the
// folder may be an old copy, so the saved state says so and room holds it
// back until it has caught up, as New does when it finds log/ missing.
// It reports whether that hold was set.
func ForgetFolder(home, code, roomDir string) (rejoin bool, err error) {
	path := filepath.Join(home, "state.json")
	room, err := keys.DeriveRoom(code)
	if err != nil {
		return false, err
	}
	if !knowsRoom(home, room) {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		return false, nil
	}
	b, err := json.Marshal(stateFile{Room: room.ID, Dir: roomDir, Rejoin: true, Floor: readFloor(home, room.ID)})
	if err != nil {
		return false, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return false, err
	}
	return true, os.Rename(tmp, path)
}

// knowsRoom reports whether home holds a verified manifest for room: this
// computer has been in it.
func knowsRoom(home string, room *keys.Room) bool {
	entries, _ := os.ReadDir(filepath.Join(home, "manifests"))
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(home, "manifests", e.Name()))
		if err != nil {
			continue
		}
		var env wire.Envelope
		if json.Unmarshal(b, &env) != nil {
			continue
		}
		if _, id, err := wire.VerifyManifest(env, room.ID); err == nil && id+".json" == e.Name() {
			return true
		}
	}
	return false
}

// addFloor adds heads to floor, keeping the newer version of each path.
func addFloor(floor, heads map[string]*head) map[string]*head {
	if floor == nil {
		floor = map[string]*head{}
	}
	for path, h := range heads {
		if f := floor[path]; f == nil || newer(h.v, h.author, f.v, f.author) {
			floor[path] = &head{Env: h.Env, v: h.v, author: h.author}
		}
	}
	return floor
}

// verifiedHeads keeps the heads whose signed version checks out for room.
func verifiedHeads(hs map[string]*head, roomID string) map[string]*head {
	out := map[string]*head{}
	for path, h := range hs {
		if h == nil {
			continue
		}
		if v, id, err := wire.VerifyFileVer(h.Env, roomID); err == nil && v.Path == path {
			out[path] = &head{Env: h.Env, v: v, author: id}
		}
	}
	return out
}

// readFloor is the floor for a folder starting over: the heads in the saved
// state, with the floor it carried if it was still rejoining, before the
// state is forgotten.
func readFloor(home, roomID string) map[string]*head {
	b, err := os.ReadFile(filepath.Join(home, "state.json"))
	if err != nil {
		return nil
	}
	var st stateFile
	if json.Unmarshal(b, &st) != nil || st.Room != roomID {
		return nil
	}
	var floor map[string]*head
	if st.Rejoin {
		floor = verifiedHeads(st.Floor, roomID)
	}
	return addFloor(floor, verifiedHeads(st.Files, roomID))
}

// floorMet reports whether every version this computer held before the
// folder went away, or a newer one, is applied here again.
func (p *Peer) floorMet() bool {
	for path, f := range p.floor {
		h := p.files[path]
		if h == nil || newer(f.v, f.author, h.v, h.author) {
			return false
		}
	}
	return true
}

// restoreFloor takes back, as heads, the versions this computer held before
// the folder went away whose content is on disk unchanged (or, for a
// delete, still absent). Such a file is not an old copy: it is what this
// computer last knew, and it may be a version of mine no teammate has yet.
// Only files that differ wait for the team; a teammate's version that comes
// in is then applied over the restored head as any other. Run before each
// scan and apply while rejoining; a file is hashed again only when its size
// or time changed.
func (p *Peer) restoreFloor() {
	changed := false
	for path, f := range p.floor {
		if h := p.files[path]; h != nil && !newer(f.v, f.author, h.v, h.author) {
			continue // already as new
		}
		fi, err := p.root.Lstat(path)
		if f.v.Deleted {
			if errors.Is(err, fs.ErrNotExist) && p.files[path] == nil {
				p.setHead(f.Env, f.v, f.author)
				changed = true
			}
			continue
		}
		if err != nil || !fi.Mode().IsRegular() || fi.Size() != f.v.Size {
			continue
		}
		key := fmt.Sprintf("%d %d", fi.Size(), fi.ModTime().UnixNano())
		if p.floorSeen[path] == key {
			continue
		}
		sha, err := p.hashFile(path)
		if err != nil {
			continue
		}
		if sha != f.v.SHA {
			p.floorSeen[path] = key
			continue
		}
		p.setHead(f.Env, f.v, f.author)
		changed = true
	}
	if changed {
		p.filesChanged()
	}
}
