// Package peer is the part of room that runs on each laptop: it keeps the
// local room/ folder in step with everyone else's through the relay.
//
// Step 1 scope: logs only. One goroutine owns all state; the network reader
// and the pinger only pass things to it.
package peer

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/RKelln/room/internal/keys"
	"github.com/RKelln/room/internal/safepath"
	"github.com/RKelln/room/internal/wire"
)

// Config says where things are and how often to look.
type Config struct {
	Home     string // state: key, stored manifests (~/.room)
	RoomDir  string // the shared folder (<project>/room)
	Code     string // team code
	Name     string // plain name, used in ids and signatures (keys.CleanName)
	Display  string // the name as the person typed it; Name if empty
	RelayURL string // ws:// or wss:// base, no path
	Version  string // the program's version, reported in live.json

	ScanEvery     time.Duration // look for local changes
	AnnounceEvery time.Duration // repeat what we hold
	PingEvery     time.Duration
	WantTimeout   time.Duration // give up on an unanswered request
	IndexEvery    time.Duration // ask a differing peer for its file index at most this often
	ApplyWait     time.Duration // apply ready files even if another is still downloading

	RetireAfter  time.Duration // stop for good after this long without reaching the room
	RetireTrying time.Duration // and this long of failing now
	RetireTries  int           // over at least this many attempts

	Log *slog.Logger
}

func (c *Config) defaults() {
	if c.Display == "" {
		c.Display = c.Name
	}
	if c.ScanEvery == 0 {
		c.ScanEvery = 2 * time.Second
	}
	if c.AnnounceEvery == 0 {
		c.AnnounceEvery = 5 * time.Second
	}
	if c.PingEvery == 0 {
		c.PingEvery = 20 * time.Second
	}
	if c.WantTimeout == 0 {
		c.WantTimeout = 10 * time.Second
	}
	if c.IndexEvery == 0 {
		c.IndexEvery = 2 * time.Second
	}
	if c.ApplyWait == 0 {
		c.ApplyWait = 20 * time.Second
	}
	if c.RetireAfter == 0 {
		c.RetireAfter = DefaultRetireAfter
	}
	if c.RetireTrying == 0 {
		c.RetireTrying = retireTrying
	}
	if c.RetireTries == 0 {
		c.RetireTries = retireTries
	}
	if c.Log == nil {
		c.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
}

type stored struct {
	env wire.Envelope
	m   wire.Manifest
}

type pending struct {
	src   uint64
	off   int64
	end   int64
	sha   string
	buf   []byte
	since time.Time
	own   bool // my own log, asked for whole to put it back (restoreOwnLog)
}

// Peer is one machine in a room.
type Peer struct {
	cfg  Config
	log  *slog.Logger
	dev  *keys.Device
	room *keys.Room
	id   string
	root *os.Root
	away bool // room/log/ was missing at the last scan
	// rejoining: the folder came back, or room started on one without log/
	// after being in the room, and room has not caught up since (reopen.go).
	rejoining bool

	man     map[string]stored   // id -> newest verified manifest
	pending map[string]*pending // author id -> transfer in flight
	ws      *websocket.Conn
	seen    map[uint64]bool
	heard   map[uint64]time.Time // connection -> last frame, for "online"
	lastAnn time.Time
	seenAt  time.Time // when last-connected was last written
	reached bool      // the current session got through to the relay
	ownSize int64
	ownMod  time.Time
	// ownRepair: my log here is not an extension of what I last shared, and
	// I am asking teammates for mine; ownMisses counts announcements from
	// teammates who did not have all of it.
	ownRepair bool
	ownMisses int
	ctx       context.Context // the current session's

	// Shared files (files.go).
	files     map[string]*head // path -> applied version
	fold      map[string]string
	stateHash string
	saveDirty bool
	incoming  map[string]*incoming
	fetches   map[string]*fetch
	jobs      []*sendJob
	askedIdx  map[uint64]time.Time
	servedIdx map[uint64]time.Time
	candHash  map[string]candidate
	lastCands string
	ignore    *safepath.Ignore
	newVers   []wire.Envelope // published during apply, to broadcast
	notices   []notice        // lines for my log about my files, waiting to be written (notice.go)
	synced    bool
	peerSeen  bool
	indexDone bool
	indexAt   time.Time // when an index page last arrived
	// While rejoining (reopen.go): the versions this computer held before
	// the folder went away, which a teammate must have given back before
	// room counts as caught up (reopen.go: floorMet, restoreFloor).
	floor     map[string]*head
	floorSeen map[string]string // path -> size and time of a disk file that did not match its floor version
	// Time with a teammate online since the rejoin began, and since my own
	// log's repair began (tickOnline): the waits before giving up count only
	// that, so a teammate heard once and gone cannot end them.
	rejoinOnline time.Duration
	ownOnline    time.Duration
	onlineTick   time.Time
	sessionStart time.Time

	mu        sync.Mutex
	refusals  map[string]int
	connected bool
	skipped   map[string]string
	fileErr   string
	lastErr   string
	blocked   string // an arrived version that could not be put in place last round
}

const maxBackoff = 8 * time.Second

// LogPath is where an author's log lives inside the room folder. id must
// already have passed keys.ValidID.
func LogPath(id string) string { return "log/" + id + ".md" }

// New prepares a peer: loads or makes the key, opens the folder, loads what
// it already knows.
func New(cfg Config) (*Peer, error) {
	cfg.defaults()
	room, err := keys.DeriveRoom(cfg.Code)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(cfg.Home, "manifests"), 0o700); err != nil {
		return nil, err
	}
	dev, err := keys.LoadOrCreateDevice(filepath.Join(cfg.Home, "device.key"), cfg.Name)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.RoomDir, 0o755); err != nil {
		return nil, err
	}
	// Everything under the room folder goes through root, which refuses any
	// path or symlink that leads outside it.
	root, err := os.OpenRoot(cfg.RoomDir)
	if err != nil {
		return nil, err
	}
	// No log/ folder means this is not the folder our saved state describes: it
	// was moved, renamed or emptied while room was stopped. Remembering what it
	// held would read as "this person deleted everything", so start fresh and
	// let the team fill it again.
	fresh := false
	if fi, err := root.Stat("log"); err != nil || !fi.IsDir() {
		fresh = true
	}
	for _, d := range []string{"log", "history", "history/log"} {
		if err := root.Mkdir(d, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("cannot make %s in the room folder: %w", d, err)
		}
	}
	p := &Peer{
		cfg: cfg, log: cfg.Log.With("me", dev.ID()), dev: dev, room: room, id: dev.ID(), root: root,
		man: map[string]stored{}, pending: map[string]*pending{}, refusals: map[string]int{},
		incoming: map[string]*incoming{}, fetches: map[string]*fetch{}, candHash: map[string]candidate{},
		floorSeen: map[string]string{},
	}
	p.loadManifests()
	var floor map[string]*head
	if fresh {
		floor = readFloor(cfg.Home, room.ID)
		os.Remove(p.statePath())
	}
	p.loadFiles()
	if fresh && len(p.man) > 0 {
		// This computer has been in the room, so what is here may be an old
		// copy (join does the same: ForgetFolder).
		p.rejoining, p.floor = true, floor
	}
	return p, nil
}

// ID is this machine's name-tag.
func (p *Peer) ID() string { return p.id }

// Refusals returns how many times each refusal code has fired.
func (p *Peer) Refusals() map[string]int {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[string]int{}
	for k, v := range p.refusals {
		out[k] = v
	}
	return out
}

// Connected reports whether the relay connection is up.
func (p *Peer) Connected() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.connected
}

// Skipped lists files in room/ that are not shared, and why.
func (p *Peer) Skipped() map[string]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[string]string{}
	for k, v := range p.skipped {
		out[k] = v
	}
	return out
}

// FileError is the reason local changes are not being shared, or "".
func (p *Peer) FileError() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.fileErr
}

func (p *Peer) setSkipped(s map[string]string) {
	p.mu.Lock()
	old := p.skipped
	p.skipped = s
	p.mu.Unlock()
	for path, why := range s {
		if old[path] != why {
			p.log.Info("not shared", "path", path, "why", why)
		}
	}
}

func (p *Peer) setFileError(e string) {
	p.mu.Lock()
	changed := p.fileErr != e
	p.fileErr = e
	p.mu.Unlock()
	if changed && e != "" {
		p.log.Error(e)
	}
}

func (p *Peer) setConnected(v bool) {
	p.mu.Lock()
	p.connected = v
	p.mu.Unlock()
}

func (p *Peer) refused(err error, src uint64) {
	code, why := wire.EProto, err.Error()
	var r *wire.Refused
	if errors.As(err, &r) {
		code, why = r.Code, r.Why
	}
	p.mu.Lock()
	p.refusals[code]++
	p.mu.Unlock()
	p.log.Warn("refused", "code", code, "why", why, "from_conn", src)
}

// Run stays connected until ctx ends, reconnecting with backoff. It returns
// ErrClosed or ErrStale when the room is over.
func (p *Peer) Run(ctx context.Context) error {
	// A closure, because the folder may have been reopened (reopen.go).
	defer func() { p.root.Close() }()
	defer p.flushNotices(true)
	defer os.Remove(filepath.Join(p.cfg.Home, "live.json")) // stopped: say so at once
	defer p.saveFiles()
	defer p.dropAllFetches()
	if _, ok := lastSeen(p.cfg.Home); !ok {
		MarkSeen(p.cfg.Home, time.Now())
	}
	p.writeLive() // before the first connection, so status knows we are alive
	backoff := time.Second
	var failing failure
	var logged time.Time
	for {
		start := time.Now()
		p.reached = false
		err := p.session(ctx)
		p.setConnected(false)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, ErrClosed) {
			p.log.Info("the relay says this room is closed")
			return ErrClosed
		}
		now := time.Now().Round(0)
		if p.reached {
			failing = failure{}
			p.markSeen()
			if time.Since(start) > 30*time.Second {
				backoff = time.Second
			}
		}
		failing.add(now)
		if p.stale(failing, now) {
			p.log.Info("the room has not been reached for a long time", "after", p.cfg.RetireAfter.String())
			return ErrStale
		}
		wait := backoff + time.Duration(rand.Int64N(int64(backoff/2)+1))
		// Every failure at first, then now and again: a relay that has gone
		// must not fill the disk with the news.
		if failing.tries <= 5 || now.Sub(logged) >= 10*time.Minute {
			logged = now
			p.log.Warn("not connected", "err", errString(err), "retry_in_ms", wait.Milliseconds(), "attempts", failing.tries)
		}
		p.mu.Lock()
		p.lastErr = errString(err)
		p.mu.Unlock()
		p.heard = nil
		p.writeLive()
		if !p.sleep(ctx, wait) {
			return nil
		}
		// A pause that took far longer than asked means the machine slept:
		// try quickly again.
		if time.Now().Round(0).Sub(now) > wait+30*time.Second {
			backoff, failing = time.Second, failure{}
			continue
		}
		backoff = min(backoff*2, failing.ceiling(now))
	}
}

func (p *Peer) markSeen() {
	p.seenAt = time.Now()
	MarkSeen(p.cfg.Home, p.seenAt)
}

// sleep waits d while still telling `room status` this process is alive.
func (p *Peer) sleep(ctx context.Context, d time.Duration) bool {
	end := time.After(d)
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-end:
			return true
		case <-t.C:
			p.writeLive()
		}
	}
}

// closedBy reports whether resp is the relay at relayURL saying the room is
// gone. The host must be the relay's own: a redirect elsewhere (a sign-in
// page, a filter) is not the operator speaking.
func closedBy(resp *http.Response, relayURL string) bool {
	return resp != nil && resp.StatusCode == http.StatusGone && fromRelay(resp, relayURL)
}

// fromRelay reports whether resp came from the relay's own host, not from
// somewhere a redirect led.
func fromRelay(resp *http.Response, relayURL string) bool {
	u, err := url.Parse(relayURL)
	return err == nil && resp.Request != nil && resp.Request.URL.Host == u.Host
}

// Check asks the relay about a team code without joining: nil if it would
// accept it, ErrUnknownRoom, ErrClosed, or whatever stopped the connection.
func Check(ctx context.Context, relayURL, code string) error {
	room, err := keys.DeriveRoom(code)
	if err != nil {
		return err
	}
	ws, resp, err := websocket.Dial(ctx, strings.TrimRight(relayURL, "/")+"/v1/"+room.ID, nil)
	if err == nil {
		ws.Close(websocket.StatusNormalClosure, "check")
		return nil
	}
	if closedBy(resp, relayURL) {
		return ErrClosed
	}
	if resp != nil && resp.StatusCode == http.StatusForbidden {
		return ErrUnknownRoom
	}
	return err
}

// ErrUnknownRoom: the relay does not know the code.
var ErrUnknownRoom = errors.New("the relay does not know this team code")

func errString(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	if strings.Contains(s, "403") {
		return wire.ERoom + ": the relay does not know this room. Check the team code. (" + s + ")"
	}
	return s
}

func (p *Peer) session(ctx context.Context) error {
	dctx, dcancel := context.WithTimeout(ctx, 10*time.Second)
	ws, resp, err := websocket.Dial(dctx, strings.TrimRight(p.cfg.RelayURL, "/")+"/v1/"+p.room.ID, nil)
	dcancel()
	if err != nil {
		if closedBy(resp, p.cfg.RelayURL) {
			return ErrClosed
		}
		return err
	}
	defer ws.CloseNow()
	ws.SetReadLimit(wire.MaxFrame)
	relayHost := fromRelay(resp, p.cfg.RelayURL)

	sctx, scancel := context.WithCancel(ctx)
	defer scancel()
	frames := make(chan []byte, 64)
	errc := make(chan error, 2)
	go func() {
		for {
			_, b, err := ws.Read(sctx)
			if err != nil {
				errc <- err
				return
			}
			select {
			case frames <- b:
			case <-sctx.Done():
				return
			}
		}
	}()
	go func() {
		t := time.NewTicker(p.cfg.PingEvery)
		defer t.Stop()
		for {
			select {
			case <-sctx.Done():
				return
			case <-t.C:
				pctx, pcancel := context.WithTimeout(sctx, 10*time.Second)
				err := ws.Ping(pctx)
				pcancel()
				if err != nil {
					errc <- fmt.Errorf("ping: %w", err)
					return
				}
			}
		}
	}()

	p.ws = ws
	p.ctx = sctx
	p.seen = map[uint64]bool{}
	p.heard = map[uint64]time.Time{}
	p.pending = map[string]*pending{}
	// Connection ids change on reconnect, so anything tied to them starts over.
	p.dropAllFetches()
	p.incoming = map[string]*incoming{}
	p.jobs = nil
	p.askedIdx = map[uint64]time.Time{}
	p.servedIdx = map[uint64]time.Time{}
	p.peerSeen, p.indexDone = false, false
	p.sessionStart = time.Now()
	p.reached = true
	p.markSeen()
	p.markFolder()
	p.setConnected(true)
	p.writeLive()
	p.log.Info("connected", "relay", p.cfg.RelayURL, "room", p.room.ID[:8])

	p.scanOwn()
	p.announce(sctx)
	scan := time.NewTicker(p.cfg.ScanEvery)
	defer scan.Stop()
	ann := time.NewTicker(p.cfg.AnnounceEvery)
	defer ann.Stop()
	always := make(chan struct{})
	close(always)
	for {
		var sending <-chan struct{}
		if len(p.jobs) > 0 {
			sending = always
		}
		select {
		case <-ctx.Done():
			ws.Close(websocket.StatusNormalClosure, "leaving")
			return ctx.Err()
		case err := <-errc:
			// Only this exact status from the relay itself closes the room:
			// a restart, a dropped network or a full room is waited out.
			if relayHost && websocket.CloseStatus(err) == wire.CloseRoomClosed {
				return ErrClosed
			}
			return err
		case b := <-frames:
			p.onFrame(sctx, b)
			p.pump()
		case <-sending:
			p.sendChunk()
		case <-scan.C:
			envs := p.scanFiles()
			p.fetchTimeouts()
			p.pump()
			envs = append(envs, p.newVers...)
			p.newVers = nil
			if p.scanOwn() || len(envs) > 0 {
				p.announce(sctx)
			}
			p.sendVers(func(m wire.Msg) { p.sendTo(0, m) }, envs)
			p.saveFiles()
			if time.Since(p.seenAt) > 10*time.Minute {
				p.markSeen()
			}
			p.writeLive()
		case <-ann.C:
			p.announce(sctx)
		}
	}
}

// ---- local state ----

func (p *Peer) manifestPath(id string) string {
	return filepath.Join(p.cfg.Home, "manifests", id+".json")
}

func (p *Peer) loadManifests() {
	entries, _ := os.ReadDir(filepath.Join(p.cfg.Home, "manifests"))
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(p.cfg.Home, "manifests", e.Name()))
		if err != nil {
			continue
		}
		var env wire.Envelope
		if json.Unmarshal(b, &env) != nil {
			continue
		}
		m, id, err := wire.VerifyManifest(env, p.room.ID)
		if err != nil || id+".json" != e.Name() {
			continue // from another room, or damaged: ignore
		}
		p.man[id] = stored{env, m}
	}
}

func (p *Peer) store(id string, s stored) {
	p.man[id] = s
	b, _ := json.Marshal(s.env)
	tmp := p.manifestPath(id) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err == nil {
		err = os.Rename(tmp, p.manifestPath(id))
		if err != nil {
			p.log.Error("cannot save manifest", "err", err.Error())
		}
	}
}

func (p *Peer) logSize(id string) int64 {
	fi, err := p.root.Stat(LogPath(id))
	if err != nil {
		return 0
	}
	return fi.Size()
}

func (p *Peer) readLog(id string) ([]byte, error) {
	b, err := p.root.ReadFile(LogPath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

func shaHex(parts ...[]byte) string {
	h := sha256.New()
	for _, b := range parts {
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// scanOwn looks at my own log and signs a new manifest if it changed.
func (p *Peer) scanOwn() bool {
	if p.away {
		return false // a missing log is not an empty one: teammates would set theirs aside
	}
	var size int64
	var mod time.Time
	if fi, err := p.root.Stat(LogPath(p.id)); err == nil {
		size, mod = fi.Size(), fi.ModTime()
	}
	own, have := p.man[p.id]
	if have && size == p.ownSize && mod.Equal(p.ownMod) && own.m.LogLen == size && own.m.Prog == p.cfg.Version {
		return false
	}
	if size > wire.MaxLog {
		p.log.Error("my log is over the size limit and is not being shared", "code", wire.EQuota, "size", size)
		return false
	}
	b, err := p.readLog(p.id)
	if err != nil {
		p.log.Error("cannot read my log", "err", err.Error())
		return false
	}
	p.ownSize, p.ownMod = size, mod
	sum := shaHex(b)
	if have && own.m.LogLen == int64(len(b)) && own.m.LogSHA == sum && own.m.Prog == p.cfg.Version {
		return false
	}
	if have && !extends(b, own.m) {
		// My log here is shorter than, or not the same as, what I last shared:
		// an old copy of the folder came back. Signing it would make teammates
		// set aside my real log. Get mine back from one of them (onData)
		// unless none has it.
		if !p.ownRepair {
			p.ownRepair, p.ownMisses, p.ownOnline = true, 0, 0
			p.log.Warn("my log here is not the one I shared; getting mine back from a teammate", "here", len(b), "shared", own.m.LogLen)
		}
		if !p.ownGiveUp() {
			return false
		}
		p.log.Warn("no teammate has my log; sharing the one here", "here", len(b), "shared", own.m.LogLen)
	}
	p.ownRepair = false
	// Seq survives a lost state folder because it never falls behind the clock.
	seq := max(own.m.Seq+1, time.Now().UnixMilli())
	m := wire.Manifest{V: wire.Version, Room: p.room.ID, Name: p.dev.Name, Seq: seq, LogLen: int64(len(b)), LogSHA: sum, Prog: p.cfg.Version}
	env, err := wire.SignManifest(p.dev, m)
	if err != nil {
		p.log.Error("cannot sign", "err", err.Error())
		return false
	}
	p.store(p.id, stored{env, m})
	p.log.Debug("published", "seq", seq, "log_len", m.LogLen)
	return true
}

// ownRepairTries is how many announcements from teammates who hold part of
// my log, but not all of it, scanOwn waits through before it gives up
// getting mine back; and not before teammates have been online for a minute.
const ownRepairTries = 6

// ownGiveUp reports whether scanOwn should stop waiting for my log and sign
// the one here. Teammates who never had any of my log do not count as
// misses; if only they are online, room waits until teammates have been
// online for rejoinWait in all, then shares what is here, so a team where
// nobody has my log still hears from me. Only while a teammate is online:
// with nobody to ask, there is nothing to give up on.
func (p *Peer) ownGiveUp() bool {
	if !p.teammateOnline() {
		return false
	}
	return p.ownMisses >= ownRepairTries && p.ownOnline >= 12*p.cfg.AnnounceEvery || p.ownOnline >= p.rejoinWait()
}

// teammateOnline reports whether a teammate has been heard from lately (as
// status counts them online).
func (p *Peer) teammateOnline() bool {
	for _, t := range p.heard {
		if time.Since(t) < 3*p.cfg.AnnounceEvery {
			return true
		}
	}
	return false
}

// tickOnline adds the time since it last ran to the waits that count time
// with a teammate online. A long gap (a laptop asleep) counts as one scan.
func (p *Peer) tickOnline() {
	now := time.Now()
	d := min(now.Sub(p.onlineTick), 2*p.cfg.ScanEvery)
	p.onlineTick = now
	if d <= 0 || !p.teammateOnline() {
		return
	}
	if p.rejoining && !p.synced {
		p.rejoinOnline += d
	}
	if p.ownRepair {
		p.ownOnline += d
	}
}

// rejoinWait is how long a folder that came back, or a log of mine that is
// short, waits on the teammates online when none of them has what this
// computer had, before sharing what is here: ten minutes at the usual pace.
func (p *Peer) rejoinWait() time.Duration { return 120 * p.cfg.AnnounceEvery }

// extends reports whether log b starts with the log m describes.
func extends(b []byte, m wire.Manifest) bool {
	return int64(len(b)) >= m.LogLen && shaHex(b[:m.LogLen]) == m.LogSHA
}

// restoreOwnLog puts back my log as I last shared it (shared, verified), with
// any lines written here since that it does not already hold after it. The
// copy that was here is set aside in history/log/.
func (p *Peer) restoreOwnLog(shared []byte) {
	local, err := p.readLog(p.id)
	if err != nil {
		return
	}
	own := p.man[p.id]
	if extends(local, own.m) {
		p.ownRepair = false
		return
	}
	known := map[string]bool{}
	for _, l := range strings.Split(string(shared), "\n") {
		known[l] = true
	}
	merged := append([]byte{}, shared...)
	if len(merged) > 0 && merged[len(merged)-1] != '\n' {
		merged = append(merged, '\n')
	}
	added := 0
	for _, l := range strings.SplitAfter(string(local), "\n") {
		if t := strings.TrimSuffix(l, "\n"); t != "" && !known[t] {
			merged = append(merged, t...)
			merged = append(merged, '\n')
			added++
		}
	}
	if len(local) > 0 {
		p.setAside(p.id)
	}
	tmp := fmt.Sprintf("log/.room-%d.tmp", time.Now().UnixNano())
	if err := p.root.WriteFile(tmp, merged, 0o644); err != nil {
		p.log.Error("cannot put back my log", "err", err.Error())
		return
	}
	if err := p.root.Rename(tmp, LogPath(p.id)); err != nil {
		p.root.Remove(tmp)
		p.log.Error("cannot put back my log", "err", err.Error())
		return
	}
	p.ownRepair = false
	p.ownSize, p.ownMod = 0, time.Time{}
	p.log.Info("got my log back from a teammate", "log_len", len(shared), "lines_kept_from_here", added)
}

// ---- network ----

func (p *Peer) send(ctx context.Context, dst uint64, m wire.Msg) {
	m.V = wire.Version
	plain, err := json.Marshal(m)
	if err != nil {
		return
	}
	sealed := p.room.Seal(plain)
	frame := make([]byte, 8+len(sealed))
	binary.BigEndian.PutUint64(frame, dst)
	copy(frame[8:], sealed)
	if len(frame) > wire.MaxFrame {
		p.log.Error("frame too large to send", "type", m.T, "size", len(frame))
		return
	}
	wctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := p.ws.Write(wctx, websocket.MessageBinary, frame); err != nil {
		p.log.Debug("send failed", "err", err.Error())
	}
}

// pump moves downloads along and applies what is ready.
func (p *Peer) pump() {
	p.startFetches()
	p.applyReady()
	p.flushNotices(false)
}

func (p *Peer) sendTo(dst uint64, m wire.Msg) { p.send(p.ctx, dst, m) }

func (p *Peer) announce(ctx context.Context) {
	p.lastAnn = time.Now()
	m := wire.Msg{T: "have", Held: map[string]int64{}, State: p.stateHash}
	for id, s := range p.man {
		m.Have = append(m.Have, s.env)
		m.Held[id] = p.logSize(id)
	}
	p.send(ctx, 0, m)
}

func (p *Peer) onFrame(ctx context.Context, frame []byte) {
	if len(frame) < 8 {
		return
	}
	src := binary.BigEndian.Uint64(frame[:8])
	plain, err := p.room.Open(frame[8:])
	if err != nil {
		p.refused(&wire.Refused{Code: wire.ERoom, Why: "frame does not decrypt with this room's key"}, src)
		return
	}
	m, err := wire.Decode(plain)
	if err != nil {
		p.refused(err, src)
		return
	}
	p.peerSeen = true
	p.heard[src] = time.Now()
	if !p.seen[src] {
		// Someone new: tell them what we hold now, not in five seconds.
		p.seen[src] = true
		if time.Since(p.lastAnn) > 200*time.Millisecond {
			p.announce(ctx)
		}
	}
	switch m.T {
	case "have":
		p.onHave(ctx, src, m)
	case "want":
		p.onWant(ctx, src, m)
	case "data":
		p.onData(src, m)
	case "want-index":
		p.onWantIndex(src)
	case "index":
		p.onIndex(src, m)
	case "want-ver":
		p.onWantVer(src, m)
	case "ver":
		p.onVer(src, m)
	case "want-blob":
		p.onWantBlob(src, m)
	case "blob":
		p.onBlob(src, m)
	default:
		// Unknown types are ignored so newer clients can add them.
	}
}

func (p *Peer) onHave(ctx context.Context, src uint64, msg wire.Msg) {
	switch {
	case msg.State == p.stateHash && (!p.rejoining || p.floorMet()):
		// While rejoining my heads start empty, so a teammate who has little
		// or nothing (a newcomer, someone whose folder also came back) can
		// match without having what I had: that is not caught up (floorMet).
		if !p.synced {
			p.synced = true
			p.log.Info("caught up with the team")
		}
	case msg.State != "" && time.Since(p.askedIdx[src]) >= p.cfg.IndexEvery:
		p.askedIdx[src] = time.Now()
		p.send(ctx, src, wire.Msg{T: "want-index"})
	}
	if p.ownRepair && !p.away {
		own := p.man[p.id]
		switch {
		case msg.Held[p.id] == 0:
			// Never had any of my log (a newcomer, a teammate whose folder
			// also came back): says nothing about whether mine is out there.
		case msg.Held[p.id] < own.m.LogLen:
			p.ownMisses++
		case p.pending[p.id] == nil || time.Since(p.pending[p.id].since) >= p.cfg.WantTimeout:
			p.pending[p.id] = &pending{src: src, off: 0, end: own.m.LogLen, sha: own.m.LogSHA, since: time.Now(), own: true}
			p.send(ctx, src, wire.Msg{T: "want", Author: p.id, Off: 0, End: own.m.LogLen})
		}
	}
	for _, env := range msg.Have {
		m, id, err := wire.VerifyManifest(env, p.room.ID)
		if err != nil {
			p.refused(err, src)
			continue
		}
		if id == p.id {
			continue // nobody tells me what I wrote
		}
		cur, known := p.man[id]
		if known && string(cur.env.Pub) == string(env.Pub) && m.Seq > cur.m.Seq && m.LogLen < p.logSize(id) {
			// A newer, shorter log: its author lost theirs and started again
			// (a deleted folder). Keep the old lines aside and take the new.
			p.setAside(id)
			delete(p.pending, id)
		}
		switch {
		case !known:
			if len(p.man) >= wire.MaxAuthors {
				p.refused(&wire.Refused{Code: wire.EQuota, Why: "room already has the maximum number of authors"}, src)
				continue
			}
			p.store(id, stored{env, m})
			p.log.Info("new teammate", "id", id)
		case string(cur.env.Pub) != string(env.Pub):
			// Same name-tag, different key: someone found a tag collision.
			p.refused(&wire.Refused{Code: wire.ESig, Why: "a different key is claiming " + id}, src)
			continue
		case m.Seq > cur.m.Seq:
			p.store(id, stored{env, m})
		}
		// Older or equal manifests are normal (a peer that is behind) and are ignored.

		if p.away {
			continue // nowhere to write it; the folder may come back
		}
		cur = p.man[id]
		local := p.logSize(id)
		if cur.m.LogLen <= local || msg.Held[id] < cur.m.LogLen {
			continue // nothing missing, or this peer does not have it either
		}
		if pd := p.pending[id]; pd != nil && time.Since(pd.since) < p.cfg.WantTimeout {
			continue
		}
		p.pending[id] = &pending{src: src, off: local, end: cur.m.LogLen, sha: cur.m.LogSHA, since: time.Now()}
		p.send(ctx, src, wire.Msg{T: "want", Author: id, Off: local, End: cur.m.LogLen})
	}
}

// setAside moves my copy of an author's log into history/, to be fetched again.
func (p *Peer) setAside(id string) {
	aside := fmt.Sprintf("history/log/%s.%d.md", id, time.Now().UnixMilli())
	if err := p.root.Rename(LogPath(id), aside); err == nil {
		p.log.Warn("set aside a local copy that no longer matched", "id", id, "moved_to", aside)
	}
}

func (p *Peer) onWant(ctx context.Context, src uint64, m wire.Msg) {
	if !keys.ValidID(m.Author) {
		p.refused(&wire.Refused{Code: wire.EPath, Why: "want names an id that is not allowed"}, src)
		return
	}
	if m.Off < 0 || m.End <= m.Off || m.End > wire.MaxLog {
		p.refused(&wire.Refused{Code: wire.EProto, Why: "want has an impossible range"}, src)
		return
	}
	b, err := p.readLog(m.Author)
	if err != nil || int64(len(b)) < m.End {
		return // we do not hold that much; they will ask someone else
	}
	for off := m.Off; off < m.End; off += wire.ChunkSize {
		end := min(off+wire.ChunkSize, m.End)
		p.send(ctx, src, wire.Msg{T: "data", Author: m.Author, Off: off, End: m.End, Data: b[off:end]})
	}
}

func (p *Peer) onData(src uint64, m wire.Msg) {
	pd := p.pending[m.Author]
	// Only bytes we asked for, from whom we asked, in order.
	if pd == nil || pd.src != src || m.End != pd.end || m.Off != pd.off+int64(len(pd.buf)) ||
		len(m.Data) == 0 || len(m.Data) > wire.ChunkSize || m.Off+int64(len(m.Data)) > pd.end {
		p.refused(&wire.Refused{Code: wire.EProto, Why: "data nobody asked for"}, src)
		return
	}
	pd.buf = append(pd.buf, m.Data...)
	pd.since = time.Now()
	if pd.off+int64(len(pd.buf)) < pd.end {
		return
	}
	delete(p.pending, m.Author)
	id := m.Author // equals a key of p.pending, which only ever holds verified ids
	if pd.own {
		if shaHex(pd.buf) != pd.sha {
			p.refused(&wire.Refused{Code: wire.EHash, Why: "bytes for my own log do not match my signed hash"}, src)
			return
		}
		p.restoreOwnLog(pd.buf)
		return
	}

	local, err := p.readLog(id)
	if err != nil || int64(len(local)) != pd.off {
		return // the file moved under us; the next round sorts it out
	}
	if shaHex(local, pd.buf) != pd.sha {
		p.refused(&wire.Refused{Code: wire.EHash, Why: "bytes for " + id + " do not match the signed hash"}, src)
		if pd.off > 0 {
			// Our copy may be what is wrong (edited locally). Set it aside
			// and fetch the whole log again next round.
			p.setAside(id)
		}
		return
	}
	f, err := p.root.OpenFile(LogPath(id), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		p.log.Error("cannot write log", "id", id, "err", err.Error())
		return
	}
	_, werr := f.Write(pd.buf)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		p.log.Error("cannot write log", "id", id)
		return
	}
	p.log.Info("synced", "id", id, "bytes", len(pd.buf), "log_len", pd.end)
}
