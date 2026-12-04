package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/summarize"
)

// A failed summary is recorded in the session state, and retry runs it again.
func TestRetryRunsFailedSessionAgain(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	statePath := isolateEnv(t, srv.URL, srv.URL)
	transcript, err := filepath.Abs("../../testdata/claude-session.jsonl")
	if err != nil {
		t.Fatal(err)
	}

	fake.llmStatus = 500
	var out, errOut bytes.Buffer
	args := []string{"summarize-run", "--agent", "claude", "--session", "s-fail", "--cwd", "/work/demo", "--transcript", transcript}
	if code := Run(args, strings.NewReader(""), &out, &errOut); code != 1 {
		t.Fatalf("failing summarize-run = %d, want 1; stderr=%s", code, errOut.String())
	}
	waiting, err := summarize.WaitingSessions(statePath)
	if err != nil || len(waiting) != 1 || waiting[0].Session != "s-fail" || !strings.Contains(waiting[0].LastError, "HTTP 500") {
		t.Fatalf("waiting = %+v, err %v", waiting, err)
	}
	if waiting[0].Mode != "end" || waiting[0].Agent != "claude" || waiting[0].CWD != "/work/demo" || waiting[0].ErrorAt == "" {
		t.Fatalf("failure record incomplete: %+v", waiting[0])
	}

	fake.llmStatus = 0
	out.Reset()
	errOut.Reset()
	if code := Run([]string{"retry"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("retry = %d, stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "[1/1] session s-fail") || !strings.Contains(out.String(), "ok") ||
		!strings.Contains(out.String(), "retry: 1 sessions, 0 failed") {
		t.Fatalf("retry output:\n%s", out.String())
	}
	if waiting, _ := summarize.WaitingSessions(statePath); len(waiting) != 0 {
		t.Fatalf("after a successful retry, waiting = %+v", waiting)
	}
	done, _ := state.LoadState(statePath)
	if _, ok := done["s-fail"]; !ok {
		t.Fatal("the retried session should be done")
	}
}

// --dry-run lists the waiting sessions and makes no LLM call; done sessions are left out.
func TestRetryDryRunMakesNoRequest(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	statePath := isolateEnv(t, srv.URL, srv.URL)
	if err := summarize.SaveSession(summarize.SessionsDirFrom(statePath), "s-waiting", summarize.SessionState{
		Session: "s-waiting", Agent: "claude", CWD: "/work/demo", Transcript: "/nonexistent.jsonl",
		LastError: "llm: HTTP 401: no API key", ErrorAt: "2026-12-04T10:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if err := summarize.SaveSession(summarize.SessionsDirFrom(statePath), "s-finished", summarize.SessionState{
		Session: "s-finished", Agent: "claude", CWD: "/work/demo", LastError: "old failure", ErrorAt: "2026-12-04T09:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if err := state.MarkDone(statePath, "s-finished"); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := Run([]string{"retry", "--dry-run"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("retry --dry-run = %d, stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "would retry session s-waiting") || strings.Contains(out.String(), "s-finished") {
		t.Fatalf("dry-run output:\n%s", out.String())
	}
	if fake.llmCalls != 0 {
		t.Fatalf("dry run made %d LLM calls", fake.llmCalls)
	}
}
