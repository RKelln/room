package peer

import (
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/RKelln/room/internal/keys"
)

const maxLineLen = 500

// TooLong reports whether a log line would be cut.
func TooLong(s string) bool { return len([]rune(s)) > maxLineLen }

// Answers returns the ask tags a line answers, split into those that exist in
// the room and those that do not.
func Answers(roomDir, text string) (found, unknown []string) {
	asked := map[string]bool{}
	for _, lines := range readLogs(roomDir) {
		for _, l := range lines {
			if m := askRE.FindStringSubmatch(l.Text); m != nil {
				asked[canon(m[1])] = true
			}
		}
	}
	logs := readLogs(roomDir)
	for _, m := range reRE.FindAllStringSubmatch(text, -1) {
		tag := canon(m[1])
		if asked[tag] {
			found = append(found, tag)
			continue
		}
		// Without a "#", "re: covid-19" is prose. Only a tag that starts with
		// someone's name here, or was written with "#", looks meant.
		meant := strings.HasPrefix(m[1], "#")
		for id := range logs {
			meant = meant || nameOf(tag) == plainOf(id)
		}
		if meant {
			unknown = append(unknown, tag)
		}
	}
	return found, unknown
}

// CleanLine makes text safe to store and to print in a terminal: one line,
// no control or escape characters, bounded length.
func CleanLine(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			r = ' '
		}
		if unicode.IsControl(r) || !unicode.IsPrint(r) && r != ' ' {
			continue
		}
		b.WriteRune(r)
		if n++; n >= maxLineLen {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

// AppendLog adds one line to id's log in roomDir. who is the name shown in
// brackets, e.g. "amira" or "amira/claude-code". The running peer notices the
// change on its next scan; no connection to it is needed.
func AppendLog(roomDir, id, who, text string, now time.Time) error {
	if !keys.ValidID(id) {
		return fmt.Errorf("bad id %q", id)
	}
	text = CleanLine(text)
	if text == "" {
		return fmt.Errorf("nothing to log")
	}
	root, err := os.OpenRoot(roomDir)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.OpenFile(LogPath(id), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	line := fmt.Sprintf("- %s [%s] %s\n", now.Format("15:04"), CleanLine(who), text)
	_, werr := f.WriteString(line)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}
