package peer

// room/ inside somebody's git repository.
//
// A coder often runs join in a project that is already a repository. Then
// `git add -A` takes in teammates' files, everyone's logs and room/history/,
// and a push publishes them. room cannot change what is committed, but git
// reads one local file that is never committed or pushed:
// <git dir>/info/exclude. join adds one marked line there, and leave takes
// out exactly that line. No git program is needed for any of it.

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/RKelln/room/internal/safepath"
)

// ExcludeMarker is the comment room writes above its line in info/exclude.
// It must stay true for as long as the line is there, which can be after
// leave: see cmd/room's cmdLeave.
const ExcludeMarker = "# added by room: keeps the shared room/ folder out of commits; delete these two lines to undo"

// oldExcludeMarker is what earlier builds wrote; still recognised.
const oldExcludeMarker = "# added by room join; removed by room leave"

const maxIndexBytes = 256 << 20 // a larger index is not read; Tracked says no

// GitRepo is a git work tree that holds a room folder.
type GitRepo struct {
	Root    string // the work tree's top folder
	GitDir  string // its git dir (for a worktree or submodule, the one .git points to)
	Exclude string // the info/exclude git reads for it
	Rel     string // the room folder from Root, with forward slashes
}

// FindGitRepo looks for a git work tree holding roomDir, from the project
// folder (roomDir's parent) up. A .git that is a file (a worktree or a
// submodule) is followed to its git dir. It does not look inside roomDir:
// GitDirs is for that.
func FindGitRepo(roomDir string) (GitRepo, bool) {
	abs, err := filepath.Abs(roomDir)
	if err != nil {
		return GitRepo{}, false
	}
	// Git finds its repository from the real path, so follow links first.
	project := filepath.Dir(abs)
	if real, err := filepath.EvalSymlinks(project); err == nil {
		project = real
	}
	room := filepath.Join(project, filepath.Base(abs))
	for dir := project; ; {
		if gitDir, ok := gitDirAt(dir); ok {
			rel, err := filepath.Rel(dir, room)
			if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return GitRepo{}, false
			}
			common := gitDir
			if b, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
				// A worktree: info/exclude is shared, in the main git dir.
				c := strings.TrimSpace(string(b))
				if !filepath.IsAbs(c) {
					c = filepath.Join(gitDir, c)
				}
				common = filepath.Clean(c)
			}
			return GitRepo{Root: dir, GitDir: gitDir, Exclude: filepath.Join(common, "info", "exclude"), Rel: filepath.ToSlash(rel)}, true
		}
		up := filepath.Dir(dir)
		if up == dir {
			return GitRepo{}, false
		}
		dir = up
	}
}

// gitDirAt returns the git dir of a work tree whose top is dir, if it is one.
func gitDirAt(dir string) (string, bool) {
	dotgit := filepath.Join(dir, ".git")
	fi, err := os.Stat(dotgit)
	if err != nil {
		return "", false
	}
	gitDir := dotgit
	if !fi.IsDir() {
		b, err := os.ReadFile(dotgit)
		if err != nil || len(b) > 4096 {
			return "", false
		}
		line, _, _ := strings.Cut(string(b), "\n")
		p, ok := strings.CutPrefix(strings.TrimSpace(line), "gitdir:")
		if !ok {
			return "", false
		}
		p = strings.TrimSpace(p)
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		gitDir = filepath.Clean(p)
	}
	// Git ignores a .git without a HEAD and looks further up; so do we.
	if _, err := os.Stat(filepath.Join(gitDir, "HEAD")); err != nil {
		return "", false
	}
	return gitDir, true
}

// Worktree reports whether the work tree is a linked worktree (git worktree
// add). Its info/exclude is the repository's, shared by every worktree of it,
// so the line applies in all of them, each from its own top folder.
func (r GitRepo) Worktree() bool {
	return filepath.Dir(r.Exclude) != filepath.Join(r.GitDir, "info")
}

// Pattern is the line that leaves the room folder out: anchored at the
// repository's top, so it names this folder and no other.
func (r GitRepo) Pattern() string {
	var b strings.Builder
	b.WriteByte('/')
	for _, c := range r.Rel {
		if strings.ContainsRune(`\*?[`, c) {
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	b.WriteByte('/')
	return b.String()
}

// Ignored reports whether git already leaves the room folder out, by
// info/exclude or a .gitignore at the top or in a folder on the way down.
// Rules from a global excludes file are not read: adding the line then is
// harmless.
func (r GitRepo) Ignored() bool {
	files := map[string][]byte{}
	top, _ := os.ReadFile(filepath.Join(r.Root, ".gitignore"))
	ex, _ := os.ReadFile(r.Exclude)
	files[".gitignore"] = append(append(ex, '\n'), top...) // exclude first: .gitignore wins
	segs := strings.Split(r.Rel, "/")
	for i := 1; i < len(segs); i++ {
		dir := strings.Join(segs[:i], "/")
		if b, err := os.ReadFile(filepath.Join(r.Root, filepath.FromSlash(dir), ".gitignore")); err == nil {
			files[dir+"/.gitignore"] = b
		}
	}
	return safepath.NewIgnore(files).IgnoredDir(r.Rel)
}

// HasExclude reports whether room's marked line is in info/exclude.
func (r GitRepo) HasExclude() bool { return HasExcludeIn(r.Exclude, r.Pattern()) }

// HasExcludeIn reports whether room's marked line for pattern is in the
// exclude file at path.
func HasExcludeIn(path, pattern string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	_, ok := cutExclude(string(b), pattern)
	return ok
}

// AddExclude appends room's marked line to info/exclude, making info/ if it
// is missing. It writes nothing else, and nothing through a link.
func (r GitRepo) AddExclude() error {
	info := filepath.Dir(r.Exclude)
	if fi, err := os.Lstat(info); err == nil && !fi.IsDir() {
		return errors.New(info + " is not a folder")
	} else if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := os.Mkdir(info, 0o755); err != nil {
			return err
		}
	}
	old, mode, err := readPlain(r.Exclude)
	if err != nil {
		return err
	}
	if _, ok := cutExclude(string(old), r.Pattern()); ok {
		return nil
	}
	s := string(old)
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	s += ExcludeMarker + "\n" + r.Pattern() + "\n"
	return replaceFile(r.Exclude, []byte(s), mode)
}

// RemoveExclude takes room's marked line for pattern out of the exclude file
// at path: the marker and the line after it, and only when that line is
// pattern. It reports whether it removed anything.
func RemoveExclude(path, pattern string) (bool, error) {
	old, mode, err := readPlain(path)
	if err != nil || len(old) == 0 {
		return false, err
	}
	s, ok := cutExclude(string(old), pattern)
	if !ok {
		return false, nil
	}
	return true, replaceFile(path, []byte(s), mode)
}

// cutExclude returns s without room's two lines for pattern.
func cutExclude(s, pattern string) (string, bool) {
	lines := strings.SplitAfter(s, "\n")
	for i := 0; i+1 < len(lines); i++ {
		m := strings.TrimRight(lines[i], "\r\n")
		if (m == ExcludeMarker || m == oldExcludeMarker) && strings.TrimRight(lines[i+1], "\r\n") == pattern {
			return strings.Join(append(lines[:i:i], lines[i+2:]...), ""), true
		}
	}
	return s, false
}

// readPlain reads a file that must be a plain file or missing.
func readPlain(path string) ([]byte, fs.FileMode, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0o644, nil
	}
	if err != nil {
		return nil, 0, err
	}
	if !fi.Mode().IsRegular() {
		return nil, 0, errors.New(path + " is not a plain file")
	}
	b, err := os.ReadFile(path)
	return b, fi.Mode().Perm(), err
}

// replaceFile writes b to path through a temporary file beside it.
func replaceFile(path string, b []byte, mode fs.FileMode) error {
	tmp := path + ".room-tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// Tracked reports whether any file under the room folder is in the
// repository's index, that is, committed or staged. It reads the index
// itself (versions 2 to 4); anything it cannot read counts as no.
func (r GitRepo) Tracked() bool {
	fi, err := os.Stat(filepath.Join(r.GitDir, "index"))
	if err != nil || fi.Size() > maxIndexBytes {
		return false
	}
	b, err := os.ReadFile(filepath.Join(r.GitDir, "index"))
	if err != nil {
		return false
	}
	hashLen := 20
	common := filepath.Dir(filepath.Dir(r.Exclude))
	if cfg, err := os.ReadFile(filepath.Join(common, "config")); err == nil && sha256Repo(cfg) {
		hashLen = 32
	}
	prefix := r.Rel + "/"
	found := false
	indexPaths(b, hashLen, func(p string) bool {
		if p == r.Rel || strings.HasPrefix(p, prefix) {
			found = true
			return false
		}
		return true
	})
	return found
}

// sha256Repo reports whether a git config says objectformat = sha256.
func sha256Repo(cfg []byte) bool {
	sc := bufio.NewScanner(bytes.NewReader(cfg))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if ok && strings.EqualFold(strings.TrimSpace(k), "objectformat") && strings.EqualFold(strings.TrimSpace(v), "sha256") {
			return true
		}
	}
	return false
}

// indexPaths calls each with the path of every entry in a git index, until
// it returns false or the data runs out.
func indexPaths(b []byte, hashLen int, each func(string) bool) {
	if len(b) < 12 || string(b[:4]) != "DIRC" {
		return
	}
	version := binary.BigEndian.Uint32(b[4:8])
	if version < 2 || version > 4 {
		return
	}
	n := binary.BigEndian.Uint32(b[8:12])
	off := 12
	prev := ""
	fixed := 40 + hashLen + 2 // stat fields, object id, flags
	for i := uint32(0); i < n; i++ {
		start := off
		if off+fixed > len(b) {
			return
		}
		flags := binary.BigEndian.Uint16(b[off+fixed-2 : off+fixed])
		off += fixed
		if version >= 3 && flags&0x4000 != 0 {
			off += 2
		}
		if off > len(b) {
			return
		}
		var name string
		if version == 4 {
			// A varint of bytes to drop from the previous path, then the rest.
			strip, k := gitVarint(b[off:])
			if k == 0 || strip > uint64(len(prev)) {
				return
			}
			off += k
			end := bytes.IndexByte(b[off:], 0)
			if end < 0 {
				return
			}
			name = prev[:len(prev)-int(strip)] + string(b[off:off+end])
			off += end + 1
		} else {
			end := bytes.IndexByte(b[off:], 0)
			if end < 0 {
				return
			}
			name = string(b[off : off+end])
			off = start + (off-start+end+8)&^7 // NUL padding to a multiple of 8
		}
		prev = name
		if !each(name) {
			return
		}
	}
}

// gitVarint decodes git's offset varint and returns it and its length.
func gitVarint(b []byte) (uint64, int) {
	if len(b) == 0 {
		return 0, 0
	}
	c := b[0]
	v := uint64(c & 0x7f)
	i := 1
	for c&0x80 != 0 {
		if i >= len(b) || i > 9 {
			return 0, 0
		}
		v++
		c = b[i]
		i++
		v = v<<7 | uint64(c&0x7f)
	}
	return v, i
}
