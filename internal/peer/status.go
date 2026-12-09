package peer

// room status, ask and claim. Asks and claims are log lines of a fixed
// form, so they sync, attribute and survive like any other line. Status reads
// the room folder and ~/.room and keeps a cursor so each run shows only what
// is new. Its output is for agents: plain text, stable shape, at most 40 lines.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/RKelln/room/internal/keys"
	"github.com/RKelln/room/internal/safepath"
	"github.com/RKelln/room/internal/wire"
)

const (
	statusMaxLines = 40
	liveStale      = 15 * time.Second
	progsFresh     = 8 * time.Hour
)

// Live is what the running process says about itself, rewritten every scan.
type Live struct {
	Time      time.Time         `json:"time"`
	PID       int               `json:"pid"`
	Version   string            `json:"version,omitempty"`
	Connected bool              `json:"connected"`
	LastError string            `json:"last_error,omitempty"` // why the last connection failed or ended
	Online    int               `json:"online"`               // teammates' machines heard from recently
	Waiting   int               `json:"waiting"`              // incoming files not yet applied
	Skipped   int               `json:"skipped"`
	NotShared []string          `json:"not_shared,omitempty"` // files a person might expect to arrive, and why they do not
	Synced    bool              `json:"synced"`               // caught up with the team since starting
	FileError string            `json:"file_error,omitempty"`
	Rejoining bool              `json:"rejoining,omitempty"` // room/ came back; not sharing from it until caught up
	Blocked   string            `json:"blocked,omitempty"`   // a teammate's version that could not be put in place (open in another program?)
	Progs     map[string]string `json:"progs,omitempty"`     // teammate id -> their program version, from signed manifests
}

func (p *Peer) writeLive() {
	online := 0
	for _, t := range p.heard {
		if time.Since(t) < 3*p.cfg.AnnounceEvery {
			online++
		}
	}
	p.mu.Lock()
	l := Live{Time: time.Now(), PID: os.Getpid(), Version: p.cfg.Version, Connected: p.connected, LastError: p.lastErr, Online: online, Waiting: len(p.incoming), Skipped: len(p.skipped), FileError: p.fileErr, Synced: p.synced && p.connected, Rejoining: p.rejoining && !p.synced, Blocked: p.blocked, NotShared: notable(p.skipped)}
	p.mu.Unlock()
	for id, s := range p.man {
		// Seq is the clock when it was signed: someone gone for hours is not named.
		if id != p.id && s.m.Prog != "" && time.Since(time.UnixMilli(s.m.Seq)) < progsFresh {
			if l.Progs == nil {
				l.Progs = map[string]string{}
			}
			l.Progs[id] = s.m.Prog
		}
	}
	b, _ := json.Marshal(l)
	path := filepath.Join(p.cfg.Home, "live.json")
	if os.WriteFile(path+".tmp", b, 0o600) == nil {
		os.Rename(path+".tmp", path)
	}
}

// notable picks the skipped files worth telling a person about: not the ones
// that are never shared or that the team chose to ignore.
func notable(skipped map[string]string) []string {
	var out []string
	for path, why := range skipped {
		if why != neverShared && why != ignoredByRule {
			out = append(out, "room/"+path+": "+why)
		}
	}
	sort.Strings(out)
	return out[:min(len(out), 5)]
}

// LogLine is one parsed line of someone's log.
type LogLine struct {
	Author string // id, from the file name
	Time   string // HH:MM
	Who    string // name or name/agent
	Text   string
}

var (
	lineRE  = regexp.MustCompile(`^- (\d\d:\d\d) \[([^\]]*)\] (.*)$`)
	askRE   = regexp.MustCompile(`^ask (` + tagPat + `): (.*)$`)
	reRE    = regexp.MustCompile(`(?i)\bre:? (` + tagPat + `)\b`)
	claimRE = regexp.MustCompile(`^(claim|release) (.+)$`)
)

func (l LogLine) String() string { return fmt.Sprintf("%s [%s] %s", l.Time, l.Who, l.Text) }

// readLogs returns every log in the room, by author id, each line parsed.
func readLogs(roomDir string) map[string][]LogLine {
	out := map[string][]LogLine{}
	entries, _ := os.ReadDir(filepath.Join(roomDir, "log"))
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".md")
		if !ok || !keys.ValidID(id) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(roomDir, "log", e.Name()))
		if err != nil {
			continue
		}
		for _, s := range strings.Split(string(b), "\n") {
			if m := lineRE.FindStringSubmatch(s); m != nil {
				out[id] = append(out[id], LogLine{Author: id, Time: m[1], Who: CleanLine(m[2]), Text: CleanLine(m[3])})
			}
		}
	}
	return out
}

// Ask appends an ask to id's log and returns its tag, e.g. "#amira-2".
func Ask(roomDir, id, name, who, text string, now time.Time) (string, error) {
	if CleanLine(text) == "" {
		return "", errors.New("say what you are asking: room ask \"question\"")
	}
	logs := readLogs(roomDir)
	tag := nextTag(logs, name)
	return tag, AppendLog(roomDir, id, who, "ask "+tag+": "+text, now)
}

// ResolveFolder turns a folder someone typed into a room-relative path: an
// absolute path, a path from where they stand (cwd), or one already relative
// to the room ("app/map", "room/app/map").
func ResolveFolder(roomDir, cwd, s string) (string, error) {
	s = strings.TrimSpace(s)
	abs := s
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(cwd, s)
	}
	if rel, err := filepath.Rel(roomDir, abs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return CleanFolder(filepath.ToSlash(rel))
	}
	if filepath.IsAbs(s) {
		return "", fmt.Errorf("%s is outside the room folder (%s)", s, roomDir)
	}
	return CleanFolder(s)
}

// CleanFolder turns a room-relative folder ("room/app/map/", "./app/map")
// into its plain form, or an error saying what is wrong.
func CleanFolder(s string) (string, error) {
	const example = "name a folder inside room/, for example: room claim room/app/map"
	s = strings.ReplaceAll(strings.TrimSpace(s), `\`, "/")
	if strings.HasPrefix(s, "/") {
		return "", fmt.Errorf("%q is an absolute path; %s", s, example)
	}
	s = strings.TrimPrefix(s, "./")
	s, _ = cutRoom(strings.TrimRight(s, "/"))
	s = strings.Trim(s, "/")
	if s == "" || s == "." {
		return "", errors.New(example)
	}
	s = pathpkg.Clean(s)
	if err := safepath.Check(s); err != nil {
		return "", fmt.Errorf("%q cannot be claimed: %v", s, err)
	}
	return s, nil
}

// Claim records (or releases) soft ownership of a folder: a line in id's log,
// and a line under "Who owns what" in page.md.
func Claim(roomDir, id, name, who, folder string, release bool, now time.Time) error {
	verb := "claim"
	if release {
		verb = "release"
	}
	if err := AppendLog(roomDir, id, who, verb+" room/"+folder, now); err != nil {
		return err
	}
	if err := updateOwnersOnPage(roomDir, folder, name, release); err != nil {
		return fmt.Errorf("logged, but room/page.md could not be updated (%v). Close it if it is open in an editor, then run the same claim again", err)
	}
	return nil
}

// Others returns who else claims folder.
func Others(roomDir, folder, name string) []string {
	var out []string
	for _, n := range owners(readLogs(roomDir))[folder] {
		if !strings.EqualFold(n, name) {
			out = append(out, n)
		}
	}
	return out
}

const ownersHeading = "## Who owns what"

// ownerLine matches the lines claim writes (and the older form without room/).
var ownerLine = regexp.MustCompile(`^- (room/[^:]+|[^ :]+/): \S`)

// updateOwnersOnPage edits page.md in place. Anyone may edit the page, so it
// touches only its own lines: they stay together, and a new list goes after
// whatever the team has written under the heading.
func updateOwnersOnPage(roomDir, folder, name string, release bool) error {
	path := filepath.Join(roomDir, "page.md")
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	eol := "\n"
	if strings.Contains(string(b), "\r\n") {
		eol = "\r\n"
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	full := RoomPath(roomDir, folder)
	line := fmt.Sprintf("- %s: %s", full, name)
	// The same claim in any form it has been written.
	same := map[string]bool{}
	for _, f := range []string{"room/" + folder + "/", "room/" + folder, folder + "/"} {
		same[strings.ToLower("- "+f+": "+name)] = true
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if text == "" {
		lines = nil
	}
	save := func(lines []string) error { return writeAtomic(path, strings.Join(lines, eol)+eol) }
	at := -1
	for i, l := range lines {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(l)), strings.ToLower(ownersHeading)) {
			at = i
			break
		}
	}
	if at < 0 {
		if release {
			return nil
		}
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		return save(append(lines, ownersHeading, "", line))
	}
	end := len(lines)
	for i := at + 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "# ") || strings.HasPrefix(lines[i], "## ") {
			end = i
			break
		}
	}
	var section []string
	for _, l := range lines[at+1 : end] {
		if same[strings.ToLower(strings.TrimSpace(l))] {
			continue // drop it; re-added below if claiming
		}
		section = append(section, l)
	}
	if !release {
		mine, last := -1, -1 // the last line claim wrote, and the last with any text
		for i, l := range section {
			if ownerLine.MatchString(l) {
				mine = i
			}
			if strings.TrimSpace(l) != "" {
				last = i
			}
		}
		insert := func(i int, add ...string) {
			section = append(section[:i], append(add, section[i:]...)...)
		}
		switch {
		case mine >= 0:
			insert(mine+1, line)
		case last >= 0:
			insert(last+1, "", line)
		default:
			section = []string{"", line}
			if end < len(lines) {
				section = append(section, "")
			}
		}
	}
	out := append(append(append([]string{}, lines[:at+1]...), section...), lines[end:]...)
	return save(out)
}

func writeAtomic(path, content string) error {
	tmp := filepath.Join(filepath.Dir(path), fmt.Sprintf(".room-%d.tmp", time.Now().UnixNano()))
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

type cursor struct {
	Logs  map[string]int   `json:"logs"`  // author id -> lines already shown
	Files map[string]int64 `json:"files"` // path -> seq already shown (0 = deleted)
	When  time.Time        `json:"when"`
}

type fileInfo struct {
	v      wire.FileVer
	author string
}

func readHeads(home string) map[string]fileInfo {
	out := map[string]fileInfo{}
	b, err := os.ReadFile(filepath.Join(home, "state.json"))
	if err != nil {
		return out
	}
	var st stateFile
	if json.Unmarshal(b, &st) != nil {
		return out
	}
	for path, h := range st.Files {
		var v wire.FileVer
		if h == nil || json.Unmarshal(h.Env.Payload, &v) != nil || v.Path != path {
			continue
		}
		out[path] = fileInfo{v, keys.ID(v.Name, h.Env.Pub)}
	}
	return out
}

// owners maps folder -> names claiming it, from every log in order.
func owners(logs map[string][]LogLine) map[string][]string {
	claims := map[string]map[string]string{} // folder -> author -> name
	released := map[string]bool{}            // folder + name
	for _, id := range sortedIDs(logs) {
		last := map[string]bool{} // folder -> this author's latest word is "claim"
		for _, l := range logs[id] {
			m := claimRE.FindStringSubmatch(l.Text)
			// "release notes are done" is a sentence, not a release.
			if m == nil || strings.Contains(m[2], " ") && !strings.HasPrefix(m[2], "room/") {
				continue
			}
			folder, err := CleanFolder(m[2])
			if err != nil {
				continue
			}
			last[folder] = m[1] == "claim"
		}
		name := nameIn(logs, id)
		for folder, claimed := range last {
			if !claimed {
				released[folder+"\x00"+strings.ToLower(name)] = true
				continue
			}
			if claims[folder] == nil {
				claims[folder] = map[string]string{}
			}
			claims[folder][id] = name
		}
	}
	out := map[string][]string{}
	for folder, by := range claims {
		have := map[string]bool{}
		for _, id := range sortedKeys(by) {
			name := by[id]
			key := strings.ToLower(name)
			// A release also frees what the same person claimed before they
			// left and joined again, which gave them a new key and id.
			if released[folder+"\x00"+key] && !stillClaims(logs[id], folder) || have[key] {
				continue
			}
			have[key] = true
			out[folder] = append(out[folder], name)
		}
		sort.Strings(out[folder])
		if len(out[folder]) == 0 {
			delete(out, folder)
		}
	}
	return out
}

// stillClaims reports whether this log claimed folder after the others with
// its name released it. Log times are only to the minute, so a claim counts as
// old unless a later line of the same log says otherwise.
func stillClaims(lines []LogLine, folder string) bool {
	for _, l := range lines {
		if l.Text == "release room/"+folder {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedIDs(logs map[string][]LogLine) []string {
	out := make([]string, 0, len(logs))
	for id := range logs {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// ownerOf returns the claimed folder that contains path, the deepest one.
func ownerOf(path string, own map[string][]string) (string, []string) {
	for dir := path; dir != "."; dir = pathpkg.Dir(dir) {
		if names, ok := own[dir]; ok {
			return dir, names
		}
	}
	return "", nil
}

// Summary is what is in the room on this machine: shared files.
func Summary(home string) (files int) {
	for _, f := range readHeads(home) {
		if !f.v.Deleted {
			files++
		}
	}
	return files
}

func hhmm(ms int64) string { return time.UnixMilli(ms).Format("15:04") }

// cursorFile is where a reader's place is kept: the person's in cursor.json,
// each agent's (or each chat's, "tool-xxxxxxxx") in its own file, so one
// reading does not use up the other's news.
func cursorFile(home, reader string) string {
	if reader == "" {
		return filepath.Join(home, "cursor.json")
	}
	return filepath.Join(home, "cursor-"+reader+".json")
}

// Status prints what changed since this reader last called it on this
// machine, and moves that reader's cursor on. reader is "" for the person or
// a cleaned agent label. roomCmd is how to name the tool in advice ("room",
// or a full path).
func Status(home, roomDir, myID, reader, roomCmd string, now time.Time) (string, error) {
	var cur cursor
	first := true
	curPath := cursorFile(home, reader)
	if b, err := os.ReadFile(curPath); err == nil && json.Unmarshal(b, &cur) == nil {
		first = false
	}
	if cur.Logs == nil {
		cur.Logs = map[string]int{}
	}
	if cur.Files == nil {
		cur.Files = map[string]int64{}
	}

	// Header: is anything arriving?
	var header []string
	var live Live
	lb, lerr := os.ReadFile(filepath.Join(home, "live.json"))
	running := lerr == nil && json.Unmarshal(lb, &live) == nil && now.Sub(live.Time) <= liveStale && ProcessAlive(live.PID)
	switch {
	case !running:
		header = append(header, fmt.Sprintf("room is not running on this machine, so teammates' changes are not arriving. Start it with: %s run", roomCmd))
	case !live.Connected:
		header = append(header, fmt.Sprintf("room is running but not connected to the relay; working from the local copy. If it lasts, run: %s doctor", roomCmd))
	default:
		s := fmt.Sprintf("room: connected, %s online", computers(live.Online))
		if live.Waiting > 0 {
			s += fmt.Sprintf(", %d file(s) still arriving", live.Waiting)
		}
		header = append(header, s+".")
	}
	if seen, ok := lastSeen(home); ok && !live.Connected && now.Sub(seen) > DefaultRetireAfter {
		header = append(header, fmt.Sprintf("This room has not been reached since %s. If it is over, your person can run: %s leave (your files stay).", seen.Format("Jan 2"), roomCmd))
	}
	if live.FileError != "" {
		header = append(header, "not sharing: "+live.FileError)
	} else if running && live.Rejoining {
		header = append(header, "room/ came back, so nothing in it is shared until room has compared it with a teammate's copy. That happens once a teammate who has the team's files is online; any copy here that differs is kept in room/history/. Wait to edit files in room/ until this line goes.")
	}
	if running && live.Blocked != "" {
		header = append(header, fmt.Sprintf("waiting to put the team's version of %s in place: close it if it is open.", "room/"+CleanLine(live.Blocked)))
	}
	for _, s := range live.NotShared[:min(len(live.NotShared), 3)] {
		header = append(header, "not shared from this computer: "+CleanLine(s))
	}

	logs := readLogs(roomDir)
	if running && len(live.Progs) > 0 {
		header = append(header, versionNotes(live.Version, live.Progs, logs, roomCmd)...)
	}
	own := owners(logs)
	myName := nameIn(logs, myID)
	mine := 0
	for _, f := range sortedFolders(own) {
		if mine < 3 && hasName(own[f], myName) {
			if note := Unshared(roomDir, f); note != "" {
				header = append(header, note)
				mine++
			}
		}
	}

	// Asks: open means nobody has written "re #tag" (or "done #tag") anywhere.
	answered := doneTags(logs)
	for _, lines := range logs {
		for _, l := range lines {
			if taskRE.MatchString(l.Text) {
				continue // a task's text may mention a tag; it answers nothing
			}
			for _, m := range reRE.FindAllStringSubmatch(l.Text, -1) {
				answered[canon(m[1])] = true
			}
		}
	}
	tasks := readTasks(logs)
	seenAt := map[string]int{} // each log's place before this reading
	for id := range logs {
		seenAt[id] = cur.Logs[id]
	}
	var asks []LogLine
	var collisions, undone, stale, fresh []LogLine
	newAsks := 0
	ids := make([]string, 0, len(logs))
	for id := range logs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		lines := logs[id]
		seen := min(cur.Logs[id], len(lines))
		for i, l := range lines {
			if m := askRE.FindStringSubmatch(l.Text); m != nil && !answered[canon(m[1])] {
				asks = append(asks, l)
				if i >= seen {
					newAsks++
				}
			}
			if i < seen {
				continue
			}
			switch {
			case strings.HasPrefix(l.Text, "collision: "):
				collisions = append(collisions, l)
			case id == myID && strings.HasPrefix(l.Text, "undone: "):
				undone = append(undone, l) // a teammate's sees it as a log line
			case id == myID && strings.HasPrefix(l.Text, "out of date: "):
				stale = append(stale, l)
			case id == myID, askRE.MatchString(l.Text):
				// my own notes I know about; asks are listed above
			case taskRE.MatchString(l.Text):
				// listed with the tasks
			default:
				fresh = append(fresh, l)
			}
		}
		cur.Logs[id] = len(lines)
	}
	sort.SliceStable(fresh, func(i, j int) bool { return fresh[i].Time < fresh[j].Time })
	sort.SliceStable(collisions, func(i, j int) bool { return collisions[i].Time < collisions[j].Time })
	sort.SliceStable(undone, func(i, j int) bool { return undone[i].Time < undone[j].Time })
	sort.SliceStable(stale, func(i, j int) bool { return stale[i].Time < stale[j].Time })

	// Files changed by others since last time.
	heads := readHeads(home)
	var changed []string
	live2 := 0
	paths := make([]string, 0, len(heads))
	for p := range heads {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		f := heads[p]
		if !f.v.Deleted {
			live2++
		}
		was, known := cur.Files[p]
		now := f.v.Seq
		if f.v.Deleted {
			now = 0
		}
		cur.Files[p] = now
		if first || (known && was == now) || (!known && f.v.Deleted) || f.author == myID {
			continue
		}
		var s string
		by := nameIn(logs, f.author)
		switch {
		case f.v.Deleted:
			s = fmt.Sprintf("room/%s  deleted by %s at %s", p, by, hhmm(f.v.Seq))
		case !known || was == 0:
			s = fmt.Sprintf("room/%s  new, by %s at %s", p, by, hhmm(f.v.Seq))
		default:
			s = fmt.Sprintf("room/%s  changed by %s at %s", p, by, hhmm(f.v.Seq))
		}
		if folder, names := ownerOf(p, own); folder != "" && !(len(names) == 1 && strings.EqualFold(names[0], by)) {
			s += fmt.Sprintf("  (%s is %s's)", RoomPath(roomDir, folder), strings.Join(names, " and "))
		}
		changed = append(changed, s)
	}
	for p := range cur.Files {
		if _, ok := heads[p]; !ok {
			delete(cur.Files, p)
		}
	}

	// Compose, within the line budget, most important first.
	var out []string
	out = append(out, header...)
	budget := func() int { return statusMaxLines - len(out) - 2 } // keep room for owners and the footer
	// Each section has a cap so one busy kind of news cannot hide the others;
	// the log lines, last, get whatever is left.
	section := func(title string, items []string, limit int, keepNewest bool, more string) {
		room := min(budget(), limit+1) - 1 // the title takes a line
		n := len(items)
		if n > room {
			n = room - 1 // and so does "... and N more"
		}
		if n < 1 {
			return
		}
		shown := items[:n]
		if keepNewest {
			shown = items[len(items)-n:]
		}
		out = append(out, title)
		for _, s := range shown {
			out = append(out, "  "+s)
		}
		if n < len(items) {
			out = append(out, fmt.Sprintf("  ... and %d more. %s", len(items)-n, more))
		}
	}
	strs := func(ls []LogLine) []string {
		s := make([]string, len(ls))
		for i, l := range ls {
			s[i] = l.String()
		}
		return s
	}
	// Tasks: the person's own in full, new ones first; of the rest, only the
	// new ones, so a long list does not crowd out the news.
	var forMe, forMeOld, newOther []string
	otherOpen := 0
	myPlain := plainOf(myID)
	for _, t := range tasks {
		if t.Done {
			continue
		}
		isNew := first || t.index >= seenAt[t.author]
		switch {
		case isFor(t, myName, myPlain) && isNew:
			forMe = append(forMe, t.String())
		case isFor(t, myName, myPlain):
			forMeOld = append(forMeOld, t.String())
		default:
			otherOpen++
			if isNew && t.author != myID {
				newOther = append(newOther, t.String())
			}
		}
	}
	newTasks := len(newOther)
	for _, t := range tasks {
		if !t.Done && isFor(t, myName, myPlain) && t.author != myID && t.index >= seenAt[t.author] {
			newTasks++
		}
	}
	forMe = append(forMe, forMeOld...)
	if !first && len(collisions)+len(undone)+len(stale)+newAsks+newTasks+len(changed)+len(fresh) == 0 {
		since := "last time"
		if !cur.When.IsZero() {
			since = cur.When.Format("15:04")
		}
		out = append(out, "nothing new since "+since+".")
	}
	if first {
		who := "on this machine"
		switch {
		case strings.Contains(reader, "-"): // one chat of a tool
			who = "in this chat"
		case reader != "":
			who = "by an AI tool on this machine"
		}
		out = append(out, fmt.Sprintf("first status %s: %d shared files, %d logs. From now on this lists only what is new.", who, live2, len(logs)))
	}
	section("collisions (read both versions, merge into one file, then log \"merged <file>\"):", strs(collisions), 6, true, "Read room/log/.")
	section("out-of-date copies set aside when room caught up (the team's version is in place; nothing to merge, unless your person edited the copy here after room/ came back):", strs(stale), 3, true, "Read room/log/.")
	section("your work undone by a teammate (tell your person; if it was a mistake, copy yours back from room/history/):", strs(undone), 6, true, "Read room/log/.")
	section(fmt.Sprintf("tasks for %s (tell your person; when they say one is finished: %s done --agent ai <tag> \"where it is\"):", myName, roomCmd), forMe, 6, false, fmt.Sprintf("Run: %s task", roomCmd))
	var askLines []string
	for _, a := range asks {
		m := askRE.FindStringSubmatch(a.Text)
		askLines = append(askLines, fmt.Sprintf("%s %s [%s] %s", canon(m[1]), a.Time, a.Who, m[2]))
	}
	section(fmt.Sprintf("open asks (tell your person; answer only with what they say: %s log --agent ai \"re <tag>: answer\"):", roomCmd), askLines, 8, false, "Read room/log/.")
	section(fmt.Sprintf("new open tasks (if your person says they will do one: %s take --agent ai <tag>):", roomCmd), newOther, 6, false, fmt.Sprintf("Run: %s task", roomCmd))
	if rest := otherOpen - len(newOther); rest > 0 && budget() > 0 {
		out = append(out, fmt.Sprintf("%d other open task(s), not new; the full list: %s task", rest, roomCmd))
	}
	if !first {
		section("files changed by teammates:", changed, 10, false, "List room/ to see them all.")
	}
	if first && len(fresh) > 10 {
		fresh = fresh[len(fresh)-10:]
	}
	section("new log lines:", strs(fresh), statusMaxLines, true, "Read room/log/ for the rest.")

	if len(own) > 0 {
		var parts []string
		for _, f := range sortedFolders(own) {
			parts = append(parts, RoomPath(roomDir, f)+" "+strings.Join(own[f], " and "))
		}
		out = append(out, clip("owners: "+strings.Join(parts, "; "), 300))
	}

	cur.When = now
	if b, err := json.Marshal(cur); err == nil {
		if os.WriteFile(curPath+".tmp", b, 0o600) == nil {
			os.Rename(curPath+".tmp", curPath)
		}
	}
	return strings.Join(out, "\n") + "\n", nil
}

func computers(n int) string {
	if n == 1 {
		return "1 teammate computer"
	}
	return fmt.Sprintf("%d teammate computers", n)
}

func sortedFolders(own map[string][]string) []string {
	out := make([]string, 0, len(own))
	for f := range own {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

func hasName(names []string, name string) bool {
	for _, n := range names {
		if strings.EqualFold(n, name) {
			return true
		}
	}
	return false
}

// clip shortens s to n characters without cutting one in half.
func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-3]) + "..."
	}
	return s
}
