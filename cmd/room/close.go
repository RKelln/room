package main

// room close: the operator's one line on the relay's server. It appends a
// room id (or * for all) to the file the relay was started with as
// --closed; the relay notices within seconds (internal/relay/closed.go).

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/RKelln/room/internal/keys"
	"github.com/RKelln/room/internal/relay"
)

var hexID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func cmdClose(args []string) error {
	f, rest, err := flags(args, "closed")
	if err != nil {
		return err
	}
	file := f["closed"]
	if file == "" || len(rest) == 0 {
		return errors.New("room close <team code|room id|all> --closed <the file the relay was started with>")
	}
	what := strings.Join(rest, " ")
	id, label := "", ""
	switch {
	case what == "all" || what == "*":
		id, label = "*", "every room"
	case hexID.MatchString(what):
		id, label = what, "room "+what[:8]
	default:
		r, err := keys.DeriveRoom(what)
		if err != nil {
			return fmt.Errorf("%v. Give a team code, a room id from room mint, or all", err)
		}
		id, label = r.ID, "room "+r.ID[:8]
	}
	old, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ids, all, _ := relay.ParseClosed(string(old))
	if all || ids[id] {
		fmt.Printf("%s is already closed in %s. Nothing to do.\n", label, file)
		return nil
	}
	line := id + "  # closed " + time.Now().Format(time.RFC3339) + "\n"
	if len(old) > 0 && !strings.HasSuffix(string(old), "\n") {
		line = "\n" + line
	}
	fh, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := fh.WriteString(line); err != nil {
		fh.Close()
		return err
	}
	if err := fh.Close(); err != nil {
		return err
	}
	fmt.Printf("Closed %s. A relay started with --closed %s ends its connections within a few seconds, and its laptops stop. To undo, delete that line; laptops that already stopped need room join again.\n", label, file)
	return nil
}
