package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkapila/recallmem/internal/inject"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/summarize"
)

// firstRunDay fixes the clock for the first-session tests.
func firstRunDay(t *testing.T) {
	t.Helper()
	t0 := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	old := state.Now
	state.Now = func() time.Time { return t0 }
	t.Cleanup(func() { state.Now = old })
}

// injectOut runs the inject hook for a folder and returns the context it added and
// stderr. Claude Code gets hook JSON; the tests want the plain context text.
func injectOut(t *testing.T, cwd string) (string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	in := strings.NewReader(`{"session_id":"s-first","cwd":"` + cwd + `"}`)
	if code := Run([]string{"inject", "--agent", "claude"}, in, &out, &errOut); code != 0 {
		t.Fatalf("inject = %d, stderr=%s", code, errOut.String())
	}
	if out.Len() == 0 {
		return "", errOut.String()
	}
	return claudeHookReply(t, out.String()).HookSpecificOutput.AdditionalContext, errOut.String()
}

func projectsFile(t *testing.T) string {
	t.Helper()
	p, err := state.ProjectsPath()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFirstRunBlocks(t *testing.T) {
	const host = "llm.remote.example"
	tests := []struct {
		name   string
		llm    string // base_url host: the local fake or the remote host
		listed bool   // project is in privacy.remote_projects
		denied bool
		want   func(project string) string
		asked  bool // the state file records an ask
	}{
		{
			name: "local endpoint",
			llm:  "local",
			want: func(p string) string { return inject.FirstRunLocal(p) },
		},
		{
			name:  "remote, not allowed, asked",
			llm:   remoteHost,
			want:  func(p string) string { return inject.FirstRunAsk(p, host) },
			asked: true,
		},
		{
			name:   "remote, already allowed",
			llm:    remoteHost,
			listed: true,
			want:   func(p string) string { return inject.FirstRunAllowed(p, host) },
		},
		{
			name:   "remote, denied: nothing new",
			llm:    remoteHost,
			denied: true,
			want:   func(string) string { return "" },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			firstRunDay(t)
			_, srv := newFakeServers(t, validSummary)
			llm := srv.URL // the local fake, unless the case names the remote host
			if tt.llm == remoteHost {
				llm = remoteHost
			}
			isolateEnv(t, llm, srv.URL)
			if tt.listed {
				appendConfig(t, "[privacy]\nremote_projects = [\"demo\"]\n")
			}
			if tt.denied {
				if err := state.UpdateProject("demo", func(r *state.ProjectRecord) { r.Decision = state.DecisionDenied }); err != nil {
					t.Fatal(err)
				}
			}
			out, _ := injectOut(t, "/work/demo")
			if want := tt.want("demo"); out != want {
				t.Fatalf("stdout = %q\nwant   %q", out, want)
			}
			if len(out) >= inject.FirstRunBytes {
				t.Fatalf("block is %d bytes, want under %d", len(out), inject.FirstRunBytes)
			}
			m, err := state.LoadProjects(projectsFile(t))
			if err != nil {
				t.Fatal(err)
			}
			if got := m["demo"].Asked != ""; got != tt.asked {
				t.Fatalf("asked recorded = %v, want %v (state %+v)", got, tt.asked, m["demo"])
			}
			if tt.asked && m["demo"].Asked != "2026-12-04" {
				t.Fatalf("asked date = %q", m["demo"].Asked)
			}
		})
	}
}

// The ask is printed every session until the user decides, so the agent can ask again.
func TestFirstRunAskRepeatsUntilDecided(t *testing.T) {
	firstRunDay(t)
	_, srv := newFakeServers(t, validSummary)
	isolateEnv(t, remoteHost, srv.URL)
	first, _ := injectOut(t, "/work/demo")
	second, _ := injectOut(t, "/work/demo")
	if first == "" || first != second {
		t.Fatalf("second session prints %q, first printed %q", second, first)
	}
}

func TestFirstRunEngramDownPrintsNothingAndRecordsNothing(t *testing.T) {
	firstRunDay(t)
	isolateEnv(t, closedURL(t), closedURL(t))
	out, _ := injectOut(t, "/work/demo")
	if out != "" {
		t.Fatalf("stdout = %q, want nothing", out)
	}
	if _, err := os.Stat(projectsFile(t)); !os.IsNotExist(err) {
		t.Fatalf("projects.json must not be written when engram is down: %v", err)
	}
}

// A project that has memory keeps today's output: no first-session block.
func TestFirstRunSkippedWhenProjectHasMemory(t *testing.T) {
	firstRunDay(t)
	fake, srv := newFakeServers(t, validSummary)
	fake.recent = demoRows()
	isolateEnv(t, remoteHost, srv.URL)
	out, _ := injectOut(t, "/work/demo")
	if out != demoInject {
		t.Fatalf("stdout = %q, want the usual context", out)
	}
}

// show prints the same block but never records an ask.
func TestShowPrintsFirstRunWithoutRecording(t *testing.T) {
	firstRunDay(t)
	_, srv := newFakeServers(t, validSummary)
	isolateEnv(t, remoteHost, srv.URL)
	var out, errOut bytes.Buffer
	if code := Run([]string{"show", "--cwd", "/work/demo"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("show = %d, stderr=%s", code, errOut.String())
	}
	if out.String() != inject.FirstRunAsk("demo", "llm.remote.example") {
		t.Fatalf("show printed %q", out.String())
	}
	if _, err := os.Stat(projectsFile(t)); !os.IsNotExist(err) {
		t.Fatalf("show must not write projects.json: %v", err)
	}
}

// A state file that does not parse means the decision is unknown: say nothing new, and do not ask.
func TestFirstRunCorruptStateSaysNothing(t *testing.T) {
	firstRunDay(t)
	_, srv := newFakeServers(t, validSummary)
	isolateEnv(t, remoteHost, srv.URL)
	if err := os.MkdirAll(filepath.Dir(projectsFile(t)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(projectsFile(t), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut := injectOut(t, "/work/demo")
	if out != "" || !strings.Contains(errOut, "projects.json") {
		t.Fatalf("stdout=%q stderr=%q, want nothing and a warning", out, errOut)
	}
}

// Antigravity gets the block inside its injectSteps JSON.
func TestFirstRunAntigravityInjectSteps(t *testing.T) {
	firstRunDay(t)
	_, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)
	old := summarize.StartSweep
	summarize.StartSweep = func([]string, string) error { return nil }
	t.Cleanup(func() { summarize.StartSweep = old })
	var out, errOut bytes.Buffer
	in := strings.NewReader(`{"conversationId":"c-new","cwd":"/work/demo"}`)
	if code := Run([]string{"inject", "--agent", "antigravity"}, in, &out, &errOut); code != 0 {
		t.Fatalf("inject = %d, stderr=%s", code, errOut.String())
	}
	var reply struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal(out.Bytes(), &reply); err != nil || len(reply.InjectSteps) != 1 {
		t.Fatalf("reply = %s (%v)", out.String(), err)
	}
	if got := reply.InjectSteps[0].SystemMessage.SystemMessage; got != inject.FirstRunLocal("demo") {
		t.Fatalf("systemMessage = %q", got)
	}
}

// doctor lists each asked-but-undecided project and says which are denied.
func TestDoctorListsUndecidedAndDenied(t *testing.T) {
	isolateEnv(t, closedURL(t), closedURL(t))
	for name, rec := range map[string]state.ProjectRecord{
		"waiting": {Asked: "2026-12-04"},
		"refused": {Asked: "2026-12-03", Decision: state.DecisionDenied},
		"yes":     {Decision: state.DecisionAllowed},
	} {
		if err := state.UpdateProject(name, func(r *state.ProjectRecord) { *r = rec }); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	r := &doctorReport{out: &buf}
	checkFirstRun(r)
	r.render(true)
	got := buf.String()
	if !strings.Contains(got, "! projects: waiting was asked on 2026-12-04 and is undecided") {
		t.Fatalf("undecided project not listed:\n%s", got)
	}
	if !strings.Contains(got, "✓ projects: refused is denied") {
		t.Fatalf("denied project not listed:\n%s", got)
	}
	if strings.Contains(got, "yes") || r.failed() {
		t.Fatalf("allowed project listed, or doctor failed:\n%s", got)
	}
}
