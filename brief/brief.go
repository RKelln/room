// Package brief holds the text room writes for agents: the short block for a
// project's instruction files and the guide written to room/README.md.
package brief

import (
	_ "embed"
	"strings"
)

//go:embed block.md
var block string

//go:embed ROOM.md
var guide string

//go:embed now.md
var now string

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
func Guide(roomCmd string) string { return fill(guide, roomCmd) }

// Now is what join prints for an agent, whose instructions were loaded before
// the block was written.
func Now(roomCmd string) string { return fill(now, roomCmd) }

func fill(s, roomCmd string) string { return strings.ReplaceAll(s, "{{ROOM}}", roomCmd) }
