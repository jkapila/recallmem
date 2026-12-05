package cli

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkapila/recallmem/internal/brief"
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
)

// fakeSecret matches the GitHub token rule, so redaction must mask it before the LLM call.
const fakeSecret = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"

// writeDocs writes files into a new temp folder and returns the folder.
func writeDocs(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// bigReadme is a README over the cap: the secret is near the top, a tail marker past the cap.
func bigReadme() string {
	return "# Demo\nUse token " + fakeSecret + " for the demo.\n" +
		"<private>private note that must not leave</private>\n" +
		strings.Repeat("filler line of project text\n", 400) +
		"TAIL-MARK-PAST-CAP\n"
}

func TestStarterInputCapsAndDropsPrivateSpans(t *testing.T) {
	dir := writeDocs(t, map[string]string{"README.md": bigReadme(), "AGENTS.md": "# Agents\nRule one.\n"})
	text, used, err := brief.StarterInput(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(text) > brief.StarterBytes {
		t.Fatalf("starter input is %d bytes, cap is %d", len(text), brief.StarterBytes)
	}
	if strings.Contains(text, "TAIL-MARK-PAST-CAP") {
		t.Fatalf("text past the cap was sent")
	}
	if strings.Contains(text, "private note") {
		t.Fatalf("<private> span was not removed")
	}
	if len(used) == 0 || used[0] != "README.md" {
		t.Fatalf("files used = %v, want README.md first", used)
	}
}

func TestStarterInputOrderAndMissingFiles(t *testing.T) {
	dir := writeDocs(t, map[string]string{"CLAUDE.md": "claude", "README.md": "readme"})
	if got := brief.StarterDocs(dir); strings.Join(got, ",") != "README.md,CLAUDE.md" {
		t.Fatalf("starterDocs = %v, want README.md then CLAUDE.md", got)
	}
	if got := brief.StarterDocs(t.TempDir()); len(got) != 0 {
		t.Fatalf("starterDocs with no docs = %v", got)
	}
}

// The git root holds the docs, even when the hook runs in a subfolder.
func TestGitRootOrWalksUp(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "pkg", "inner")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := brief.GitRootOr(sub); got != root {
		t.Fatalf("gitRootOr(%s) = %s, want %s", sub, got, root)
	}
	bare := t.TempDir()
	if got := brief.GitRootOr(bare); got != bare {
		t.Fatalf("no git root: got %s, want the cwd %s", got, bare)
	}
}

// The brief is redacted before the LLM call, capped, and saved like the project brief.
func TestStarterRunRedactsCapsAndSaves(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)
	fake.recent = []map[string]any{{"type": "project_brief", "content": "CURRENT-BRIEF-MARKER"}}
	dir := writeDocs(t, map[string]string{"README.md": bigReadme()})
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	var logw bytes.Buffer
	if err := brief.RunStarter(t.Context(), cfg, store.NewEngram(5*time.Second), "demo", dir, &logw); err != nil {
		t.Fatalf("runStarter: %v\n%s", err, logw.String())
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.briefBodies) != 1 {
		t.Fatalf("brief calls = %d, want 1", len(fake.briefBodies))
	}
	body := fake.briefBodies[0]
	if !strings.Contains(userContent(t, body), "CURRENT BRIEF:\nCURRENT-BRIEF-MARKER") {
		t.Fatalf("existing brief was not passed to the LLM")
	}
	if strings.Contains(body, fakeSecret) || strings.Contains(body, "ghp_") {
		t.Fatalf("the secret reached the LLM")
	}
	if !strings.Contains(body, "[REDACTED:github-token]") {
		t.Fatalf("redaction marker missing from the LLM input")
	}
	if strings.Contains(body, "TAIL-MARK-PAST-CAP") || strings.Contains(body, "private note") {
		t.Fatalf("text past the cap, or a private span, reached the LLM")
	}
	saved := false
	for _, o := range fake.observations {
		if o["type"] == store.BriefType && o["topic_key"] == "recallmem/project/demo" {
			saved = true
		}
	}
	if !saved {
		t.Fatalf("starter brief was not saved under the project brief topic key")
	}
	if !strings.Contains(logw.String(), "starter brief for demo saved from README.md") {
		t.Fatalf("log = %q", logw.String())
	}
}

func TestStarterMaxInputBytesNonpositiveUsesDefault(t *testing.T) {
	for _, value := range []string{"0", "-1"} {
		t.Run(value, func(t *testing.T) {
			_, srv := newFakeServers(t, validSummary)
			isolateEnv(t, srv.URL, srv.URL)
			appendConfig(t, "[starter]\nmax_input_bytes = "+value+"\n")
			cfg, err := config.LoadConfig()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.StarterMaxInputBytes != 131072 {
				t.Fatalf("starter max_input_bytes = %d, want default 131072", cfg.StarterMaxInputBytes)
			}
		})
	}
}

// A remote endpoint sends the starter brief only for an allowed project, with redaction forced on.
func TestStarterRunRemoteNeedsAllowList(t *testing.T) {
	tests := []struct {
		name    string
		listed  bool
		wantLLM int
	}{
		{"not listed: nothing sent", false, 0},
		{"listed: sent redacted", true, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake, srv := newFakeServers(t, validSummary)
			old := http.DefaultClient.Transport
			http.DefaultClient.Transport = remoteTransport{target: srv.URL}
			t.Cleanup(func() { http.DefaultClient.Transport = old })
			isolateEnv(t, remoteHost, srv.URL)
			if tt.listed {
				appendConfig(t, "[privacy]\nremote_projects = [\"demo\"]\n")
			}
			cfg, err := config.LoadConfig()
			if err != nil {
				t.Fatal(err)
			}
			dir := writeDocs(t, map[string]string{"README.md": "# Demo\nToken " + fakeSecret + "\n"})
			var logw bytes.Buffer
			if err := brief.RunStarter(t.Context(), cfg, store.NewEngram(5*time.Second), "demo", dir, &logw); err != nil {
				t.Fatalf("runStarter: %v\n%s", err, logw.String())
			}
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if len(fake.briefBodies) != tt.wantLLM {
				t.Fatalf("brief calls = %d, want %d\n%s", len(fake.briefBodies), tt.wantLLM, logw.String())
			}
			for _, b := range fake.briefBodies {
				if strings.Contains(b, fakeSecret) {
					t.Fatalf("the secret reached the remote LLM")
				}
			}
		})
	}
}

// inject starts the starter once per project, only for an allowed project with docs.
func TestInjectStartsStarterOncePerProject(t *testing.T) {
	firstRunDay(t)
	tests := []struct {
		name    string
		listed  bool
		remote  bool
		docs    bool
		wantRun int
	}{
		{"local with docs", false, false, true, 1},
		{"remote allowed with docs", true, true, true, 1},
		{"remote not allowed: no job", false, true, true, 0},
		{"local without docs: no job", false, false, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, srv := newFakeServers(t, validSummary)
			llm := srv.URL
			if tt.remote {
				llm = remoteHost
			}
			isolateEnv(t, llm, srv.URL)
			if tt.listed {
				appendConfig(t, "[privacy]\nremote_projects = [\"demo\"]\n")
			}
			dir := t.TempDir()
			if tt.docs {
				dir = writeDocs(t, map[string]string{"README.md": "# Demo\n"})
			}
			var launched [][]string
			old := brief.StartStarter
			brief.StartStarter = func(args []string, _ string) error { launched = append(launched, args); return nil }
			t.Cleanup(func() { brief.StartStarter = old })

			injectOut(t, dir)
			injectOut(t, dir)
			if len(launched) != tt.wantRun {
				t.Fatalf("starter launched %d times, want %d: %v", len(launched), tt.wantRun, launched)
			}
			if tt.wantRun == 1 {
				want := "starter-run --project demo --cwd " + dir
				if got := strings.Join(launched[0], " "); got != want {
					t.Fatalf("launched %q, want %q", got, want)
				}
				m, err := state.LoadProjects(projectsFile(t))
				if err != nil || m["demo"].StarterLast == "" {
					t.Fatalf("starter attempt not recorded: %+v %v", m, err)
				}
			}
		})
	}
}

// A failed starter is recorded and retried by a later session, at most once an hour
// and three times in all. A saved one is done.
func TestStarterRetriesFailuresHourlyUpToThree(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	fake.llmStatus = http.StatusInternalServerError // every LLM call fails
	isolateEnv(t, srv.URL, srv.URL)
	dir := writeDocs(t, map[string]string{"README.md": "# Demo\n"})
	cur := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	oldNow := state.Now
	state.Now = func() time.Time { return cur }
	t.Cleanup(func() { state.Now = oldNow })
	var launched int
	old := brief.StartStarter
	brief.StartStarter = func([]string, string) error { launched++; return nil }
	t.Cleanup(func() { brief.StartStarter = old })
	job := func() {
		var errOut bytes.Buffer
		if code := brief.CmdStarterRun([]string{"--project", "demo", "--cwd", dir}, &errOut); code == 0 {
			t.Fatalf("starter succeeded with the LLM down: %s", errOut.String())
		}
	}
	steps := []struct {
		at         time.Duration
		wantLaunch int // total launches after the inject at this time
	}{
		{0, 1},
		{30 * time.Minute, 1}, // within the hour: no retry
		{time.Hour, 2},
		{2 * time.Hour, 3},
		{5 * time.Hour, 3}, // three tries used: no more
	}
	for _, s := range steps {
		cur = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC).Add(s.at)
		before := launched
		injectOut(t, dir)
		if launched != s.wantLaunch {
			t.Fatalf("at +%s: launches = %d, want %d", s.at, launched, s.wantLaunch)
		}
		if launched > before {
			job() // the detached job runs once per launch
		}
	}
	m, _ := state.LoadProjects(projectsFile(t))
	if m["demo"].StarterTries != 3 || m["demo"].Starter != "" {
		t.Fatalf("record = %+v, want 3 tries and no saved starter", m["demo"])
	}
}

func TestStarterSuccessIsDoneAndNotRetried(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)
	dir := writeDocs(t, map[string]string{"README.md": "# Demo\n"})
	cur := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	oldNow := state.Now
	state.Now = func() time.Time { return cur }
	t.Cleanup(func() { state.Now = oldNow })
	var launched int
	old := brief.StartStarter
	brief.StartStarter = func([]string, string) error { launched++; return nil }
	t.Cleanup(func() { brief.StartStarter = old })
	injectOut(t, dir)
	var errOut bytes.Buffer
	if code := brief.CmdStarterRun([]string{"--project", "demo", "--cwd", dir}, &errOut); code != 0 {
		t.Fatalf("starter-run = %d: %s", code, errOut.String())
	}
	m, _ := state.LoadProjects(projectsFile(t))
	if m["demo"].Starter == "" || m["demo"].StarterTries != 0 {
		t.Fatalf("record = %+v, want a saved starter", m["demo"])
	}
	cur = cur.Add(5 * time.Hour)
	injectOut(t, dir)
	if launched != 1 || len(fake.briefBodies) != 1 {
		t.Fatalf("launches = %d, brief calls = %d; a saved starter must not run again", launched, len(fake.briefBodies))
	}
}
