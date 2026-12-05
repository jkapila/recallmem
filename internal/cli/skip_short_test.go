package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/inject"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/summarize"
)

// shortTranscript is a session with one short exchange, well under 200 tokens.
func shortTranscript(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "short.jsonl")
	appendTranscript(t, path, claudeEvent("user", "hi", 0), claudeEvent("assistant", "hello", 0))
	return path
}

func TestShortSessionEndIsLoggedAndMarkedDone(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	statePath := isolateEnv(t, srv.URL, srv.URL)
	summarize.MinSummaryTokens = 200
	t.Cleanup(func() { summarize.MinSummaryTokens = 0 })

	var out, errOut bytes.Buffer
	args := []string{"summarize-run", "--agent", "claude", "--session", "s-short", "--cwd", "/work/demo", "--transcript", shortTranscript(t)}
	if code := Run(args, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("summarize-run = %d, stderr=%s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "session s-short: skipped, too short (") {
		t.Fatalf("no skip line in log: %q", errOut.String())
	}
	if fake.llmCalls != 0 {
		t.Fatalf("a short session reached the LLM %d times", fake.llmCalls)
	}
	done, _ := state.LoadState(statePath)
	if _, ok := done["s-short"]; !ok {
		t.Fatal("SessionEnd should mark a short session done")
	}
}

func TestShortCheckpointIsLoggedButNotDone(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	statePath := isolateEnv(t, srv.URL, srv.URL)
	summarize.MinSummaryTokens = 200
	t.Cleanup(func() { summarize.MinSummaryTokens = 0 })

	var out, errOut bytes.Buffer
	args := []string{"summarize-run", "--mode", "checkpoint", "--agent", "claude", "--session", "s-short-cp", "--cwd", "/work/demo", "--transcript", shortTranscript(t)}
	if code := Run(args, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("summarize-run = %d, stderr=%s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "session s-short-cp: skipped, too short (") {
		t.Fatalf("no skip line in log: %q", errOut.String())
	}
	if fake.llmCalls != 0 {
		t.Fatalf("a short checkpoint reached the LLM %d times", fake.llmCalls)
	}
	done, _ := state.LoadState(statePath)
	if _, ok := done["s-short-cp"]; ok {
		t.Fatal("a checkpoint must not mark the session done")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(statePath), "sessions", "s-short-cp.json")); err == nil {
		st, _ := summarize.LoadSession(filepath.Join(filepath.Dir(statePath), "sessions"), "s-short-cp")
		if st.Offset != 0 {
			t.Fatalf("offset moved to %d for a skipped checkpoint", st.Offset)
		}
	}
}

func TestBriefHeadingsDemotedUnderProjectBrief(t *testing.T) {
	obs := []store.Observation{{Type: store.BriefType, Content: "## Overall goal\nShip retry.\n## Decisions\n- Use fakes (seen 2026-12-04)"}}
	got, _ := inject.RenderInject(obs, config.DefaultConfig())
	want := "## Project brief\n### Overall goal\nShip retry.\n### Decisions\n- Use fakes\n"
	if got != want {
		t.Fatalf("inject =\n%q\nwant\n%q", got, want)
	}
}

func TestMissingTranscriptAtEndIsMarkedDone(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	statePath := isolateEnv(t, srv.URL, srv.URL)

	var out, errOut bytes.Buffer
	missing := filepath.Join(t.TempDir(), "never-written.jsonl")
	args := []string{"summarize-run", "--agent", "claude", "--session", "s-none", "--cwd", "/work/demo", "--transcript", missing}
	if code := Run(args, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("summarize-run = %d, stderr=%s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "session s-none: skipped, no transcript was written") {
		t.Fatalf("no skip line in log: %q", errOut.String())
	}
	if fake.llmCalls != 0 {
		t.Fatalf("a missing transcript reached the LLM %d times", fake.llmCalls)
	}
	done, _ := state.LoadState(statePath)
	if _, ok := done["s-none"]; !ok {
		t.Fatal("a session with no transcript should be marked done, not retried")
	}
}
