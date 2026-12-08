// Package brief holds the text room writes for agents: the short block for a
// project's instruction files and the guide written to room/README.md.
package brief

import (
	_ "embed"
	"encoding/base64"
	"strings"
)

//go:embed block.md
var block string

//go:embed ROOM.md
var guide string

//go:embed now.md
var now string

// extra is rules from whoever built this release, base64 encoded so that they
// can be set when building: see scripts/release.sh.
var extra string

// GuideTitle is the guide's first line, so room never overwrites or removes a
// README.md that is somebody's own.
const GuideTitle = "# Working in this room"

// Start and End mark the block, so leave can remove exactly what join added.
const (
	Start = "<!-- room:start"
	End   = "<!-- room:end -->"
)

// Block is the always-loaded block with the tool path filled in.
func Block(roomCmd string) string { return fill(block, roomCmd) }

// Guide is room/README.md with the tool path filled in.
func Guide(roomCmd string) string {
	s := guide
	if b, err := base64.StdEncoding.DecodeString(extra); err == nil && len(b) > 0 {
		s = strings.TrimRight(s, "\n") + "\n\n## Rules from whoever runs this room\n\n" + strings.TrimSpace(string(b)) + "\n"
	}
	return fill(s, roomCmd)
}

// Now is what join prints for an agent, whose instructions were loaded before
// the block was written.
func Now(roomCmd string) string { return fill(now, roomCmd) }

func fill(s, roomCmd string) string { return strings.ReplaceAll(s, "{{ROOM}}", roomCmd) }
