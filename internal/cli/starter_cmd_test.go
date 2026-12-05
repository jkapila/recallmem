package cli

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/brief"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/summarize"
)

// runStarterCmd runs `recallmem starter` with a stubbed terminal check and the given stdin.
func runStarterCmd(t *testing.T, tty bool, stdin string, args ...string) (int, string) {
	t.Helper()
	old := isTerminal
	isTerminal = func() bool { return tty }
	t.Cleanup(func() { isTerminal = old })
	var out, errOut bytes.Buffer
	code := Run(append([]string{"starter"}, args...), strings.NewReader(stdin), &out, &errOut)
	return code, out.String() + errOut.String()
}

func starterRemote(t *testing.T) (*fakeServers, string) {
	t.Helper()
	fake, srv := newFakeServers(t, validSummary)
	old := http.DefaultClient.Transport
	http.DefaultClient.Transport = remoteTransport{target: srv.URL}
	t.Cleanup(func() { http.DefaultClient.Transport = old })
	isolateEnv(t, remoteHost, srv.URL)
	return fake, writeDocs(t, map[string]string{"README.md": "# Demo\n"})
}

func configPath() string {
	return filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "recallmem", "config.toml")
}

func TestStarterAsksThenAllowsAndBuilds(t *testing.T) {
	fake, dir := starterRemote(t)
	code, o := runStarterCmd(t, true, "y\n", "--cwd", dir)
	if code != 0 || !strings.Contains(o, "Send redacted summaries of demo to llm.remote.example? [y/N] ") || strings.Contains(o, "A brief already exists") {
		t.Fatalf("code %d:\n%s", code, o)
	}
	cfg, _ := os.ReadFile(configPath())
	if !strings.Contains(string(cfg), `"demo"`) {
		t.Fatalf("demo not in remote_projects:\n%s", cfg)
	}
	if _, err := os.Stat(configPath() + ".bak"); err != nil {
		t.Fatalf("no backup: %v", err)
	}
	if len(fake.briefBodies) != 1 || !strings.Contains(o, "starter brief for demo saved") {
		t.Fatalf("brief calls %d:\n%s", len(fake.briefBodies), o)
	}
}

func TestStarterPromptNotesExistingBrief(t *testing.T) {
	fake, dir := starterRemote(t)
	existing := strings.Repeat("B", 1025)
	fake.recent = []map[string]any{{"type": "project_brief", "content": existing}}
	code, output := runStarterCmd(t, true, "y\n", "--cwd", dir)
	if code != 0 || !strings.Contains(output, "A brief already exists (2 KB); the starter will merge into it.") {
		t.Fatalf("code %d:\n%s", code, output)
	}
	if len(fake.briefBodies) != 1 || !strings.Contains(userContent(t, fake.briefBodies[0]), "CURRENT BRIEF:\n"+existing) {
		t.Fatalf("existing brief was not passed to the starter: %d calls", len(fake.briefBodies))
	}
}

func TestStarterDeclinedOrNoTerminalSendsNothing(t *testing.T) {
	tests := []struct {
		name  string
		tty   bool
		stdin string
		want  string
	}{
		{"answer n", true, "n\n", "nothing was sent"},
		{"empty answer", true, "\n", "nothing was sent"},
		{"no terminal", false, "y\n", "recallmem allow demo"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake, dir := starterRemote(t)
			before, _ := os.ReadFile(configPath())
			code, o := runStarterCmd(t, tt.tty, tt.stdin, "--cwd", dir)
			after, _ := os.ReadFile(configPath())
			if code != 0 || !strings.Contains(o, tt.want) || len(fake.briefBodies) != 0 || fake.llmCalls != 0 || string(before) != string(after) {
				t.Fatalf("code %d, llm %d, config changed %v:\n%s", code, fake.llmCalls, string(before) != string(after), o)
			}
		})
	}
}

func TestStarterYesFlagAllowsWithoutTerminal(t *testing.T) {
	fake, dir := starterRemote(t)
	if code, o := runStarterCmd(t, false, "", "--cwd", dir, "--yes"); code != 0 || len(fake.briefBodies) != 1 {
		t.Fatalf("code %d, brief calls %d:\n%s", code, len(fake.briefBodies), o)
	}
}

func TestStarterRunDotResolvesProjectFromCwd(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)
	dir := writeDocs(t, map[string]string{"README.md": "# Demo\n"})
	var errOut bytes.Buffer
	if code := brief.CmdStarterRun([]string{"--project", ".", "--cwd", dir}, &errOut); code != 0 {
		t.Fatalf("code %d: %s", code, errOut.String())
	}
	if fake.projectCwd != dir || len(fake.briefBodies) != 1 {
		t.Fatalf("asked cwd %q, brief calls %d", fake.projectCwd, len(fake.briefBodies))
	}
	if m, _ := state.LoadProjects(projectsFile(t)); m["demo"].Starter == "" {
		t.Fatalf("project not recorded under demo: %+v", m)
	}
}

func TestRetryClear(t *testing.T) {
	_, srv := newFakeServers(t, validSummary)
	statePath := isolateEnv(t, srv.URL, srv.URL)
	dir := summarize.SessionsDirFrom(statePath)
	for _, st := range []summarize.SessionState{
		{Session: "s-failed", Agent: "claude", CWD: "/work/demo", LastError: "boom", ErrorAt: "2026-12-04T10:00:00Z"},
		{Session: "s-wait", Agent: "claude", CWD: "/work/demo", WaitingAllow: "demo"},
	} {
		if err := summarize.SaveSession(dir, st.Session, st); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) string {
		var out, errOut bytes.Buffer
		if code := Run(append([]string{"retry"}, args...), strings.NewReader(""), &out, &errOut); code != 0 {
			t.Fatalf("retry %v = %d: %s", args, code, errOut.String())
		}
		return out.String()
	}
	if o := run("--clear", "--dry-run"); !strings.Contains(o, "s-failed") || strings.Contains(o, "s-wait") {
		t.Fatalf("dry run:\n%s", o)
	}
	if done, _ := state.LoadState(statePath); len(done) != 0 {
		t.Fatalf("dry run wrote done: %v", done)
	}
	if o := run("--clear"); !strings.Contains(o, "cleared 1 sessions") {
		t.Fatalf("clear:\n%s", o)
	}
	done, _ := state.LoadState(statePath)
	if _, ok := done["s-failed"]; !ok || len(done) != 1 {
		t.Fatalf("done = %v, want only s-failed", done)
	}
	if o := run("--clear", "--waiting"); !strings.Contains(o, "cleared 1 sessions") {
		t.Fatalf("clear --waiting:\n%s", o)
	}
	if done, _ := state.LoadState(statePath); len(done) != 2 {
		t.Fatalf("done = %v, want both", done)
	}
}
