package cli

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/inject"
	"github.com/jkapila/recallmem/internal/store"
)

// gitRepo makes a repo with two commits on main and one dirty file. It skips when git is absent.
func gitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.org",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.org")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("symbolic-ref", "HEAD", "refs/heads/main")
	write := func(name, body string) {
		if err := os.WriteFile(dir+"/"+name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.txt", "one\n")
	git("add", "a.txt")
	git("commit", "-q", "-m", "first commit")
	write("b.txt", "two\n")
	git("add", "b.txt")
	git("commit", "-q", "-m", "second commit")
	write("a.txt", "changed\n")
	return dir
}

func TestRepoNowLineInRepo(t *testing.T) {
	isolateEnv(t, closedURL(t), closedURL(t))
	line := inject.RepoNowLine(gitRepo(t))
	if !strings.HasPrefix(line, "## Repo now\nbranch main; last commits: ") {
		t.Fatalf("block = %q", line)
	}
	if !strings.Contains(line, " second commit | ") || !strings.Contains(line, " first commit; 1 uncommitted files\n") {
		t.Fatalf("commits or dirty count wrong: %q", line)
	}
	if len(line) > inject.RepoBlockBytes {
		t.Fatalf("block is %d bytes, cap %d", len(line), inject.RepoBlockBytes)
	}
}

func TestRepoNowLineSilentWhenNotRepoOrNoGit(t *testing.T) {
	isolateEnv(t, closedURL(t), closedURL(t))
	if got := inject.RepoNowLine(t.TempDir()); got != "" {
		t.Fatalf("non-repo printed %q", got)
	}
	if got := inject.RepoNowLine(""); got != "" {
		t.Fatalf("empty cwd printed %q", got)
	}
	dir := gitRepo(t)
	t.Setenv("PATH", "")
	if got := inject.RepoNowLine(dir); got != "" {
		t.Fatalf("no git on PATH printed %q", got)
	}
}

// A long branch name pushes the block over the cap; the block is cut to it.
func TestRepoNowLineCapped(t *testing.T) {
	isolateEnv(t, closedURL(t), closedURL(t))
	dir := gitRepo(t)
	long := strings.Repeat("b", 240) // a long but legal branch name
	for _, args := range [][]string{
		{"checkout", "-q", "-b", long},
		{"-c", "user.name=t", "-c", "user.email=t@example.org", "commit", "-q", "--allow-empty", "-m", strings.Repeat("long subject ", 6)},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	line := inject.RepoNowLine(dir)
	if len(line) != inject.RepoBlockBytes || !strings.HasSuffix(line, "\n") {
		t.Fatalf("block is %d bytes, want at most %d and ending in a newline", len(line), inject.RepoBlockBytes)
	}
}

func TestRepoSubjectCutToSixtyChars(t *testing.T) {
	if got := inject.CutRunes(strings.Repeat("é", 100), inject.RepoSubjectChars); len([]rune(got)) != inject.RepoSubjectChars {
		t.Fatalf("subject has %d characters, want %d", len([]rune(got)), inject.RepoSubjectChars)
	}
}

// inject puts the block right after the project brief, and nothing else changes.
func TestInjectShowsRepoBlockAfterBrief(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	fake.recent = []map[string]any{{"type": store.BriefType, "title": "Project brief: demo", "content": "## Overall goal\nShip it.\n", "created_at": "2026-12-04 00:00:00"}}
	isolateEnv(t, srv.URL, srv.URL)
	dir := gitRepo(t)
	var out, errOut bytes.Buffer
	in := strings.NewReader(`{"session_id":"s-git","cwd":"` + dir + `"}`)
	if code := Run([]string{"inject", "--agent", "claude"}, in, &out, &errOut); code != 0 {
		t.Fatalf("inject = %d, stderr=%s", code, errOut.String())
	}
	text := claudeHookReply(t, out.String()).HookSpecificOutput.AdditionalContext
	brief := strings.Index(text, "## Project brief")
	repo := strings.Index(text, "## Repo now\n")
	if brief < 0 || repo < brief {
		t.Fatalf("Repo now must follow the brief:\n%s", text)
	}
	// The block never goes to the LLM.
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.llmCalls != 0 {
		t.Fatalf("inject made %d LLM calls", fake.llmCalls)
	}
}

// Outside a repo, inject output has no block.
func TestInjectNoRepoBlockOutsideRepo(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	fake.recent = demoRows()
	isolateEnv(t, srv.URL, srv.URL)
	out, _ := injectOut(t, t.TempDir())
	if strings.Contains(out, "Repo now") || out != demoInject {
		t.Fatalf("out = %q", out)
	}
}
