// roomload puts the load of many computers on a relay and says whether it
// kept up. It runs the same sync code as room, one copy per simulated
// computer, each in its own temporary folder.
//
// Use it on codes nobody is using yet: everything it writes reaches anyone
// else in those rooms.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	mrand "math/rand/v2"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/RKelln/room/internal/keys"
	"github.com/RKelln/room/internal/peer"
)

// computer is one simulated laptop.
type computer struct {
	team, n int
	code    string
	home    string
	dir     string
	id      string

	p    *peer.Peer
	stop context.CancelFunc
	done chan struct{}
	up   atomic.Bool
	n2   int // files written, for names
}

// delivery is one file that one teammate is expected to receive.
type delivery struct {
	phase string
	path  string
	want  []byte
	sent  time.Time
}

type run struct {
	relay string
	all   []*computer
	teams [][]*computer
	drops atomic.Int64

	mu      sync.Mutex
	waiting []delivery
	took    map[string][]time.Duration
	bytes   int64 // file bytes delivered to teammates
}

func main() {
	if err := load(); err != nil {
		fmt.Fprintln(os.Stderr, "roomload:", err)
		os.Exit(1)
	}
}

func load() error {
	relay := flag.String("relay", "", "relay address, ws:// or wss:// (required)")
	codesFile := flag.String("codes", "", "file of team codes the relay accepts, one per line (required)")
	teams := flag.Int("teams", 0, "how many of those codes to use (0 = all)")
	laptops := flag.Int("laptops", 6, "computers in each team")
	minutes := flag.Float64("minutes", 5, "how long the steady work lasts")
	every := flag.Duration("every", 20*time.Second, "how often each computer saves a file, on average")
	starter := flag.Int("starter", 2, "MB of project files each team starts with")
	burst := flag.Int("burst", 5, "MB file each team shares at the same moment (25 at most)")
	flag.Parse()

	if *relay == "" || *codesFile == "" {
		return errors.New("--relay and --codes are both needed")
	}
	if *laptops < 2 || *laptops > 32 || *burst < 0 || *burst > 25 || *starter < 0 || *every < time.Second {
		return errors.New("--laptops is 2 to 32, --burst 0 to 25, --every at least 1s")
	}
	codes, err := readCodes(*codesFile)
	if err != nil {
		return err
	}
	if *teams > 0 && *teams < len(codes) {
		codes = codes[:*teams]
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	fmt.Printf("%d teams of %d: %d computers, relay %s\n", len(codes), *laptops, len(codes)**laptops, *relay)
	fmt.Println("checking that nobody is in these rooms (8s)...")
	if err := empty(ctx, *relay, codes); err != nil {
		return err
	}

	tmp, err := os.MkdirTemp("", "roomload-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	r := &run{relay: *relay, took: map[string][]time.Duration{}}
	for t, code := range codes {
		var team []*computer
		for n := range *laptops {
			base := filepath.Join(tmp, fmt.Sprintf("t%d-c%d", t, n))
			c := &computer{team: t, n: n, code: code, home: filepath.Join(base, "home"), dir: filepath.Join(base, "room")}
			team = append(team, c)
			r.all = append(r.all, c)
		}
		r.teams = append(r.teams, team)
	}
	defer r.stopAll()

	var failed []string
	fail := func(format string, a ...any) {
		s := fmt.Sprintf(format, a...)
		failed = append(failed, s)
		fmt.Println("  PROBLEM:", s)
	}

	// 1. Everyone arrives at once.
	fmt.Println("\n1. everyone connects at once")
	start := time.Now()
	if err := r.startAll(ctx); err != nil {
		return err
	}
	if !r.waitUp(ctx, time.Minute) {
		fail("only %d of %d connected within a minute", r.upCount(), len(r.all))
		if r.upCount() == 0 {
			return errors.New("nothing connected")
		}
	}
	fmt.Printf("  %d of %d connected in %s\n", r.upCount(), len(r.all), round(time.Since(start)))
	// Count lost connections from here on.
	watchCtx, cancelWatch := context.WithCancel(ctx)
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		r.watch(watchCtx)
	}()
	stopWatch := func() {
		cancelWatch()
		<-watched
	}
	defer stopWatch()
	pause(ctx, 8*time.Second) // let them hear each other

	// A relay that has gone makes the later phases pointless.
	gone := func() bool {
		if ctx.Err() != nil || r.upCount() > 0 {
			return false
		}
		pause(ctx, 15*time.Second) // time to reconnect
		return r.upCount() == 0
	}
	lost := errors.New("every connection is gone and stayed gone: the relay or the network is down")

	// 2. Each team gets a project.
	if *starter > 0 && ctx.Err() == nil {
		fmt.Printf("\n2. one computer per team adds %d MB of project files\n", *starter)
		for _, team := range r.teams {
			for range *starter * 16 {
				r.save("starter", team[0], 64<<10)
			}
		}
		r.settle(ctx, "starter", 5*time.Minute, fail)
		if gone() {
			return lost
		}
	}

	// 3. Ordinary work.
	if *minutes > 0 && ctx.Err() == nil {
		fmt.Printf("\n3. %.1f minutes of work: each computer saves a file about every %s\n", *minutes, *every)
		end := time.Now().Add(time.Duration(*minutes * float64(time.Minute)))
		var wg sync.WaitGroup
		for _, c := range r.all {
			wg.Add(1)
			go func() {
				defer wg.Done()
				pause(ctx, mrand.N(*every))
				for time.Now().Before(end) && ctx.Err() == nil {
					size := 2<<10 + mrand.IntN(30<<10)
					if mrand.IntN(50) == 0 {
						size = 1 << 20 // now and then, a picture
					}
					r.save("work", c, size)
					c.logLine()
					pause(ctx, *every/2+mrand.N(*every))
				}
			}()
		}
		for time.Now().Before(end) && ctx.Err() == nil {
			pause(ctx, min(30*time.Second, time.Until(end)))
			if gone() {
				return lost
			}
			fmt.Printf("  %d of %d connected, %d drops so far, %d deliveries outstanding\n",
				r.upCount(), len(r.all), r.drops.Load(), r.outstanding("work"))
		}
		wg.Wait()
		r.settle(ctx, "work", 2*time.Minute, fail)
	}

	// 4. The worst moment: every team shares something big together.
	if *burst > 0 && ctx.Err() == nil {
		fmt.Printf("\n4. every team shares a %d MB file at the same moment\n", *burst)
		for _, team := range r.teams {
			r.save("burst", team[1], *burst<<20)
		}
		r.settle(ctx, "burst", 10*time.Minute, fail)
		if gone() {
			return lost
		}
	}

	// 5. Wifi blinks: everyone drops and comes back together.
	if ctx.Err() == nil {
		fmt.Println("\n5. everyone disconnects, then reconnects at once")
		stopWatch() // these drops are ours
		r.stopAll()
		if err := r.startAll(ctx); err != nil {
			return err
		}
		start = time.Now()
		if !r.waitUp(ctx, time.Minute) {
			fail("only %d of %d reconnected within a minute", r.upCount(), len(r.all))
		}
		fmt.Printf("  %d of %d back in %s\n", r.upCount(), len(r.all), round(time.Since(start)))
		pause(ctx, 8*time.Second)
		for _, team := range r.teams {
			r.save("after", team[0], 8<<10)
		}
		r.settle(ctx, "after", 2*time.Minute, fail)
	}

	if ctx.Err() != nil {
		return errors.New("stopped before the end")
	}
	if n := r.drops.Load(); n > 0 {
		fail("connections dropped %d times while they should have stayed up", n)
	}
	refusals := map[string]int{}
	for _, c := range r.all {
		for k, v := range c.p.Refusals() {
			refusals[k] += v
		}
	}
	fmt.Printf("\nfile data delivered: %.0f MB\n", float64(r.bytes)/(1<<20))
	if len(refusals) > 0 {
		fmt.Println("messages refused by clients, by code:", refusals)
	}
	if len(failed) > 0 {
		fmt.Printf("RESULT: %d problem(s)\n", len(failed))
		for _, f := range failed {
			fmt.Println("  -", f)
		}
		return errors.New("the load test found problems")
	}
	fmt.Println("RESULT: everything arrived and no connection dropped")
	return nil
}

func readCodes(file string) ([]string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var codes []string
	seen := map[string]bool{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if _, err := keys.DeriveRoom(line); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if c := keys.NormalizeCode(line); !seen[c] {
			seen[c] = true
			codes = append(codes, c)
		}
	}
	if len(codes) == 0 {
		return nil, fmt.Errorf("no codes in %s", file)
	}
	return codes, nil
}

// empty checks that the relay accepts every code and that nobody is talking in
// any of those rooms. room repeats itself every 5 seconds.
func empty(ctx context.Context, relay string, codes []string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	errs := make([]error, len(codes))
	var wg sync.WaitGroup
	for i, code := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			room, err := keys.DeriveRoom(code)
			if err != nil {
				errs[i] = err
				return
			}
			ws, _, err := websocket.Dial(ctx, strings.TrimRight(relay, "/")+"/v1/"+room.ID, nil)
			if err != nil {
				errs[i] = fmt.Errorf("code %d: cannot connect (is it in the relay's list?): %w", i+1, err)
				return
			}
			defer ws.CloseNow()
			listen, stop := context.WithTimeout(ctx, 8*time.Second)
			defer stop()
			if _, _, err := ws.Read(listen); err == nil {
				errs[i] = fmt.Errorf("code %d: somebody is already in this room, so nothing was sent", i+1)
			} else if listen.Err() == nil {
				errs[i] = fmt.Errorf("code %d: the relay closed the connection: %w", i+1, err)
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (r *run) startAll(ctx context.Context) error {
	for _, c := range r.all {
		p, err := peer.New(peer.Config{
			Home: c.home, RoomDir: c.dir, Code: c.code,
			Name: fmt.Sprintf("load%dx%d", c.team, c.n), RelayURL: r.relay, Version: "load",
		})
		if err != nil {
			return err
		}
		c.p, c.id = p, p.ID()
	}
	for _, c := range r.all {
		cctx, stop := context.WithCancel(ctx)
		c.stop, c.done = stop, make(chan struct{})
		go func() {
			defer close(c.done)
			c.p.Run(cctx)
		}()
	}
	return nil
}

func (r *run) stopAll() {
	for _, c := range r.all {
		if c.stop != nil {
			c.stop()
		}
	}
	for _, c := range r.all {
		if c.done != nil {
			<-c.done
		}
		c.up.Store(false)
	}
}

func (r *run) upCount() int {
	n := 0
	for _, c := range r.all {
		if c.p.Connected() {
			n++
		}
	}
	return n
}

func (r *run) waitUp(ctx context.Context, limit time.Duration) bool {
	end := time.Now().Add(limit)
	for time.Now().Before(end) && ctx.Err() == nil {
		if r.upCount() == len(r.all) {
			return true
		}
		pause(ctx, 100*time.Millisecond)
	}
	return false
}

// watch counts lost connections.
func (r *run) watch(ctx context.Context) {
	for ctx.Err() == nil {
		for _, c := range r.all {
			now := c.p.Connected()
			if c.up.Swap(now) && !now {
				r.drops.Add(1)
			}
		}
		pause(ctx, 250*time.Millisecond)
	}
}

// arrived removes the deliveries of one phase that have landed.
func (r *run) arrived(phase string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.waiting = slices.DeleteFunc(r.waiting, func(d delivery) bool {
		if d.phase != phase {
			return false
		}
		fi, err := os.Stat(d.path)
		if err != nil || fi.Size() != int64(len(d.want)) {
			return false
		}
		got, err := os.ReadFile(d.path)
		if err != nil || !bytes.Equal(got, d.want) {
			return false
		}
		// The file's own time, so that being checked late does not count.
		r.took[phase] = append(r.took[phase], max(0, fi.ModTime().Sub(d.sent)))
		r.bytes += int64(len(d.want))
		return true
	})
}

func (r *run) outstanding(phase string) int {
	r.arrived(phase)
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, d := range r.waiting {
		if d.phase == phase {
			n++
		}
	}
	return n
}

// stall is how long a phase may go with nothing arriving before it is given up.
const stall = 45 * time.Second

// settle waits for every delivery of a phase, then says how long they took.
func (r *run) settle(ctx context.Context, phase string, limit time.Duration, fail func(string, ...any)) {
	end := time.Now().Add(limit)
	began, said, moved := time.Now(), time.Now(), time.Now()
	left := r.outstanding(phase)
	for left > 0 && time.Now().Before(end) && time.Since(moved) < stall && ctx.Err() == nil {
		pause(ctx, 500*time.Millisecond)
		if now := r.outstanding(phase); now < left {
			left, moved = now, time.Now()
		}
		if time.Since(said) > 15*time.Second {
			said = time.Now()
			fmt.Printf("  still waiting for %d deliveries\n", left)
		}
	}
	r.mu.Lock()
	took := slices.Clone(r.took[phase])
	r.mu.Unlock()
	if left > 0 {
		fail("%s: %d of %d deliveries had not arrived after %s", phase, left, left+len(took), round(time.Since(began)))
	}
	if len(took) == 0 {
		return
	}
	slices.Sort(took)
	at := func(q float64) time.Duration { return took[int(q*float64(len(took)-1))] }
	fmt.Printf("  %d deliveries. Time to reach a teammate: half within %s, 95%% within %s, slowest %s\n",
		len(took), round(at(0.5)), round(at(0.95)), round(took[len(took)-1]))
}

// save writes a new file on one computer and expects it on its teammates.
func (r *run) save(phase string, c *computer, size int) {
	b := make([]byte, size)
	rand.Read(b)
	c.n2++
	rel := filepath.Join("load", fmt.Sprintf("c%d", c.n), fmt.Sprintf("%s-%d.bin", phase, c.n2))
	// Written outside the folder and moved in, so half a file is never shared.
	part := filepath.Join(c.home, "..", "part")
	dst := filepath.Join(c.dir, rel)
	err := os.MkdirAll(filepath.Dir(dst), 0o755)
	if err == nil {
		err = os.WriteFile(part, b, 0o644)
	}
	sent := time.Now()
	if err == nil {
		err = os.Rename(part, dst)
	}
	if err != nil {
		fmt.Println("  cannot write a test file:", err)
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, t := range r.teams[c.team] {
		if t != c {
			r.waiting = append(r.waiting, delivery{phase, filepath.Join(t.dir, rel), b, sent})
		}
	}
}

func (c *computer) logLine() {
	f, err := os.OpenFile(filepath.Join(c.dir, filepath.FromSlash(peer.LogPath(c.id))), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "- %s load test line\n", time.Now().Format("15:04:05"))
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func round(d time.Duration) time.Duration { return d.Round(100 * time.Millisecond) }
