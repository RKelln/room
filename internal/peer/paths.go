package peer

// The mistake that costs a team most: saving beside room/ instead of inside
// it, then telling everyone where to look. Only this machine can notice, so
// log, ask, claim and status look for it.

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// RoomPath is how a path inside the room folder is always written to people
// and agents: with "room/" in front.
func RoomPath(roomDir, rel string) string {
	s := "room/" + rel
	if fi, err := os.Stat(filepath.Join(roomDir, filepath.FromSlash(rel))); err == nil && !fi.IsDir() {
		return s
	}
	return s + "/"
}

var extRE = regexp.MustCompile(`\.[A-Za-z][A-Za-z0-9]{0,5}$`)

// instruction files and the like are expected beside room/.
var besideOK = map[string]bool{"agents.md": true, "claude.md": true, "gemini.md": true, "readme.md": true}

// Mentions reads text for file and folder names and returns one plain note for
// each that a teammate will not find: it is on this computer outside room/, or
// it is written as room/... and is not there. cwd is where the command ran.
func Mentions(roomDir, cwd, text string) []string {
	var notes []string
	seen := map[string]bool{}
	for _, tok := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(" \t\n,;()[]{}<>\"'`=|", r) }) {
		tok = strings.TrimRight(strings.ReplaceAll(tok, `\`, "/"), ".:!?")
		tok = strings.TrimPrefix(tok, "./")
		if tok == "" || len(tok) > 300 || strings.Contains(tok, "://") || strings.ContainsAny(tok[:1], "-#~$@") || strings.ContainsAny(tok, "*?") {
			continue
		}
		if !strings.Contains(tok, "/") && !extRE.MatchString(tok) {
			continue
		}
		note := mention(roomDir, cwd, tok)
		if note != "" && !seen[note] {
			seen[note] = true
			notes = append(notes, note)
			if len(notes) == 3 {
				break
			}
		}
	}
	return notes
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// within reports whether p is dir or inside it.
func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func mention(roomDir, cwd, tok string) string {
	project := filepath.Dir(roomDir)
	clean := strings.Trim(tok, "/")
	if rest, ok := cutRoom(clean); ok && !filepath.IsAbs(filepath.FromSlash(tok)) {
		first, _, _ := strings.Cut(rest, "/")
		if rest == "" || first == "history" || first == "log" || exists(filepath.Join(roomDir, filepath.FromSlash(rest))) {
			return ""
		}
		return "room/" + rest + " is not there (yet). Check the name, or save it there before teammates look."
	}
	var local []string
	if abs := filepath.FromSlash(tok); filepath.IsAbs(abs) {
		local = []string{filepath.Clean(abs)}
	} else {
		if clean == "" || strings.HasPrefix(clean, "..") || exists(filepath.Join(roomDir, filepath.FromSlash(clean))) {
			return ""
		}
		if !strings.Contains(clean, "/") && besideOK[strings.ToLower(clean)] {
			return ""
		}
		local = []string{filepath.Join(cwd, filepath.FromSlash(clean)), filepath.Join(project, filepath.FromSlash(clean))}
	}
	for _, p := range local {
		// Only what is in this project: other places are not offered as shared.
		if within(roomDir, p) || !within(project, p) || p == project || !exists(p) {
			continue
		}
		rel, err := filepath.Rel(project, p)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		return rel + " is only on this computer: teammates see only what is inside room/. Move it to room/" + rel + " if they need it."
	}
	return ""
}

func cutRoom(s string) (string, bool) {
	if strings.EqualFold(s, "room") {
		return "", true
	}
	if len(s) > 5 && strings.EqualFold(s[:5], "room/") {
		return s[5:], true
	}
	return s, false
}

// hasFiles reports whether there is any ordinary file at or under p.
func hasFiles(p string) bool {
	found := false
	n := 0
	filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if n++; n > 500 {
			return fs.SkipAll
		}
		if err == nil && d.Type().IsRegular() && !strings.HasPrefix(d.Name(), ".") {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found
}

// Unshared explains a claimed folder whose files are beside room/ and not in
// it, or returns "".
func Unshared(roomDir, folder string) string {
	beside := filepath.Join(filepath.Dir(roomDir), filepath.FromSlash(folder))
	if within(roomDir, beside) || !hasFiles(beside) || hasFiles(filepath.Join(roomDir, filepath.FromSlash(folder))) {
		return ""
	}
	return folder + "/ (outside room/) has files that only this computer has. Teammates see room/" + folder + "/ , which is empty: move them there."
}
