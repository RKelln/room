package main

// room/ inside a git repository: join tells git, in the repository's local
// info/exclude, to leave room/ out of commits, and leave takes that line out
// again. See internal/peer/gitrepo.go.

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/RKelln/room/internal/peer"
)

// gitRecord remembers which exclude file room wrote to, and the line, so
// leave can find it again and a line somebody took out is not put back.
func gitRecord() string { return filepath.Join(home(), "git-exclude") }

func readGitRecord() (exclude, pattern string, ok bool) {
	b, err := os.ReadFile(gitRecord())
	if err != nil {
		return "", "", false
	}
	exclude, pattern, ok = strings.Cut(strings.TrimRight(string(b), "\n"), "\n")
	return exclude, pattern, ok && exclude != "" && pattern != ""
}

// keepOutOfGit makes sure git leaves the room folder out of commits in a
// repository that holds it, and returns what to tell the person, one line
// each. With asked false (a restart, doctor) a line somebody removed is not
// put back. It never fails: a setup it cannot handle is a note.
func keepOutOfGit(c config, asked bool) []string {
	r, ok := peer.FindGitRepo(c.Dir)
	if !ok {
		return nil
	}
	var out []string
	ex, pat, had := readGitRecord()
	if had && (ex != r.Exclude || pat != r.Pattern()) {
		// Written for a folder that is not this one any more.
		peer.RemoveExclude(ex, pat)
		os.Remove(gitRecord())
		had = false
	}
	switch {
	case r.HasExclude():
		if !had {
			writeGitRecord(r)
		}
	case r.Ignored():
		// The person's own rules already leave it out.
	case had && !asked:
		out = append(out, fmt.Sprintf("room/ is inside the git repository %s, and git does not leave it out, so a commit would take in teammates' files and logs. To leave it out, add %s to %s.", r.Root, r.Pattern(), filepath.Join(r.Root, ".gitignore")))
	default:
		if err := r.AddExclude(); err != nil {
			out = append(out, fmt.Sprintf("room/ is inside the git repository %s, and room could not tell git to leave it out (%v). Add %s to %s before you commit, so teammates' files stay out.", r.Root, err, r.Pattern(), filepath.Join(r.Root, ".gitignore")))
		} else {
			writeGitRecord(r)
			shared := ""
			if r.Worktree() {
				shared = fmt.Sprintf("; that file is shared by every worktree of this repository, so git leaves out %s/ in each of them", r.Rel)
			}
			out = append(out, fmt.Sprintf("This project is inside the git repository %s, so git will now leave room/ out of commits on this computer (a line in %s%s). For git on the team's code, use a clone beside room/.", r.Root, r.Exclude, shared))
		}
	}
	if r.Tracked() {
		out = append(out, fmt.Sprintf("Some of room/ is already committed or staged in that repository and stays there. To stop git tracking it (the files stay): git -C %s rm -r --cached %s", quoteCmd(runtime.GOOS, r.Root), quoteCmd(runtime.GOOS, r.Rel)))
	}
	return out
}

func writeGitRecord(r peer.GitRepo) {
	os.WriteFile(gitRecord(), []byte(r.Exclude+"\n"+r.Pattern()+"\n"), 0o600) // best effort
}

// gitExcludeKept returns the exclude file that holds room's line for this
// room folder, or "".
func gitExcludeKept(c config) string {
	ex, pat, ok := readGitRecord()
	if !ok {
		r, found := peer.FindGitRepo(c.Dir)
		if !found {
			return ""
		}
		ex, pat = r.Exclude, r.Pattern()
	}
	if peer.HasExcludeIn(ex, pat) {
		return ex
	}
	return ""
}

// removeGitExclude takes out the line keepOutOfGit added, and only that. It
// returns the file it changed, or "".
func removeGitExclude(c config) string {
	ex, pat, ok := readGitRecord()
	os.Remove(gitRecord())
	if !ok {
		// No record (an older room, or ~/.room was cleared): look where it would be.
		r, found := peer.FindGitRepo(c.Dir)
		if !found {
			return ""
		}
		ex, pat = r.Exclude, r.Pattern()
	}
	if removed, err := peer.RemoveExclude(ex, pat); removed && err == nil {
		return ex
	}
	return ""
}
