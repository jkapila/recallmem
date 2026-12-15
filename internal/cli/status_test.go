package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkapila/recallmem/internal/summarize"
)

// saveSessions writes fixture session state files beside done.json.
func saveSessions(t *testing.T, statePath string, sessions ...summarize.SessionState) {
	t.Helper()
	for _, st := range sessions {
		if err := summarize.SaveSession(summarize.SessionsDirFrom(statePath), st.Session, st); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStatusCountsUnsavedSessions(t *testing.T) {
	fake, srv := newFakeServers(t, "")
	fake.recent = demoRows()
	statePath := isolateEnv(t, srv.URL, srv.URL)
	saveSessions(t, statePath,
		summarize.SessionState{Session: "s1", Project: "demo", WaitingAllow: "demo"},
		summarize.SessionState{Session: "s2", WaitingAllow: "demo"},
		summarize.SessionState{Session: "s3", Project: "demo", LastError: "boom"},
		summarize.SessionState{Session: "s4", Project: "other", LastError: "boom"},
		summarize.SessionState{Session: "s5", LastError: "boom"},
		summarize.SessionState{Session: "s6", Project: "demo"}, // saved fine: not counted
	)
	if err := os.WriteFile(summarize.CatchUpPath(statePath), []byte(`{"last":"2026-12-08T10:00:00Z","caught":4}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := Run([]string{"status", "--cwd", "/work/demo"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("status = %d, stderr=%s", code, errOut.String())
	}
	for _, want := range []string{
		"project:       demo (source: config)",
		"last summary:  ",
		"brief:         0 bytes (local)",
		"not saved:     2 waiting for consent, 1 failed (all projects: 2, 3)",
		"catch-up:      last run " + time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC).Local().Format(time.DateTime) + ", 4 sessions caught in all",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestStatusEngramDownPrintsLocalParts(t *testing.T) {
	statePath := isolateEnv(t, closedURL(t), closedURL(t))
	saveSessions(t, statePath, summarize.SessionState{Session: "s1", WaitingAllow: "demo"})
	var out, errOut bytes.Buffer
	if code := Run([]string{"status", "--cwd", "/work/demo"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("status = %d", code)
	}
	if !strings.Contains(out.String(), "engram:        down") || !strings.Contains(out.String(), "all projects: 1 waiting for consent, 0 failed") ||
		!strings.Contains(out.String(), "catch-up:      never run") {
		t.Fatalf("status output:\n%s", out.String())
	}
}

const demoUnsaved = "RecallMem: 1 sessions not saved (1 waiting for consent: run recallmem allow demo)"

func TestInjectAndShowWarnAboutUnsavedSessions(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	fake, srv := newFakeServers(t, "")
	fake.recent = demoRows()
	statePath := isolateEnv(t, srv.URL, srv.URL)
	run := func(args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		in := strings.NewReader(`{"session_id":"s-now","cwd":"/work/demo"}`)
		if code := Run(args, in, &out, &errOut); code != 0 {
			t.Fatalf("%v = %d, stderr=%s", args, code, errOut.String())
		}
		return out.String()
	}

	// A session of another project gives no warning.
	saveSessions(t, statePath, summarize.SessionState{Session: "s-other", Project: "other", WaitingAllow: "other"})
	if got := run("show", "--cwd", "/work/demo"); strings.Contains(got, "not saved") {
		t.Fatalf("show warned with nothing unsaved for demo:\n%s", got)
	}
	if reply := claudeHookReply(t, run("inject", "--agent", "claude")); strings.Contains(reply.SystemMessage, "not saved") ||
		reply.HookSpecificOutput.AdditionalContext != demoInject {
		t.Fatalf("inject warned with nothing unsaved for demo: %+v", reply)
	}

	saveSessions(t, statePath, summarize.SessionState{Session: "s-w", WaitingAllow: "demo"})
	if got := run("show", "--cwd", "/work/demo"); strings.Count(got, "not saved") != 1 || !strings.HasSuffix(got, "\n\n"+demoUnsaved+"\n") {
		t.Fatalf("show output:\n%s", got)
	}
	reply := claudeHookReply(t, run("inject", "--agent", "claude"))
	if reply.HookSpecificOutput.AdditionalContext != demoInject+"\n"+demoUnsaved+"\n" {
		t.Fatalf("additionalContext = %q", reply.HookSpecificOutput.AdditionalContext)
	}
	if !strings.Contains(strings.SplitN(reply.SystemMessage, "\n", 2)[0], "· not saved: 1") {
		t.Fatalf("systemMessage = %q, want a not-saved count in the header", reply.SystemMessage)
	}
}

func TestStatusLastInjectIsPerProject(t *testing.T) {
	fake, srv := newFakeServers(t, "")
	fake.recent = demoRows()
	isolateEnv(t, srv.URL, srv.URL)
	run := func(args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		if code := Run(args, strings.NewReader(`{"session_id":"s-now","cwd":"/work/demo"}`), &out, &errOut); code != 0 {
			t.Fatalf("%v = %d %s", args, code, errOut.String())
		}
		return out.String()
	}
	run("inject", "--agent", "codex") // project demo
	st := run("status", "--cwd", "/work/demo")
	if !strings.Contains(st, "last inject:   codex 20") || strings.Contains(st, "none here") || strings.Contains(st, "unknown") {
		t.Fatalf("same project:\n%s", st)
	}
	g := lastInjectFile(t, "codex")
	b, _ := os.ReadFile(g)
	if !strings.HasPrefix(string(b), "<!-- recallmem project: demo -->\n") {
		t.Fatalf("global file:\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(g), "last-inject-codex-demo.md")); err != nil {
		t.Fatal(err)
	}
	// another folder's inject overwrote the global file: demo still has its own file
	os.WriteFile(g, []byte("<!-- recallmem project: other -->\nx"), 0o600)
	if st := run("status", "--cwd", "/work/demo"); !strings.Contains(st, "last inject:   codex 20") || strings.Contains(st, "none here") {
		t.Fatalf("per-project file ignored:\n%s", st)
	}
	os.Remove(filepath.Join(filepath.Dir(g), "last-inject-codex-demo.md"))
	if st := run("status", "--cwd", "/work/demo"); !strings.Contains(st, "codex none here (last 20") || !strings.Contains(st, " in other)") {
		t.Fatalf("other project:\n%s", st)
	}
	os.WriteFile(g, []byte("old text"), 0o600)
	if st := run("status", "--cwd", "/work/demo"); !strings.Contains(st, "(project unknown)") {
		t.Fatalf("old file:\n%s", st)
	}
}
