package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/RKelln/room/brief"
)

// The agent brief lives in two places, both written locally, never synced:
// a short block in the project's instruction files, and the guide in
// room/README.md.

// instructionFiles are the files harnesses load on every turn. CLAUDE.md is
// read only by Claude Code; AGENTS.md by most others.
var instructionFiles = []string{"AGENTS.md", "CLAUDE.md"}

// roomCmd is how the brief and advice name this program: its full path, so
// it works without PATH, quoted if the path has a space in it.
func roomCmd() string { return quoteCmd(runtime.GOOS, selfCmd()) }

// quoteCmd writes a program path as a command. On Windows an agent's shell may
// be PowerShell or Git Bash: forward slashes work in both, backslashes only in
// the first.
func quoteCmd(goos, p string) string {
	if goos == "windows" {
		p = strings.ReplaceAll(p, `\`, "/")
	}
	if !strings.ContainsAny(p, " \t'\"&()") {
		return p
	}
	if goos == "windows" {
		return `"` + p + `"`
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

// blockText is the block, with a line for the one case no single spelling
// covers: a quoted program path in PowerShell.
func blockText(goos, cmd string) string {
	s := brief.Block(cmd)
	if goos == "windows" && strings.HasPrefix(cmd, `"`) {
		s = strings.Replace(s, brief.End, "- In PowerShell, put `& ` in front of the quoted program path.\n"+brief.End, 1)
	}
	return s
}

// guideSum remembers what room last wrote as the guide, so that an edit
// somebody made to it is noticed and kept.
func guideSum() string { return filepath.Join(home(), "guide.sha") }

func sum(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// ownText reports whether the file at path holds words room did not write.
func ownText(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	if !strings.HasPrefix(string(b), brief.GuideTitle) {
		return true
	}
	was, err := os.ReadFile(guideSum())
	return err == nil && string(was) != sum(b) && string(b) != brief.Guide(roomCmd())
}

// setReadmeAside renames a README that is somebody's own to a name nothing
// else has, so nothing is overwritten.
func setReadmeAside(path string) error {
	for n := 1; n < 100; n++ {
		name := "README-before-room.md"
		if n > 1 {
			name = fmt.Sprintf("README-before-room-%d.md", n)
		}
		to := filepath.Join(filepath.Dir(path), name)
		if _, err := os.Lstat(to); errors.Is(err, os.ErrNotExist) {
			return os.Rename(path, to)
		}
	}
	return fmt.Errorf("cannot keep a copy of %s: rename it yourself", path)
}

// instructionFile is the file to edit for name in project. A link is followed,
// so it stays a link, but only within the project: a link that leads elsewhere
// (to settings shared by every project, say) is left alone, and so is a file
// that is not plain text room can add to (UTF-16, which Windows tools make).
func instructionFile(project, name string) (path string, linked, ok bool) {
	path = filepath.Join(project, name)
	fi, err := os.Lstat(path)
	if err != nil {
		return path, false, errors.Is(err, os.ErrNotExist)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		target, err1 := filepath.EvalSymlinks(path)
		root, err2 := filepath.EvalSymlinks(project)
		if err1 != nil || err2 != nil {
			return "", true, false
		}
		rel, err := filepath.Rel(root, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", true, false
		}
		path, linked = target, true
	}
	if b, err := os.ReadFile(path); err == nil && len(b) >= 2 && (b[0] == 0xff && b[1] == 0xfe || b[0] == 0xfe && b[1] == 0xff) {
		return "", linked, false
	}
	return path, linked, true
}

// writeBrief writes the guide and the blocks. With add false it only refreshes
// blocks that are already there, so someone who removed one by hand is not
// overruled each time room starts.
func writeBrief(c config, add bool) error {
	if err := os.MkdirAll(c.Dir, 0o755); err != nil {
		return err
	}
	guide := filepath.Join(c.Dir, "README.md")
	if ownText(guide) {
		// Somebody's own words: keep them under another name.
		if err := setReadmeAside(guide); err != nil {
			return err
		}
	}
	text := []byte(brief.Guide(roomCmd()))
	if err := writeAtomic(guide, text); err != nil {
		return err
	}
	os.WriteFile(guideSum(), []byte(sum(text)), 0o600) // best effort
	project := filepath.Dir(c.Dir)
	for _, f := range instructionFiles {
		path, _, ok := instructionFile(project, f)
		if !ok {
			continue
		}
		old, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		rest, had := cutBlock(string(old))
		if !had && !add {
			continue
		}
		block := blockText(runtime.GOOS, roomCmd())
		var s string
		switch {
		case had:
			s = rest.before + block + rest.after
		case strings.TrimSpace(string(old)) == "":
			s = block
		default:
			s = strings.TrimRight(string(old), "\n") + "\n\n" + block
		}
		if err := writeAtomic(path, []byte(s)); err != nil {
			return err
		}
	}
	return nil
}

// removeBrief takes out what writeBrief added. A file left empty is deleted.
func removeBrief(c config) (removed []string) {
	g := filepath.Join(c.Dir, "README.md")
	if b, err := os.ReadFile(g); err == nil && strings.HasPrefix(string(b), brief.GuideTitle) {
		if ownText(g) {
			setReadmeAside(g) // edited since room wrote it: keep it
		} else if os.Remove(g) == nil {
			removed = append(removed, g)
		}
	}
	project := filepath.Dir(c.Dir)
	for _, f := range instructionFiles {
		path, linked, ok := instructionFile(project, f)
		if !ok {
			continue
		}
		old, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		rest, had := cutBlock(string(old))
		if !had {
			continue
		}
		s := strings.TrimRight(rest.before, "\n")
		if a := strings.TrimLeft(rest.after, "\n"); a != "" {
			if s != "" {
				s += "\n\n"
			}
			s += a
		} else if s != "" {
			s += "\n"
		}
		if strings.TrimSpace(s) == "" && !linked {
			os.Remove(path)
		} else {
			writeAtomic(path, []byte(s))
		}
		removed = append(removed, "the room block in "+path)
	}
	return removed
}

// hasBrief reports whether either instruction file carries room's block.
func hasBrief(c config) bool {
	for _, f := range instructionFiles {
		b, err := os.ReadFile(filepath.Join(filepath.Dir(c.Dir), f))
		if err == nil {
			if _, ok := cutBlock(string(b)); ok {
				return true
			}
		}
	}
	return false
}

type around struct{ before, after string }

// cutBlock finds room's marked block and returns the text on either side.
func cutBlock(s string) (around, bool) {
	i := strings.Index(s, brief.Start)
	if i < 0 {
		return around{}, false
	}
	j := strings.Index(s[i:], brief.End)
	if j < 0 {
		return around{}, false // half a block: leave the file as the person has it
	}
	end := i + j + len(brief.End)
	// The start nearest that end. An earlier one is what is left of a block
	// somebody cut in half, and what follows it is theirs.
	i = strings.LastIndex(s[:i+j], brief.Start)
	if end < len(s) && s[end] == '\n' {
		end++
	}
	return around{s[:i], s[end:]}, true
}

func writeAtomic(path string, b []byte) error {
	// A dot name, so a scan of room/ never picks up the half-written file.
	tmp := filepath.Join(filepath.Dir(path), ".room-"+filepath.Base(path)+".tmp")
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm() // a file somebody made private stays private
	}
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
