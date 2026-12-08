// Package safepath decides which room-relative paths may be synced. A path
// that any teammate's OS cannot hold (or that could escape the room, or hit
// the room's own log/history folders) is refused for everybody, so no one is
// left out and a hostile peer cannot name a file outside the room.
package safepath

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	MaxPath     = 400 // bytes
	MaxSegments = 16
	MaxSegment  = 255 // bytes
)

// Check returns nil if p is a room-relative path every OS can hold, else an
// error whose message is one plain sentence (the caller adds the E-PATH code).
func Check(p string) error {
	if p == "" {
		return errors.New("the path is empty")
	}
	if len(p) > MaxPath {
		return fmt.Errorf("the path is longer than %d bytes", MaxPath)
	}
	if !utf8.ValidString(p) {
		return errors.New("the path is not valid UTF-8")
	}
	if !norm.NFC.IsNormalString(p) {
		return errors.New("the path is not Unicode-normalised (NFC)")
	}
	for _, r := range p {
		switch {
		case r == '\\':
			return errors.New("the path contains a backslash")
		case r == ':':
			return errors.New("the path contains a colon")
		case unicode.IsControl(r): // C0, DEL and C1
			return errors.New("the path contains a control character")
		case strings.ContainsRune(`*?"<>|`, r):
			return fmt.Errorf("the path contains %q, which Windows cannot hold", r)
		}
	}
	if p[0] == '/' {
		return errors.New("the path is absolute")
	}
	segs := strings.Split(p, "/")
	if len(segs) > MaxSegments {
		return fmt.Errorf("the path has more than %d folders", MaxSegments)
	}
	for _, s := range segs {
		switch {
		case s == "":
			return errors.New("the path has an empty part (a trailing slash or //)")
		case s == "." || s == "..":
			return errors.New(`the path contains "." or ".."`)
		case len(s) > MaxSegment:
			return fmt.Errorf("a name in the path is longer than %d bytes", MaxSegment)
		case strings.HasSuffix(s, ".") || strings.HasSuffix(s, " "):
			return errors.New("a name in the path ends in a dot or a space, which Windows cannot hold")
		case isDevice(s):
			return fmt.Errorf("%q is a reserved name on Windows", s)
		}
	}
	switch strings.ToLower(segs[0]) {
	case "log", "history":
		return fmt.Errorf("%q at the top level is reserved for the room", segs[0])
	}
	if len(segs) == 1 && strings.EqualFold(p, "README.md") {
		return errors.New("README.md at the top level is reserved for the room guide")
	}
	return nil
}

// isDevice reports whether a segment is a Windows device name. Windows looks
// at the part before the first dot, ignoring trailing spaces (CON.txt,
// con.tar.gz, "CON .txt" are all the console).
func isDevice(seg string) bool {
	stem, _, _ := strings.Cut(seg, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) {
		return stem[3] >= '1' && stem[3] <= '9'
	}
	return false
}

// Builtin reports whether p is on the never-synced list. p has already passed
// Check. Case-insensitive throughout.
func Builtin(p string) bool {
	segs := strings.Split(strings.ToLower(p), "/")
	last := len(segs) - 1
	for i, s := range segs {
		switch s {
		case "node_modules", "__pycache__", "venv", ".venv":
			return true
		}
		if strings.HasPrefix(s, ".") && !(i == last && (s == ".gitignore" || s == ".roomignore")) {
			return true
		}
		if strings.HasPrefix(s, "~$") { // Office's lock file beside an open document
			return true
		}
	}
	switch segs[last] {
	case "agents.md", "claude.md", "gemini.md", ".cursorrules", "thumbs.db", "desktop.ini":
		return true
	}
	return false
}

// Fold returns the key under which two paths are "the same file" on a
// case-insensitive, normalisation-insensitive filesystem (macOS, Windows).
// It is NFC followed by full Unicode case folding (cases.Fold), not
// strings.ToLower: ToLower misses folds such as ß/ss and final sigma, and
// two names that differ only there collide on those systems. Fold is applied
// to NFC again afterwards because folding can leave text unnormalised.
func Fold(p string) string {
	return norm.NFC.String(cases.Fold().String(norm.NFC.String(p)))
}
