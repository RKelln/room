package safepath

import (
	"path"
	"sort"
	"strings"
)

// The matcher here is our own, not go-gitignore: that library treats
// "doc/frotz" as unanchored, takes "?" literally, matches "abc/**" against
// "abc" itself, and cannot tell "not matched" from "re-included", which
// nested ignore files need.

// rule is one parsed ignore line.
type rule struct {
	segs     []string // pattern split on "/"; "**" is its own segment
	negate   bool
	dirOnly  bool // trailing slash: matches directories only
	anchored bool // had a slash other than a trailing one: match from the file's directory
}

// ignoreFile is the rules of one .gitignore or .roomignore.
type ignoreFile struct {
	dir   string // room-relative directory, "" for the room root
	rules []rule
}

// Ignore holds the .gitignore and .roomignore files found inside room/.
type Ignore struct {
	files []ignoreFile // lowest precedence first
}

// NewIgnore takes ignore files keyed by their room-relative path (e.g.
// ".gitignore", "app/.roomignore") and their contents.
func NewIgnore(files map[string][]byte) *Ignore {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	// Later wins, so order parents before children, and within a directory
	// .gitignore before .roomignore.
	sort.Slice(names, func(i, j int) bool {
		di, bi := path.Split(names[i])
		dj, bj := path.Split(names[j])
		if ci, cj := strings.Count(di, "/"), strings.Count(dj, "/"); ci != cj {
			return ci < cj
		}
		if di != dj {
			return di < dj
		}
		return bi < bj // ".gitignore" < ".roomignore"
	})
	ig := &Ignore{}
	for _, n := range names {
		dir, _ := path.Split(n)
		ig.files = append(ig.files, ignoreFile{
			dir:   strings.TrimSuffix(dir, "/"),
			rules: parseRules(string(files[n])),
		})
	}
	return ig
}

// parseRules turns file text into rules, skipping blanks and comments.
func parseRules(text string) []rule {
	var rules []rule
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		// Trailing spaces are dropped unless escaped with a backslash.
		for strings.HasSuffix(line, " ") && !strings.HasSuffix(line, `\ `) {
			line = line[:len(line)-1]
		}
		if line == "" || line[0] == '#' {
			continue
		}
		var r rule
		if line[0] == '!' {
			r.negate = true
			line = line[1:]
		} else if strings.HasPrefix(line, `\!`) || strings.HasPrefix(line, `\#`) {
			line = line[1:] // a literal leading ! or #
		}
		if strings.HasSuffix(line, "/") {
			r.dirOnly = true
			line = strings.TrimSuffix(line, "/")
		}
		if line == "" {
			continue
		}
		// A slash anywhere (including a leading one) anchors the pattern to
		// the ignore file's directory; without one it matches at any depth.
		r.anchored = strings.Contains(line, "/")
		line = strings.TrimPrefix(line, "/")
		r.segs = strings.Split(line, "/")
		rules = append(rules, r)
	}
	return rules
}

// matches reports whether the rule matches rel, a path relative to the ignore
// file's directory. Ancestors are tested separately by the caller, so rel is
// matched whole, never as a prefix.
func (r rule) matches(rel string, isDir bool) bool {
	if r.dirOnly && !isDir {
		return false
	}
	segs := strings.Split(rel, "/")
	if !r.anchored {
		ok, err := path.Match(r.segs[0], segs[len(segs)-1])
		return err == nil && ok
	}
	return matchSegs(r.segs, segs)
}

// matchSegs matches pattern segments against path segments. "**" matches
// zero or more segments, except as the last pattern segment, where it matches
// everything inside (one or more), as in git.
func matchSegs(pat, segs []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			if len(pat) == 1 {
				return len(segs) > 0
			}
			for i := 0; i <= len(segs); i++ {
				if matchSegs(pat[1:], segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 {
			return false
		}
		ok, err := path.Match(pat[0], segs[0])
		if err != nil || !ok {
			return false
		}
		pat, segs = pat[1:], segs[1:]
	}
	return len(segs) == 0
}

// Ignored reports whether the room-relative file path p is ignored. If any
// ancestor directory is ignored so is p: git cannot re-include a file inside
// an ignored directory. A nil *Ignore ignores nothing.
func (ig *Ignore) Ignored(p string) bool {
	if ig == nil || len(ig.files) == 0 {
		return false
	}
	segs := strings.Split(p, "/")
	for i := 1; i <= len(segs); i++ {
		if ig.decide(strings.Join(segs[:i], "/"), i < len(segs)) {
			return true
		}
	}
	return false
}

// decide applies every ignore file that covers cand (a path from the room
// root) and returns the verdict of the last rule that matched: deeper files
// and later lines win.
func (ig *Ignore) decide(cand string, isDir bool) bool {
	ignored := false
	for _, f := range ig.files {
		rel := cand
		if f.dir != "" {
			if !strings.HasPrefix(cand, f.dir+"/") {
				continue
			}
			rel = cand[len(f.dir)+1:]
		}
		for _, r := range f.rules {
			if r.matches(rel, isDir) {
				ignored = !r.negate
			}
		}
	}
	return ignored
}

// IgnoredDir reports whether the directory p, or any directory above it, is
// ignored. A nil *Ignore ignores nothing.
func (ig *Ignore) IgnoredDir(p string) bool {
	if ig == nil || len(ig.files) == 0 {
		return false
	}
	segs := strings.Split(p, "/")
	for i := 1; i <= len(segs); i++ {
		if ig.decide(strings.Join(segs[:i], "/"), true) {
			return true
		}
	}
	return false
}
