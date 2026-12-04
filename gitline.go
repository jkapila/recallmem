package main

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// The "Repo now" block gives the agent the git state at inject time, since commits made
// outside a hooked session never reach the brief. It is computed locally, never sent to the LLM.

const (
	repoBlockBytes   = 400         // cap on the whole block
	repoSubjectChars = 60          // cap on each commit subject
	repoGitTimeout   = time.Second // all git calls for one block share this deadline
)

// repoNowLine returns the "## Repo now" block for cwd, or "" when cwd is not a git
// repository, git is missing, or git does not answer within repoGitTimeout.
func repoNowLine(cwd string) string {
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
	status, err := git("status", "--porcelain")
	if err != nil {
		return ""
	}
	var commits []string
	for _, line := range strings.Split(strings.TrimSpace(logOut), "\n") {
		if line == "" {
			continue
		}
		sha, subject, _ := strings.Cut(line, "\t")
		commits = append(commits, cutRunes(sha, 7)+" "+cutRunes(subject, repoSubjectChars))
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
	block := fmt.Sprintf("## Repo now\nbranch %s; last commits: %s; %d uncommitted files\n",
		strings.TrimSpace(branch), last, dirty)
	if len(block) > repoBlockBytes {
		block = truncateBytes(block, repoBlockBytes-1) + "\n"
	}
	return block
}

// cutRunes returns the first n characters of s.
func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
