package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/brief"
	"github.com/jkapila/recallmem/internal/memory"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/summarize"
)

// offlineSetup isolates the env with engram down and writes local copies for project "demo".
func offlineSetup(t *testing.T) (cwd string) {
	t.Helper()
	isolateEnv(t, closedURL(t), closedURL(t))
	cwd = filepath.Join(t.TempDir(), "Demo")
	if err := os.MkdirAll(filepath.Join(cwd, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	bf, err := brief.BriefFile("demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(bf), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bf, []byte("## Project\nLocal brief body\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := memory.Update("demo", []memory.Item{{Kind: "fact", Key: "k1", Value: "keep it local"}}); err != nil {
		t.Fatal(err)
	}
	dir, _ := summarize.SessionsDir()
	for id, st := range map[string]summarize.SessionState{
		"old":   {Project: "demo", Checkpointed: "2026-01-01T00:00:00Z", Summary: "## Handoff\nold handoff"},
		"new":   {CWD: cwd, Checkpointed: "2026-02-01T00:00:00Z", Summary: "## Handoff\nnewest handoff"},
		"other": {Project: "other", Checkpointed: "2026-03-01T00:00:00Z", Summary: "## Handoff\nother project"},
	} {
		if err := summarize.SaveSession(dir, id, st); err != nil {
			t.Fatal(err)
		}
	}
	return cwd
}

func TestShowOfflineUsesLocalCopies(t *testing.T) {
	cwd := offlineSetup(t)
	var out, errOut bytes.Buffer
	if code := Run([]string{"show", "--cwd", cwd}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("show = %d: %s", code, errOut.String())
	}
	s := out.String()
	if !strings.HasPrefix(s, "(offline: engram unreachable; local copies)\n") {
		t.Fatalf("missing offline line: %q", s)
	}
	for _, want := range []string{"keep it local", "Local brief body", "newest handoff"} {
		if !strings.Contains(s, want) {
			t.Errorf("show output lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "old handoff") || strings.Contains(s, "other project") {
		t.Errorf("wrong session picked:\n%s", s)
	}
}

func TestBriefOfflinePrintsLocalFile(t *testing.T) {
	cwd := offlineSetup(t)
	var out, errOut bytes.Buffer
	if code := Run([]string{"brief", "--cwd", cwd}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("brief = %d: %s", code, errOut.String())
	}
	if want := "(offline: engram unreachable; local copies)\n## Project\nLocal brief body\n"; out.String() != want {
		t.Fatalf("brief = %q, want %q", out.String(), want)
	}
	// No local copy: exit 1 with a clear message.
	out.Reset()
	errOut.Reset()
	other := filepath.Join(t.TempDir(), "nothing")
	if code := Run([]string{"brief", "--cwd", other}, strings.NewReader(""), &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "no local brief for nothing") {
		t.Fatalf("brief without copy = %d, %q", code, errOut.String())
	}
}

func TestLocalProjectResolution(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(filepath.Join(root, ".engram"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, _ := json.Marshal(map[string]string{"project_name": "named"})
	if err := os.WriteFile(filepath.Join(root, ".engram", "config.json"), cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	e := store.NewEngram(0)
	e.Base = closedURL(t)
	if p, src, err := e.ProjectInfo(sub); err != nil || p != "named" {
		t.Fatalf("config walk-up = %q %q %v", p, src, err)
	}
	plain := filepath.Join(t.TempDir(), "MyFolder")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	if p, src, err := e.ProjectInfo(plain); err != nil || p != "myfolder" || src != store.SourceLocal {
		t.Fatalf("folder name = %q %q %v", p, src, err)
	}
}

func TestShowOfflineWithoutLocalCopies(t *testing.T) {
	isolateEnv(t, closedURL(t), closedURL(t))
	cwd := filepath.Join(t.TempDir(), "Empty")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	// A real repo, so the "Repo now" block gives the output something to put the line on.
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "first"}} {
		if b, err := exec.Command("git", append([]string{"-C", cwd}, args...)...).CombinedOutput(); err != nil {
			t.Skipf("git unavailable: %v %s", err, b)
		}
	}
	var out, errOut bytes.Buffer
	if code := Run([]string{"show", "--cwd", cwd}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("show = %d: %s", code, errOut.String())
	}
	if !strings.HasPrefix(out.String(), "(offline: engram unreachable; no local copies readable here)\n") {
		t.Fatalf("output: %q", out.String())
	}
}
