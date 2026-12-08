package peer

// Git inside a room folder.
//
// room shares files, not history: a dot name is never synced, so a .git
// directory inside room/ stays on the machine that made it. The working tree
// converges and the history does not, which is the one git failure that looks
// like a room bug. Nothing here prevents it — a folder is a folder — but join
// and doctor say so in one sentence, at the two moments someone would notice.

import (
	"io/fs"
	"path/filepath"
	"strings"
)

const (
	gitScanDepth = 3    // room/.git, room/<part>/.git, room/<part>/<sub>/.git
	gitScanMax   = 4000 // entries visited, so a huge tree cannot stall doctor
)

// skipInGitScan are directories that never hold a checkout of their own and
// can be enormous (a node_modules under room/ is the usual case).
var skipInGitScan = map[string]bool{
	"node_modules": true,
	"vendor":       true,
	"venv":         true,
	".venv":        true,
	"__pycache__":  true,
	"history":      true, // room's own version store
	"dist":         true,
	"target":       true,
	".git":         true,
}

// GitDirs returns the room-relative paths of git repositories inside roomDir,
// at most a few levels deep, skipping heavy directories. A .git that is a file
// counts: that is a worktree or a submodule, and it breaks the same way.
// Best effort: any error ends the scan with what was found.
func GitDirs(roomDir string) []string {
	var found []string
	visited := 0
	root, err := filepath.Abs(roomDir)
	if err != nil {
		return nil
	}
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == root {
			return nil
		}
		if visited++; visited > gitScanMax {
			return fs.SkipAll
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if strings.Count(rel, "/") >= gitScanDepth {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Name() == ".git" {
			found = append(found, rel)
			if d.IsDir() {
				return fs.SkipDir // never walk into the object store
			}
			return nil
		}
		if d.IsDir() && skipInGitScan[d.Name()] {
			return fs.SkipDir
		}
		return nil
	})
	return found
}
