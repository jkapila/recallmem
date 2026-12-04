package inject

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/jkapila/recallmem/internal/textcut"
)

// The "Repo now" block gives the agent the git state at inject time, since commits made
// outside a hooked session never reach the brief. It is computed locally, never sent to the LLM.

const (
	RepoBlockBytes    = 400             // cap on the whole block
	RepoSubjectChars  = 60              // cap on each commit subject
	repoGitTimeout    = time.Second     // branch and log share this deadline
	repoStatusTimeout = 3 * time.Second // status is slow on big repos (about 3 s on WSL /mnt/d); on timeout the count is left out
)

// RepoNowLine returns the "## Repo now" block for cwd, or "" when cwd is not a git
// repository, git is missing, or git does not answer within repoGitTimeout.
func RepoNowLine(cwd string) string {
	if cwd == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), repoGitTimeout)
	defer cancel()
	git := func(args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "git", append([]string{"-C", cwd}, args...)...).Output()
		return string(out), err
	}
	branch, err := git("rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return ""
	}
	logOut, err := git("log", "-3", "--format=%h%x09%s")
	if err != nil {
		return ""
	}
	sctx, scancel := context.WithTimeout(context.Background(), repoStatusTimeout)
	defer scancel()
	statusOut, statusErr := exec.CommandContext(sctx, "git", "-C", cwd, "status", "--porcelain").Output()
	status := string(statusOut)
	var commits []string
	for _, line := range strings.Split(strings.TrimSpace(logOut), "\n") {
		if line == "" {
			continue
		}
		sha, subject, _ := strings.Cut(line, "\t")
		commits = append(commits, CutRunes(sha, 7)+" "+CutRunes(subject, RepoSubjectChars))
	}
	dirty := 0
	for _, line := range strings.Split(status, "\n") {
		if strings.TrimSpace(line) != "" {
			dirty++
		}
	}
	last := "none"
	if len(commits) > 0 {
		last = strings.Join(commits, " | ")
	}
	block := fmt.Sprintf("## Repo now\nbranch %s; last commits: %s", strings.TrimSpace(branch), last)
	if statusErr == nil {
		block += fmt.Sprintf("; %d uncommitted files", dirty)
	}
	block += "\n"
	if len(block) > RepoBlockBytes {
		block = textcut.TruncateBytes(block, RepoBlockBytes-1) + "\n"
	}
	return block
}

// CutRunes returns the first n characters of s.
func CutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
