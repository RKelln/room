package main

// room bug: tell whoever runs the relay that room itself misbehaved, with no
// account anywhere. The report is shown in full first; nothing is sent until
// the person says so. The relay operator can read it (it is not end to end
// encrypted like the room), which the screen says.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/RKelln/room/internal/keys"
	"github.com/RKelln/room/internal/peer"
	"github.com/RKelln/room/internal/relay"
)

func cmdBug(args []string) error {
	var send, doctor bool
	var rest []string
	for _, a := range args {
		n, _, hasValue := cutFlag(a, "send", "doctor")
		if n != "" && hasValue {
			return fmt.Errorf("--%s takes no value: leave it out to not %s", n, n)
		}
		switch n {
		case "send":
			send = true
		case "doctor":
			doctor = true
		default:
			rest = append(rest, a)
		}
	}
	label, _, rest, err := agentArgs(rest)
	if err != nil {
		return err
	}
	c, err := loadConfig()
	if err != nil {
		return fmt.Errorf("%w (a report goes through the team's relay, so it needs a room; until then, tell a person)", err)
	}
	text := strings.TrimSpace(strings.Join(rest, " "))
	if text == "" {
		return fmt.Errorf(`say what went wrong with room: %s bug%s "status says not connected since 2 p.m."`, roomCmd(), agentFlag(label))
	}
	if len(text) > 4000 {
		return errors.New("that is long for a report: keep it under 4000 characters")
	}
	b := relay.Bug{Text: text, Name: c.Display, Prog: version, OS: runtime.GOOS + "/" + runtime.GOARCH, State: liveState()}
	if label != "" {
		b.Name += "/" + label
	}
	var docLines, allLines int
	var docAge time.Duration
	if doctor {
		path := filepath.Join(home(), "doctor-report.txt")
		db, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("there is no doctor report yet. Run %s doctor --report first, then this again", roomCmd())
		}
		b.Doctor = string(db)
		fitDoctor(&b)
		docLines, allLines = strings.Count(b.Doctor, "\n"), strings.Count(string(db), "\n")
		if fi, err := os.Stat(path); err == nil {
			docAge = time.Since(fi.ModTime()).Round(time.Minute)
		}
	}

	host := c.Relay
	if u, err := url.Parse(c.Relay); err == nil && u.Host != "" {
		host = u.Host
	}
	fmt.Printf("This report would go to whoever runs the relay (%s), so they can fix room.\n", host)
	fmt.Println("They can read all of it: it is not encrypted like the room. It never holds the team code or keys.")
	fmt.Println()
	fmt.Println("  what happened: " + peer.CleanLine(b.Text))
	fmt.Println("  from:          " + peer.CleanLine(b.Name))
	fmt.Println("  program:       room " + b.Prog + " on " + b.OS)
	fmt.Println("  state:         " + peer.CleanLine(b.State))
	if doctor {
		which := fmt.Sprintf("all %d lines", docLines)
		if docLines < allLines {
			which = fmt.Sprintf("the last %d of %d lines", docLines, allLines)
		}
		fmt.Printf("  doctor report: %s of %s (written %s ago), which hold the shared folder's path and the names of files in room/\n", which, filepath.Join(home(), "doctor-report.txt"), docAge)
	}
	fmt.Println()

	if !send {
		ask := fmt.Sprintf("Nothing sent. To send it, run the same command again with --send added: %s bug%s --send%s \"...\"\n", roomCmd(), agentFlag(label), map[bool]string{true: " --doctor"}[doctor])
		if label != "" {
			ask += "First show this to your person, and add --send only if they say send it.\n"
		}
		if !isTerminal(os.Stdin) {
			fmt.Print(ask)
			return nil
		}
		fmt.Print("Send it? Type y and press Enter (anything else cancels): ")
		ans, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && ans == "" { // no one to answer (an agent's command): /dev/null looks like a terminal
			fmt.Print("\n" + ask)
			return nil
		}
		if a := strings.ToLower(strings.TrimSpace(ans)); a != "y" && a != "yes" {
			fmt.Println("Not sent.")
			return nil
		}
	}
	room, err := keys.DeriveRoom(c.Code)
	if err != nil {
		return err
	}
	id, err := sendBug(c.Relay, room.ID, b)
	if err != nil {
		return err
	}
	fmt.Printf("Sent. Its number is %s, if someone asks.\n", id)
	return nil
}

// fitDoctor trims the attached report from the front until the whole report
// fits the relay's limit once quoted; the end of room.log matters most.
func fitDoctor(b *relay.Bug) {
	for enc, _ := json.Marshal(b); len(enc) > relay.MaxBugBody-1024; enc, _ = json.Marshal(b) {
		b.Doctor = strings.ToValidUTF8(b.Doctor[min(len(b.Doctor), 4<<10):], "")
	}
}

// liveState is one line on how this computer's room is doing.
func liveState() string {
	l, ok := readLive()
	switch {
	case !ok || time.Since(l.Time) > 15*time.Second:
		return "not running"
	case !l.Connected:
		return "not connected: " + l.LastError
	default:
		return fmt.Sprintf("connected, %d teammate computer(s) online, %d file(s) waiting", l.Online, l.Waiting)
	}
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// bugURL turns the relay's WebSocket address into the report address.
func bugURL(relayURL, roomID string) (string, error) {
	u, err := url.Parse(strings.TrimRight(relayURL, "/"))
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "wss":
		u.Scheme = "https"
	case "ws":
		u.Scheme = "http"
	default:
		return "", fmt.Errorf("the relay address %s is not ws:// or wss://", relayURL)
	}
	u.Path += "/v1/" + roomID + "/bug"
	return u.String(), nil
}

func sendBug(relayURL, roomID string, b relay.Bug) (string, error) {
	u, err := bugURL(relayURL, roomID)
	if err != nil {
		return "", err
	}
	body, _ := json.Marshal(b)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("could not reach the relay (%v); tell a person instead", err)
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
	said := peer.CleanLine(string(answer))
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNotFound && !strings.Contains(said, "report") {
			said = "this relay does not take reports (it may be an older one)"
		}
		if said == "" {
			said = resp.Status
		}
		return "", fmt.Errorf("not sent: the relay said %q. Tell a person instead", said)
	}
	return said, nil
}
