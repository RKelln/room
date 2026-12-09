package main

// Retiring: when a room is over, room stops, takes back what it wrote into
// the project for AI tools, and does not start again until someone joins. It
// deletes nothing of the person's: not room/, not their own text. It keeps
// its line in git's exclude file (and the record of it), because room/ still
// holds teammates' files and logs; room leave is the full cleanup.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/RKelln/room/internal/peer"
)

func closedPath() string { return filepath.Join(home(), "closed") }

// closedNote is the sentence saying this room is over, or "".
func closedNote() string {
	b, err := os.ReadFile(closedPath())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func closedSentence(c config, why error) string {
	what := "This room has been closed"
	if errors.Is(why, peer.ErrStale) {
		what = fmt.Sprintf("room has not reached its relay for %d days", int(peer.DefaultRetireAfter/(24*time.Hour)))
	}
	return fmt.Sprintf("%s, so room has stopped and removed its instructions for AI tools. Nothing of yours was deleted: your files are in %s. (To use it again, run room join with a team code.)", what, c.Dir)
}

func retire(c config, why error) error {
	if err := os.WriteFile(closedPath(), []byte(closedSentence(c, why)+"\n"), 0o600); err != nil {
		return err
	}
	removeBrief(c)
	os.RemoveAll(filepath.Join(home(), "staging"))
	return nil
}
