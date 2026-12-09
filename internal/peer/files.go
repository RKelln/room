package peer

// Shared files: every file in room/ (outside log/ and history/) is a signed
// version. Peers repeat a hash of the versions they hold; a peer that differs
// is asked for its index, then for the versions it is newer on, then for the
// bytes. Nothing here is relied on to arrive: the next round heals it.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/RKelln/room/internal/keys"
	"github.com/RKelln/room/internal/safepath"
	"github.com/RKelln/room/internal/wire"
)

const (
	maxFetches     = 3
	maxJobBytes    = 128 << 20 // memory held by blobs being sent
	historyPerFile = 20
	historyTotal   = 200 << 20
	massDeleteMin  = 10
	emptySHA       = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// head is the version of a path this machine has applied, with a stat cache
// of the disk file that matches it. Every head in Peer.files is on disk (or,
// for a delete, absent from disk) as of when it was applied or published.
type head struct {
	Env  wire.Envelope `json:"env"`
	Size int64         `json:"size"` // disk size when it last matched
	Mod  int64         `json:"mod"`  // disk mtime (unix ns) when it last matched; 0 = unknown

	v      wire.FileVer
	author string
}

// incoming is a newer verified version waiting to be fetched and applied.
type incoming struct {
	env     wire.Envelope
	v       wire.FileVer
	author  string
	srcs    []uint64 // connections known to hold it
	tries   int
	ready   bool // content is in staging (or there is none: a delete or empty file)
	readyAt time.Time
}

type fetch struct {
	path, sha string
	src       uint64
	size, got int64
	f         *os.File
	h         hash.Hash
	since     time.Time
}

type sendJob struct {
	dst       uint64
	path, sha string
	data      []byte
	off       int
}

type stateFile struct {
	Room  string           `json:"room"`
	Dir   string           `json:"dir"`
	Files map[string]*head `json:"files"`
	// Rejoin: the folder came back (backFromAway) and room had not caught up
	// with the team yet, so a restart must not share what is in it either.
	// Floor: the versions held before it went away (Peer.floor), kept
	// only while that is so.
	Rejoin bool             `json:"rejoin,omitempty"`
	Floor  map[string]*head `json:"floor,omitempty"`
}

// newer reports whether version a (by author aid) beats b (by bid).
func newer(a wire.FileVer, aid string, b wire.FileVer, bid string) bool {
	if a.Seq != b.Seq {
		return a.Seq > b.Seq
	}
	return aid > bid
}

// ---- persistence ----

func (p *Peer) statePath() string { return filepath.Join(p.cfg.Home, "state.json") }

func (p *Peer) loadFiles() {
	p.files = map[string]*head{}
	defer p.filesChanged()
	b, err := os.ReadFile(p.statePath())
	if err != nil {
		return
	}
	var st stateFile
	if json.Unmarshal(b, &st) != nil || st.Room != p.room.ID {
		return
	}
	if st.Dir != p.cfg.RoomDir {
		// A different folder: what we knew about the old one says nothing
		// about this one. Start fresh and let the team bring us up to date.
		p.log.Info("room folder moved; syncing it from teammates", "was", st.Dir)
		return
	}
	for path, h := range st.Files {
		if h == nil {
			continue
		}
		v, id, err := wire.VerifyFileVer(h.Env, p.room.ID)
		if err != nil || v.Path != path {
			continue
		}
		h.v, h.author = v, id
		p.files[path] = h
	}
	p.rejoining = st.Rejoin
	if st.Rejoin {
		p.floor = verifiedHeads(st.Floor, p.room.ID)
	}
}

func (p *Peer) saveFiles() {
	if !p.saveDirty {
		return
	}
	p.saveDirty = false
	st := stateFile{Room: p.room.ID, Dir: p.cfg.RoomDir, Files: p.files}
	if p.rejoining && !p.synced {
		st.Rejoin, st.Floor = true, p.floor
	}
	b, err := json.Marshal(st)
	if err != nil {
		return
	}
	tmp := p.statePath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		p.log.Error("cannot save state", "err", err.Error())
		return
	}
	if err := os.Rename(tmp, p.statePath()); err != nil {
		p.log.Error("cannot save state", "err", err.Error())
	}
}

// filesChanged recomputes what depends on the set of heads.
func (p *Peer) filesChanged() {
	p.saveDirty = true
	p.fold = map[string]string{}
	paths := make([]string, 0, len(p.files))
	for path, h := range p.files {
		paths = append(paths, path)
		if !h.v.Deleted {
			p.fold[safepath.Fold(path)] = path
		}
	}
	sort.Strings(paths)
	s := sha256.New()
	for _, path := range paths {
		h := p.files[path]
		fmt.Fprintf(s, "%s\x00%d\x00%s\x00%s\n", path, h.v.Seq, h.author, h.v.SHA)
	}
	p.stateHash = hex.EncodeToString(s.Sum(nil))[:32]
}

// ---- local changes ----

type candidate struct {
	path    string
	sha     string
	size    int64
	mod     int64
	exec    bool
	deleted bool
}

func (c candidate) sig() string {
	if c.deleted {
		return c.path + " -"
	}
	return fmt.Sprintf("%s %s %v", c.path, c.sha, c.exec)
}

func (p *Peer) hashFile(path string) (string, error) {
	f, err := p.root.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, io.LimitReader(f, wire.MaxFile+1)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func isIgnoreFile(path string) bool {
	b := pathpkg.Base(path)
	return b == ".gitignore" || b == ".roomignore"
}

// waitingIn counts teammates' versions still to be put in place that can
// still arrive: ready ones, and ones a teammate heard lately holds. One
// offered by a teammate who has since left does not hold the rejoin.
func (p *Peer) waitingIn() int {
	n := 0
	for _, in := range p.incoming {
		if in.ready {
			n++
			continue
		}
		for _, s := range in.srcs {
			if time.Since(p.heard[s]) < 3*p.cfg.AnnounceEvery {
				n++
				break
			}
		}
	}
	return n
}

// canPublish holds back local changes until this process has seen the
// team's state, so a stale copy of the folder cannot overwrite newer work.
// After a fresh start the hold ends on its own, so the first to join can
// share; a folder that came back (rejoining) waits for a teammate, unless
// nobody else has ever been in the room.
func (p *Peer) canPublish() bool {
	if p.synced {
		if p.rejoining {
			p.rejoining, p.floor = false, nil
			p.saveDirty = true
		}
		return true
	}
	if p.rejoining && p.othersKnown() {
		// Sharing an old copy is what this hold is for. It ends once every
		// version this computer had before the folder went away, or a newer
		// one, has come back from a teammate (floorMet), and the team's state
		// matched ours (synced, onHave) or a teammate's index has been read
		// and everything it offered has arrived, or was refused. A newcomer
		// or a teammate whose folder also came back cannot end it alone.
		if p.indexDone && p.waitingIn() == 0 && time.Since(p.indexAt) >= p.cfg.AnnounceEvery && p.floorMet() {
			p.synced, p.saveDirty = true, true
			p.log.Info("caught up with the team", "why", "index read")
			return true
		}
		// Nobody online has what this computer had: maybe the whole team
		// lost it, maybe the ones who have it are away. Once teammates have
		// been online for rejoinWait in all, and one is online now, share
		// this copy rather than hold it forever. With nobody online the
		// clock stops: a newcomer heard once does not end it. Not while a
		// teammate's version is still waiting to be put in place (a file
		// open in another program): status names it, and the hold stays.
		if p.waitingIn() == 0 && p.teammateOnline() && p.rejoinOnline >= p.rejoinWait() {
			p.synced, p.saveDirty = true, true
			p.log.Warn("publishing local changes", "why", "no teammate online has had what this computer had for "+p.rejoinWait().String())
			return true
		}
		return false
	}
	wait := 3 * p.cfg.AnnounceEvery
	if p.peerSeen {
		wait *= 2
	}
	if time.Since(p.sessionStart) > wait {
		p.synced = true
		p.log.Info("publishing local changes", "why", "hold expired")
	}
	return p.synced
}

const (
	neverShared   = "never shared"
	ignoredByRule = "matches a rule in .gitignore or .roomignore"
)

// composed returns path in the composed Unicode form every machine uses, when
// this filesystem treats the two forms as the same file (macOS does, and some
// of its programs write accented names the other way). Elsewhere the path is
// returned as it is, and the scan reports it as not shared.
func (p *Peer) composed(path string) string {
	c := norm.NFC.String(path)
	if c == path {
		return path
	}
	a, err1 := p.root.Lstat(c)
	b, err2 := p.root.Lstat(path)
	if err1 != nil || err2 != nil || !os.SameFile(a, b) {
		return path
	}
	return c
}

// scanFiles looks for local changes and returns newly signed versions.
func (p *Peer) scanFiles() []wire.Envelope {
	reopened := p.reopenIfReplaced()
	if fi, err := p.root.Stat("log"); err != nil || !fi.IsDir() {
		p.away = true
		p.setFileError(LogMissing)
		return nil
	}
	if reopened || p.away {
		p.backFromAway()
	}
	p.away = false
	p.tickOnline()
	if p.rejoining && !p.synced {
		p.restoreFloor()
	}
	if p.rejoining {
		p.canPublish() // the hold can end with nothing waiting to be shared
	}
	type found struct {
		path string
		info fs.FileInfo
	}
	var disk []found
	ignoreFiles := map[string][]byte{}
	skipped := map[string]string{}
	seen := map[string]bool{} // every regular-file path present, shared or not

	fs.WalkDir(p.root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if path == "." {
			return err
		}
		if err != nil {
			skipped[path] = "cannot be read"
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		top := !strings.Contains(path, "/")
		if d.IsDir() {
			if top && (strings.EqualFold(path, "log") || strings.EqualFold(path, "history")) {
				return fs.SkipDir
			}
			if safepath.Builtin(path) {
				skipped[path+"/"] = neverShared
				return fs.SkipDir
			}
			if err := safepath.Check(p.composed(path)); err != nil {
				skipped[path+"/"] = err.Error()
				return fs.SkipDir
			}
			return nil
		}
		if top && strings.EqualFold(path, "README.md") {
			return nil
		}
		if !d.Type().IsRegular() {
			seen[path] = true
			if d.Type()&fs.ModeSymlink != 0 {
				skipped[path] = "a symbolic link; links are never shared"
			} else {
				skipped[path] = "not a regular file"
			}
			return nil
		}
		path = p.composed(path)
		seen[path] = true
		if safepath.Builtin(path) {
			if !strings.HasPrefix(pathpkg.Base(path), ".room-") { // our own temp files
				skipped[path] = neverShared
			}
			return nil
		}
		if err := safepath.Check(path); err != nil {
			skipped[path] = err.Error()
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if isIgnoreFile(path) && info.Size() <= 64<<10 {
			if b, err := p.root.ReadFile(path); err == nil {
				ignoreFiles[path] = b
			}
		}
		disk = append(disk, found{path, info})
		return nil
	})
	p.ignore = safepath.NewIgnore(ignoreFiles)

	var cands []candidate
	folds := map[string]string{}
	for _, f := range disk {
		path, info := f.path, f.info
		if p.ignore.Ignored(path) {
			skipped[path] = ignoredByRule
			continue
		}
		key := safepath.Fold(path)
		if other, ok := folds[key]; ok {
			skipped[path] = "differs only in capitals or accents from " + other
			continue
		}
		folds[key] = path
		if other, ok := p.fold[key]; ok && other != path {
			skipped[path] = "differs only in capitals or accents from " + other
			continue
		}
		if info.Size() > wire.MaxFile {
			skipped[path] = fmt.Sprintf("%s: over the %d MB limit", wire.EQuota, wire.MaxFile>>20)
			continue
		}
		mod := info.ModTime().UnixNano()
		h := p.files[path]
		exec := info.Mode()&0o111 != 0
		if runtime.GOOS == "windows" {
			exec = h != nil && h.v.Exec // Windows has no exec bit; keep what the team set
		}
		if h != nil && !h.v.Deleted && h.Mod == mod && h.Size == info.Size() && h.v.Exec == exec {
			continue
		}
		var sha string
		if c, ok := p.candHash[path]; ok && c.mod == mod && c.size == info.Size() {
			sha = c.sha
		} else {
			var err error
			if sha, err = p.hashFile(path); err != nil {
				continue // vanished or locked; next scan
			}
			p.candHash[path] = candidate{sha: sha, size: info.Size(), mod: mod}
		}
		if h != nil && !h.v.Deleted && h.v.SHA == sha && h.v.Exec == exec {
			h.Size, h.Mod = info.Size(), mod
			p.saveDirty = true
			delete(p.candHash, path)
			continue
		}
		cands = append(cands, candidate{path: path, sha: sha, size: info.Size(), mod: mod, exec: exec})
	}

	live := 0
	var dels []candidate
	for path, h := range p.files {
		if h.v.Deleted {
			continue
		}
		live++
		if seen[path] || p.ignore.Ignored(path) || underSkipped(path, skipped) {
			// A rule added later must not delete teammates' copies; neither
			// may a file, or a folder, that is merely unreadable or replaced by a link.
			continue
		}
		dels = append(dels, candidate{path: path, deleted: true})
	}
	p.setSkipped(skipped)

	if len(dels) > massDeleteMin && len(dels)*2 > live {
		p.setFileError(fmt.Sprintf("%d of %d shared files vanished at once, so nothing is being shared until that is sorted out. If you meant to delete them, delete fewer at a time.", len(dels), live))
		p.lastCands = ""
		return nil
	}
	p.setFileError("")

	cands = append(cands, dels...)
	if len(cands) == 0 {
		p.lastCands = ""
		return nil
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].path < cands[j].path })
	sigs := make([]string, len(cands))
	for i, c := range cands {
		sigs[i] = c.sig()
	}
	sig := strings.Join(sigs, "\n")
	if sig != p.lastCands {
		p.lastCands = sig // wait for one quiet scan, so a set of edits travels together
		return nil
	}
	if !p.canPublish() {
		return nil
	}
	p.lastCands = ""

	count, total := p.liveTotals()
	var out []wire.Envelope
	for _, c := range cands {
		h := p.files[c.path]
		if !c.deleted {
			var old int64
			if h != nil && !h.v.Deleted {
				old = h.v.Size
			} else {
				count++
			}
			if count > wire.MaxFiles || total-old+c.size > wire.MaxRoomBytes {
				p.log.Warn("not shared: the room is full", "code", wire.EQuota, "path", c.path)
				if h == nil || h.v.Deleted {
					count--
				}
				continue
			}
			total += c.size - old
		}
		env, err := p.publish(c)
		if err != nil {
			p.log.Error("cannot sign", "path", c.path, "err", err.Error())
			continue
		}
		out = append(out, env)
		delete(p.candHash, c.path)
	}
	if len(out) > 0 {
		p.filesChanged()
		p.log.Info("shared a change set", "files", len(out))
	}
	return out
}

// underSkipped reports whether a folder above path was skipped by the scan,
// so its files were not seen and must not be taken as deleted.
func underSkipped(path string, skipped map[string]string) bool {
	for dir := pathpkg.Dir(path); dir != "."; dir = pathpkg.Dir(dir) {
		if _, ok := skipped[dir]; ok {
			return true
		}
		if _, ok := skipped[dir+"/"]; ok {
			return true
		}
	}
	return false
}

func (p *Peer) liveTotals() (int, int64) {
	var n int
	var b int64
	for _, h := range p.files {
		if !h.v.Deleted {
			n++
			b += h.v.Size
		}
	}
	return n, b
}

// publish signs c as the new head of its path. The caller calls filesChanged.
func (p *Peer) publish(c candidate) (wire.Envelope, error) {
	prev := p.files[c.path]
	seq := time.Now().UnixMilli()
	var anc []string
	if prev != nil {
		seq = max(seq, prev.v.Seq+1)
		if !prev.v.Deleted {
			anc = append(anc, prev.v.SHA)
		}
		anc = append(anc, prev.v.Anc...)
		anc = compactAnc(anc)
	}
	v := wire.FileVer{V: wire.Version, Room: p.room.ID, Name: p.dev.Name, Path: c.path, Seq: seq, Anc: anc}
	if c.deleted {
		v.Deleted = true
	} else {
		v.SHA, v.Size, v.Exec = c.sha, c.size, c.exec
	}
	env, err := wire.SignFileVer(p.dev, v)
	if err != nil {
		return env, err
	}
	v.K = "file"
	p.files[c.path] = &head{Env: env, Size: c.size, Mod: c.mod, v: v, author: p.id}
	p.log.Debug("published", "path", c.path, "seq", seq, "deleted", c.deleted)
	return env, nil
}

func compactAnc(a []string) []string {
	var out []string
	for _, s := range a {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
		if len(out) == wire.MaxAnc {
			break
		}
	}
	return out
}

// ---- protocol ----

// sendVers sends envelopes to dst in pages that fit a frame.
func (p *Peer) sendVers(send func(wire.Msg), envs []wire.Envelope) {
	var page []wire.Envelope
	n := 0
	for _, env := range envs {
		sz := len(env.Payload)*4/3 + 200
		if n+sz > wire.PageBudget && len(page) > 0 {
			send(wire.Msg{T: "ver", Vers: page})
			page, n = nil, 0
		}
		page = append(page, env)
		n += sz
	}
	if len(page) > 0 {
		send(wire.Msg{T: "ver", Vers: page})
	}
}

func (p *Peer) onWantIndex(src uint64) {
	if t, ok := p.servedIdx[src]; ok && time.Since(t) < p.cfg.IndexEvery/2 {
		return // asked too often; they will ask again
	}
	p.servedIdx[src] = time.Now()
	paths := make([]string, 0, len(p.files))
	for path := range p.files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	var page []wire.IndexEntry
	n := 0
	for _, path := range paths {
		h := p.files[path]
		sz := len(path) + 64
		if n+sz > wire.PageBudget && len(page) > 0 {
			p.sendTo(src, wire.Msg{T: "index", Index: page})
			page, n = nil, 0
		}
		page = append(page, wire.IndexEntry{P: path, S: h.v.Seq, A: h.author})
		n += sz
	}
	p.sendTo(src, wire.Msg{T: "index", Index: page, Last: true})
}

func (p *Peer) onIndex(src uint64, m wire.Msg) {
	var want []string
	n := 0
	for _, e := range m.Index {
		if err := safepath.Check(e.P); err != nil {
			p.refused(&wire.Refused{Code: wire.EPath, Why: fmt.Sprintf("index names %q: %v", e.P, err)}, src)
			continue
		}
		if !keys.ValidID(e.A) {
			p.refused(&wire.Refused{Code: wire.EPath, Why: "index names an author id that is not allowed"}, src)
			continue
		}
		ev := wire.FileVer{Seq: e.S}
		if in := p.incoming[e.P]; in != nil {
			if in.v.Seq == e.S && in.author == e.A {
				if !slices.Contains(in.srcs, src) {
					in.srcs = append(in.srcs, src)
				}
				continue
			}
			if !newer(ev, e.A, in.v, in.author) {
				continue
			}
		}
		if h := p.files[e.P]; h != nil && !newer(ev, e.A, h.v, h.author) {
			continue
		}
		if n+len(e.P)+8 > wire.PageBudget {
			p.sendTo(src, wire.Msg{T: "want-ver", Paths: want})
			want, n = nil, 0
		}
		want = append(want, e.P)
		n += len(e.P) + 8
	}
	if len(want) > 0 {
		p.sendTo(src, wire.Msg{T: "want-ver", Paths: want})
	}
	if len(m.Index) > 0 {
		p.indexAt = time.Now() // wanted versions are on their way: canPublish waits a round for them
	}
	if m.Last {
		p.indexDone, p.indexAt = true, time.Now()
	}
}

func (p *Peer) onWantVer(src uint64, m wire.Msg) {
	var envs []wire.Envelope
	for _, path := range m.Paths {
		if h := p.files[path]; h != nil { // a map lookup: an invalid path simply is not there
			envs = append(envs, h.Env)
		}
	}
	p.sendVers(func(msg wire.Msg) { p.sendTo(src, msg) }, envs)
}

func (p *Peer) onVer(src uint64, m wire.Msg) {
	count, total := p.liveTotals()
	for _, in := range p.incoming {
		if !in.v.Deleted {
			total += in.v.Size
			if h := p.files[in.v.Path]; h == nil || h.v.Deleted {
				count++
			}
		}
	}
	for _, env := range m.Vers {
		v, id, err := wire.VerifyFileVer(env, p.room.ID)
		if err != nil {
			p.refused(err, src)
			continue
		}
		h := p.files[v.Path]
		if h != nil && !newer(v, id, h.v, h.author) {
			continue // older or the same: a peer that is behind
		}
		if in := p.incoming[v.Path]; in != nil {
			if in.v.Seq == v.Seq && in.author == id {
				if !slices.Contains(in.srcs, src) {
					in.srcs = append(in.srcs, src)
				}
				continue
			}
			if !newer(v, id, in.v, in.author) {
				continue
			}
			p.dropFetch(v.Path)
			if !in.v.Deleted {
				total -= in.v.Size
			}
		}
		if other, ok := p.fold[safepath.Fold(v.Path)]; ok && other != v.Path {
			p.refused(&wire.Refused{Code: wire.EPath, Why: fmt.Sprintf("%q differs only in capitals or accents from %q", v.Path, other)}, src)
			continue
		}
		if !v.Deleted {
			if (h == nil || h.v.Deleted) && p.incoming[v.Path] == nil {
				count++
			}
			if count > wire.MaxFiles || total+v.Size > wire.MaxRoomBytes {
				p.refused(&wire.Refused{Code: wire.EQuota, Why: fmt.Sprintf("%q would take the room over its limits", v.Path)}, src)
				count--
				continue
			}
			total += v.Size
		}
		in := &incoming{env: env, v: v, author: id, srcs: []uint64{src}}
		if v.Deleted || v.Size == 0 || p.staged(v.SHA, v.Size) {
			in.ready, in.readyAt = true, time.Now()
		}
		p.incoming[v.Path] = in
		p.log.Debug("incoming", "path", v.Path, "seq", v.Seq, "author", id, "deleted", v.Deleted)
	}
}

func (p *Peer) stagingPath(sha string) string {
	return filepath.Join(p.cfg.Home, "staging", sha) // sha passed isHash in VerifyFileVer
}

func (p *Peer) staged(sha string, size int64) bool {
	fi, err := os.Stat(p.stagingPath(sha))
	return err == nil && fi.Size() == size
}

func (p *Peer) onWantBlob(src uint64, m wire.Msg) {
	h := p.files[m.Path]
	if h == nil || h.v.Deleted || h.v.SHA != m.SHA || h.v.Size == 0 {
		return // not what we hold; they will ask someone else
	}
	inUse := 0
	for _, j := range p.jobs {
		if j.dst == src && j.sha == m.SHA {
			return
		}
		inUse += len(j.data)
	}
	if inUse+int(h.v.Size) > maxJobBytes {
		return
	}
	fi, err := p.root.Lstat(m.Path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != h.v.Size {
		return
	}
	b, err := p.root.ReadFile(m.Path)
	if err != nil || int64(len(b)) != h.v.Size || shaHex(b) != m.SHA {
		return // the live file changed; stay silent, the next round sorts it out
	}
	p.jobs = append(p.jobs, &sendJob{dst: src, path: m.Path, sha: m.SHA, data: b})
}

// sendChunk sends one chunk of the first job and moves it to the back, so
// several transfers share the connection and the loop stays responsive.
func (p *Peer) sendChunk() {
	if len(p.jobs) == 0 {
		return
	}
	j := p.jobs[0]
	p.jobs = p.jobs[1:]
	end := min(j.off+wire.ChunkSize, len(j.data))
	p.sendTo(j.dst, wire.Msg{T: "blob", Path: j.path, SHA: j.sha, Off: int64(j.off), End: int64(len(j.data)), Data: j.data[j.off:end]})
	j.off = end
	if j.off < len(j.data) {
		p.jobs = append(p.jobs, j)
	}
}

func (p *Peer) startFetches() {
	if len(p.fetches) >= maxFetches {
		return
	}
	paths := make([]string, 0, len(p.incoming))
	for path, in := range p.incoming {
		if !in.ready && p.fetches[path] == nil && len(in.srcs) > 0 {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	for _, path := range paths {
		if len(p.fetches) >= maxFetches {
			return
		}
		in := p.incoming[path]
		if p.staged(in.v.SHA, in.v.Size) {
			in.ready, in.readyAt = true, time.Now()
			continue
		}
		if err := os.MkdirAll(filepath.Join(p.cfg.Home, "staging"), 0o700); err != nil {
			return
		}
		f, err := os.Create(p.stagingPath(in.v.SHA) + ".part")
		if err != nil {
			p.log.Error("cannot stage a download", "err", err.Error())
			return
		}
		src := in.srcs[in.tries%len(in.srcs)]
		p.fetches[path] = &fetch{path: path, sha: in.v.SHA, src: src, size: in.v.Size, f: f, h: sha256.New(), since: time.Now()}
		p.sendTo(src, wire.Msg{T: "want-blob", Path: path, SHA: in.v.SHA})
	}
}

func (p *Peer) dropFetch(path string) {
	f := p.fetches[path]
	if f == nil {
		return
	}
	f.f.Close()
	os.Remove(f.f.Name())
	delete(p.fetches, path)
}

func (p *Peer) dropAllFetches() {
	for path := range p.fetches {
		p.dropFetch(path)
	}
}

func (p *Peer) fetchTimeouts() {
	for path, f := range p.fetches {
		if time.Since(f.since) > p.cfg.WantTimeout {
			p.log.Debug("fetch timed out", "path", path, "got", f.got, "size", f.size)
			p.dropFetch(path)
			if in := p.incoming[path]; in != nil {
				in.tries++
			}
		}
	}
}

func (p *Peer) onBlob(src uint64, m wire.Msg) {
	f := p.fetches[m.Path]
	if f == nil || f.src != src || f.sha != m.SHA || m.End != f.size || m.Off != f.got ||
		len(m.Data) == 0 || f.got+int64(len(m.Data)) > f.size {
		p.refused(&wire.Refused{Code: wire.EProto, Why: "file bytes nobody asked for"}, src)
		return
	}
	if _, err := f.f.Write(m.Data); err != nil {
		p.log.Error("cannot stage a download", "err", err.Error())
		p.dropFetch(m.Path)
		return
	}
	f.h.Write(m.Data)
	f.got += int64(len(m.Data))
	f.since = time.Now()
	if f.got < f.size {
		return
	}
	in := p.incoming[m.Path]
	sum := hex.EncodeToString(f.h.Sum(nil))
	f.f.Close()
	delete(p.fetches, m.Path)
	if sum != f.sha {
		os.Remove(f.f.Name())
		p.refused(&wire.Refused{Code: wire.EHash, Why: fmt.Sprintf("bytes for %q do not match the signed hash", m.Path)}, src)
		if in != nil {
			in.tries++
		}
		return
	}
	if err := os.Rename(f.f.Name(), p.stagingPath(f.sha)); err != nil {
		os.Remove(f.f.Name())
		return
	}
	for _, in := range p.incoming {
		if in.v.SHA == f.sha && !in.ready {
			in.ready, in.readyAt = true, time.Now()
		}
	}
}

// ---- applying remote changes ----

// applyReady applies every ready version as one set, once nothing is still
// downloading, or once the oldest ready one has waited too long.
func (p *Peer) applyReady() {
	if p.blocked != "" && p.incoming[p.blocked] == nil { // replaced, or dropped
		p.mu.Lock()
		p.blocked = ""
		p.mu.Unlock()
	}
	if p.away {
		// Writing into a folder that is not there, or recording a delete as
		// done because the file cannot be seen, would leave our state wrong
		// for when the folder comes back. Wait for it.
		return
	}
	if p.rejoining && !p.synced {
		p.restoreFloor() // before a teammate's version can set aside what was mine
	}
	var ready []string
	var oldest time.Time
	busy := len(p.fetches) > 0
	for path, in := range p.incoming {
		if in.ready {
			ready = append(ready, path)
			if oldest.IsZero() || in.readyAt.Before(oldest) {
				oldest = in.readyAt
			}
		} else if len(in.srcs) > 0 {
			busy = true
		}
	}
	if len(ready) == 0 || busy && time.Since(oldest) < p.cfg.ApplyWait {
		return
	}
	sort.Strings(ready)
	changed := false
	blocked := ""
	for _, path := range ready {
		in := p.incoming[path]
		if err := p.apply(in); err != nil {
			// Usually a file open in another program (Windows). Try again next round.
			p.log.Warn("cannot put the team's version in place yet; it may be open in another program", "path", path, "err", err.Error())
			if blocked == "" {
				blocked = path
			}
			continue
		}
		delete(p.incoming, path)
		changed = true
	}
	p.mu.Lock()
	p.blocked = blocked
	p.mu.Unlock()
	if changed {
		p.filesChanged()
		p.cleanStaging()
	}
	if p.indexDone && len(p.incoming) == 0 && !p.synced && !p.rejoining { // rejoining: canPublish decides
		p.synced = true
		p.log.Info("caught up with the team")
	}
}

func (p *Peer) cleanStaging() {
	entries, _ := os.ReadDir(filepath.Join(p.cfg.Home, "staging"))
	keep := map[string]bool{}
	for _, in := range p.incoming {
		keep[in.v.SHA] = true
	}
	for _, f := range p.fetches {
		keep[f.sha] = true
		keep[f.sha+".part"] = true
	}
	for _, e := range entries {
		if !keep[e.Name()] {
			os.Remove(filepath.Join(p.cfg.Home, "staging", e.Name()))
		}
	}
}

func (p *Peer) setHead(env wire.Envelope, v wire.FileVer, author string) {
	h := &head{Env: env, v: v, author: author}
	if fi, err := p.root.Lstat(v.Path); err == nil && !v.Deleted {
		h.Size, h.Mod = fi.Size(), fi.ModTime().UnixNano()
	}
	p.files[v.Path] = h
}

func (p *Peer) apply(in *incoming) error {
	path, w := in.v.Path, in.v
	cur := p.files[path]
	if cur != nil && !newer(w, in.author, cur.v, cur.author) {
		return nil // overtaken by a newer local version; its author will see the collision
	}
	fi, err := p.root.Lstat(path)
	present := err == nil
	if present && !fi.Mode().IsRegular() {
		p.log.Warn("cannot update a file: something else has its name here", "path", path)
		return nil // drop it; a teammate's next version tries again
	}
	var diskSHA string
	if present {
		if cur != nil && !cur.v.Deleted && cur.Mod == fi.ModTime().UnixNano() && cur.Size == fi.Size() {
			diskSHA = cur.v.SHA
		} else if diskSHA, err = p.hashFile(path); err != nil {
			return err
		}
	}
	if present && !w.Deleted && diskSHA == w.SHA {
		// Already have this content (both made the same edit): no history needed.
		p.chmod(path, w.Exec)
		p.setHead(in.env, w, in.author)
		return nil
	}
	if !present && w.Deleted {
		p.setHead(in.env, w, in.author)
		return nil
	}

	// An edit here that was not yet shared: share it now, then let the order
	// decide. Either way both contents survive.
	if present && (cur == nil || cur.v.Deleted || diskSHA != cur.v.SHA) {
		if p.synced && !p.ignore.Ignored(path) && fi.Size() <= wire.MaxFile {
			c := candidate{path: path, sha: diskSHA, size: fi.Size(), mod: fi.ModTime().UnixNano(), exec: fi.Mode()&0o111 != 0}
			env, err := p.publish(c)
			if err != nil {
				return err
			}
			p.newVers = append(p.newVers, env)
			cur = p.files[path]
			if newer(cur.v, cur.author, w, in.author) {
				// Mine wins. Keep theirs in history too; their machine logs the collision.
				if !w.Deleted {
					if _, err := p.stageToHistory(w); err != nil {
						p.log.Warn("cannot keep a copy of a teammate's version", "path", path, "err", err.Error())
					}
				}
				return nil
			}
		} else {
			// Not yet caught up with the team, so this copy is likely stale:
			// keep it in history and take the team's version.
			kept, err := p.toHistory(path, p.dev.Name)
			if err != nil {
				return err
			}
			if p.rejoining {
				p.note(notice{kind: noticeStale, path: path, by: p.nameOf(in.author), kept: kept})
			} else {
				p.collision(path, p.nameOf(in.author), kept, false) // a first join: the file here was the person's own
			}
			present = false
		}
	}

	if present {
		mine := cur != nil && cur.author == p.id && !cur.v.Deleted
		missed := cur != nil && !cur.v.Deleted && !slices.Contains(w.Anc, cur.v.SHA)
		author := p.dev.Name
		if cur != nil && !cur.v.Deleted {
			author = cur.v.Name
		}
		kept, err := p.toHistory(path, author)
		if err != nil {
			return err
		}
		if mine && missed {
			p.collision(path, p.nameOf(in.author), kept, w.Deleted)
		} else if mine && p.undoes(cur.v, w, time.Now()) {
			kind := noticeReverted
			if w.Deleted {
				kind = noticeDeleted
			}
			p.note(notice{kind: kind, path: path, by: p.nameOf(in.author), kept: kept, sha: cur.v.SHA})
		}
	}
	if w.Deleted {
		p.removeEmptyParents(path)
	} else if err := p.writeFromStaging(path, w); err != nil {
		return err
	}
	p.setHead(in.env, w, in.author)
	p.log.Info("updated", "path", path, "by", in.author, "deleted", w.Deleted)
	return nil
}

func (p *Peer) collision(path, winner, kept string, deleted bool) {
	what := "replaced"
	if deleted {
		what = "deleted"
	}
	text := fmt.Sprintf("collision: room/%s: my edit was %s by %s's. Mine is kept at room/%s", path, what, winner, kept)
	if err := AppendLog(p.cfg.RoomDir, p.id, p.cfg.Display, text, time.Now()); err != nil {
		p.log.Error("cannot log a collision", "err", err.Error())
	}
	p.log.Info("collision", "path", path, "winner", winner, "kept", kept)
}

// undoneWindow is how recent my version must be for a teammate's delete of
// it to be news. An earlier version coming back is news at any age.
const undoneWindow = 3 * time.Hour

// undoes reports whether w, a teammate's version made after seeing mine (cur),
// undoes mine rather than building on it: it brings back content from before
// mine (a git checkout or reset, an undo), or deletes a version I made
// recently, unless the same content is now at another path (a move; checked
// again before the notice is written, in case the add comes in a later set).
func (p *Peer) undoes(cur, w wire.FileVer, now time.Time) bool {
	if !w.Deleted {
		return slices.Contains(cur.Anc, w.SHA)
	}
	if now.Sub(time.UnixMilli(cur.Seq)) > undoneWindow {
		return false
	}
	return !p.movedElsewhere(cur.Path, cur.SHA)
}

// nameOf is how an author's name reads, from their log.
func (p *Peer) nameOf(id string) string { return nameIn(readLogs(p.cfg.RoomDir), id) }

func (p *Peer) chmod(path string, exec bool) {
	mode := os.FileMode(0o644)
	if exec {
		mode = 0o755
	}
	if runtime.GOOS != "windows" {
		p.root.Chmod(path, mode)
	}
}

func (p *Peer) mkdirParents(path string) error {
	if dir := pathpkg.Dir(path); dir != "." {
		return p.root.MkdirAll(dir, 0o755)
	}
	return nil
}

// writeFromStaging writes the staged content under a temporary name next to
// path, then renames it, so a reader never sees half a file.
func (p *Peer) writeFromStaging(path string, v wire.FileVer) error {
	if err := p.mkdirParents(path); err != nil {
		return err
	}
	tmp := pathpkg.Join(pathpkg.Dir(path), fmt.Sprintf(".room-%d.tmp", time.Now().UnixNano()))
	if err := p.copyStaged(v, tmp); err != nil {
		return err
	}
	p.chmod(tmp, v.Exec)
	if err := p.root.Rename(tmp, path); err != nil {
		p.root.Remove(tmp)
		return err
	}
	return nil
}

func (p *Peer) copyStaged(v wire.FileVer, dst string) error {
	out, err := p.root.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if v.Size > 0 {
		in, err := os.Open(p.stagingPath(v.SHA))
		if err != nil {
			out.Close()
			p.root.Remove(dst)
			return err
		}
		_, err = io.Copy(out, in)
		in.Close()
		if err != nil {
			out.Close()
			p.root.Remove(dst)
			return err
		}
	}
	return out.Close()
}

func (p *Peer) removeEmptyParents(path string) {
	for dir := pathpkg.Dir(path); dir != "."; dir = pathpkg.Dir(dir) {
		if p.root.Remove(dir) != nil { // fails when not empty, which is the point
			return
		}
	}
}

// ---- history ----

func historyName(path, author string, t time.Time, n int) string {
	dir, base := pathpkg.Split(path)
	ext := pathpkg.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" {
		stem, ext = base, ""
	}
	suffix := ""
	if n > 1 {
		suffix = fmt.Sprintf("-%d", n)
	}
	return "history/" + dir + stem + "~" + t.Format("150405") + "-" + author + suffix + ext
}

func (p *Peer) freeHistoryName(path, author string) (string, error) {
	now := time.Now()
	for n := 1; n < 1000; n++ {
		h := historyName(path, author, now, n)
		if _, err := p.root.Lstat(h); errors.Is(err, fs.ErrNotExist) {
			if err := p.root.MkdirAll(pathpkg.Dir(h), 0o755); err != nil {
				return "", err
			}
			return h, nil
		}
	}
	return "", errors.New("no free history name")
}

// toHistory moves the file at path into history/ and returns where it went.
func (p *Peer) toHistory(path, author string) (string, error) {
	h, err := p.freeHistoryName(path, author)
	if err != nil {
		return "", err
	}
	if err := p.root.Rename(path, h); err != nil {
		return "", err
	}
	p.pruneHistory(path)
	return h, nil
}

// stageToHistory keeps a copy of a version that lost, from staging.
func (p *Peer) stageToHistory(v wire.FileVer) (string, error) {
	h, err := p.freeHistoryName(v.Path, v.Name)
	if err != nil {
		return "", err
	}
	if err := p.copyStaged(v, h); err != nil {
		return "", err
	}
	p.pruneHistory(v.Path)
	return h, nil
}

// pruneHistory keeps the newest versions of one file, and the folder under its total.
func (p *Peer) pruneHistory(path string) {
	type hv struct {
		path string
		size int64
		mod  time.Time
	}
	dir, base := pathpkg.Split(path)
	stem := strings.TrimSuffix(base, pathpkg.Ext(base))
	if stem == "" {
		stem = base
	}
	hdir := strings.TrimSuffix("history/"+dir, "/")
	if entries, err := fs.ReadDir(p.root.FS(), hdir); err == nil {
		var mine []hv
		for _, e := range entries {
			if !e.IsDir() && strings.HasPrefix(e.Name(), stem+"~") {
				if fi, err := e.Info(); err == nil {
					mine = append(mine, hv{hdir + "/" + e.Name(), fi.Size(), fi.ModTime()})
				}
			}
		}
		sort.Slice(mine, func(i, j int) bool { return mine[i].mod.After(mine[j].mod) })
		for _, h := range mine[min(len(mine), historyPerFile):] {
			p.root.Remove(h.path)
		}
	}
	var all []hv
	var total int64
	fs.WalkDir(p.root.FS(), "history", func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				all = append(all, hv{path, fi.Size(), fi.ModTime()})
				total += fi.Size()
			}
		}
		return nil
	})
	if total <= historyTotal {
		return
	}
	sort.Slice(all, func(i, j int) bool { return all[i].mod.Before(all[j].mod) })
	for _, h := range all {
		if total <= historyTotal {
			break
		}
		if p.root.Remove(h.path) == nil {
			total -= h.size
		}
	}
}
