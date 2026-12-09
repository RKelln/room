package relay

// Bug reports: the one thing the relay reads and keeps. A person with a room
// can send a short report about room itself, so people without an account
// anywhere can still tell the organisers. Off unless the operator names a
// file. Reports are plain JSON to the relay (TLS on the way, not end to end).

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	MaxBugBody     = 64 << 10  // one report, attachment included
	maxBugText     = 4000      // what the person wrote
	bugsPerRoom    = 10        // per hour
	bugsPerHour    = 100       // from all rooms together
	maxBugsFile    = 100 << 20 // stop taking reports past this
	bugRoomWindow  = time.Hour
	bugFieldMaxLen = 200
)

// Bug is a report as a client sends it.
type Bug struct {
	Text   string `json:"text"`
	Name   string `json:"name,omitempty"`
	Prog   string `json:"prog,omitempty"`
	OS     string `json:"os,omitempty"`
	State  string `json:"state,omitempty"`  // connected or not, and the last error
	Doctor string `json:"doctor,omitempty"` // a doctor --report, if the person chose to add it
}

// storedBug is a line of the operator's file.
type storedBug struct {
	ID   string    `json:"id"`
	Time time.Time `json:"time"`
	Room string    `json:"room"` // first 8 of the room id, as in the logs
	Bug
}

// EnableBugs makes the relay take reports into path, one JSON line each.
// The file is opened for each report, so it can be moved or deleted while
// the relay runs. Call before serving.
func (r *Relay) EnableBugs(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	f.Close()
	r.bugPath = path
	r.bugTimes = map[string][]time.Time{}
	return nil
}

func (r *Relay) takeBug(w http.ResponseWriter, req *http.Request, roomID string) {
	if r.bugPath == "" {
		http.Error(w, "this relay does not take reports", http.StatusNotFound)
		return
	}
	if req.Method != http.MethodPost {
		http.Error(w, "POST a report", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, MaxBugBody))
	if err != nil {
		http.Error(w, fmt.Sprintf("report too large (over %d KB)", MaxBugBody>>10), http.StatusRequestEntityTooLarge)
		return
	}
	var b Bug
	if json.Unmarshal(body, &b) != nil || !utf8.ValidString(string(body)) {
		http.Error(w, "report is not valid JSON", http.StatusBadRequest)
		return
	}
	b.Text = strings.TrimSpace(b.Text)
	if b.Text == "" || len(b.Text) > maxBugText {
		http.Error(w, fmt.Sprintf("say what happened, in at most %d characters", maxBugText), http.StatusBadRequest)
		return
	}
	for _, s := range []*string{&b.Name, &b.Prog, &b.OS, &b.State} {
		if len(*s) > bugFieldMaxLen {
			*s = strings.ToValidUTF8((*s)[:bugFieldMaxLen], "")
		}
	}
	// The operator reads these in a terminal: no control characters but
	// line breaks and tabs, so a report cannot move a cursor or clear a screen.
	for _, s := range []*string{&b.Text, &b.Name, &b.Prog, &b.OS, &b.State, &b.Doctor} {
		*s = strings.Map(func(r rune) rune {
			if r == '\n' || r == '\t' || !unicode.IsControl(r) {
				return r
			}
			return -1
		}, *s)
	}
	id, err := r.storeBug(roomID, b)
	switch {
	case errors.Is(err, errBugLimit):
		http.Error(w, "too many reports in the last hour; tell a person instead", http.StatusTooManyRequests)
		return
	case err != nil:
		r.log.Error("cannot store a report", "err", err.Error())
		http.Error(w, "the relay could not keep the report; tell a person instead", http.StatusServiceUnavailable)
		return
	}
	r.log.Info("report", "room", short(roomID), "id", id)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintln(w, id)
}

var errBugLimit = errors.New("report limit")

func (r *Relay) storeBug(roomID string, b Bug) (string, error) {
	r.bugMu.Lock()
	defer r.bugMu.Unlock()
	now := time.Now()
	all := 0
	for room, times := range r.bugTimes {
		recent := times[:0]
		for _, t := range times {
			if now.Sub(t) < bugRoomWindow {
				recent = append(recent, t)
			}
		}
		if len(recent) == 0 {
			delete(r.bugTimes, room)
			continue
		}
		r.bugTimes[room] = recent
		all += len(recent)
	}
	recent := r.bugTimes[roomID]
	if len(recent) >= bugsPerRoom || all >= bugsPerHour {
		return "", errBugLimit
	}
	f, err := os.OpenFile(r.bugPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || fi.Size() > maxBugsFile {
		return "", errors.New("report file is full or unreadable")
	}
	var raw [3]byte
	rand.Read(raw[:])
	id := hex.EncodeToString(raw[:])
	line, err := json.Marshal(storedBug{ID: id, Time: now.UTC(), Room: short(roomID), Bug: b})
	if err != nil {
		return "", err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		return "", err
	}
	r.bugTimes[roomID] = append(recent, now)
	return id, nil
}
