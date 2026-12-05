package cli

import (
	"bytes"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/summarize"
)

// catchUpSession saves a checkpointed session state whose transcript was last written age ago.
func catchUpSession(t *testing.T, statePath, id string, age time.Duration, change func(*summarize.SessionState)) {
	t.Helper()
	tr := claudeTranscript(t, "Add a retry to the upload client.")
	at := time.Now().Add(-age)
	if err := os.Chtimes(tr, at, at); err != nil {
		t.Fatal(err)
	}
	st := summarize.SessionState{Session: id, Agent: "claude", CWD: "/work/demo", Transcript: tr, LastScan: "2026-12-04T10:00:00Z"}
	if change != nil {
		change(&st)
	}
	if err := summarize.SaveSession(summarize.SessionsDirFrom(statePath), id, st); err != nil {
		t.Fatal(err)
	}
}

func runCatchUp(t *testing.T, statePath, current string) error {
	t.Helper()
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	return summarize.CatchUpRun(t.Context(), cfg, store.NewEngram(5*time.Second), statePath, current, &strings.Builder{})
}

// A stale checkpointed session gets its end summary under the normal topic key; the
// rest (recent, current, failed, waiting, done) are left alone. A second pass within
// 10 minutes does nothing.
func TestCatchUpSelectionAndThrottle(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	statePath := isolateEnv(t, srv.URL, srv.URL)
	catchUpSession(t, statePath, "s-stale", time.Hour, nil)
	catchUpSession(t, statePath, "s-recent", 5*time.Minute, nil)
	catchUpSession(t, statePath, "s-current", time.Hour, nil)
	catchUpSession(t, statePath, "s-failed", time.Hour, func(s *summarize.SessionState) { s.LastError = "boom" })
	catchUpSession(t, statePath, "s-wait", time.Hour, func(s *summarize.SessionState) { s.WaitingAllow = "demo" })
	catchUpSession(t, statePath, "s-done", time.Hour, nil)
	catchUpSession(t, statePath, "s-agy", time.Hour, func(s *summarize.SessionState) { s.Agent = "antigravity" })
	if err := state.MarkDone(statePath, "s-done"); err != nil {
		t.Fatal(err)
	}

	if err := runCatchUp(t, statePath, "s-current"); err != nil {
		t.Fatal(err)
	}
	done, _ := state.LoadState(statePath)
	if _, ok := done["s-stale"]; !ok || len(done) != 2 { // s-done was there before
		t.Fatalf("done = %v, want s-stale and s-done only", done)
	}
	fake.mu.Lock()
	var topics []any
	for _, o := range fake.observations {
		if k, _ := o["topic_key"].(string); strings.HasPrefix(k, "recallmem/session/") {
			topics = append(topics, k)
		}
	}
	calls := fake.llmCalls - len(fake.briefBodies) // the brief update is the second call
	fake.mu.Unlock()
	if calls != 1 || len(topics) != 1 || topics[0] != "recallmem/session/s-stale" {
		t.Fatalf("summary calls %d, topics %v; want one call under the end topic key", calls, topics)
	}
	if c, _ := summarize.LoadCatchUp(summarize.CatchUpPath(statePath)); c.Caught != 1 || c.Last == "" {
		t.Fatalf("catchup.json = %+v", c)
	}

	// Throttled: another stale session waits for the next pass.
	catchUpSession(t, statePath, "s-stale2", time.Hour, nil)
	if err := runCatchUp(t, statePath, "s-current"); err != nil {
		t.Fatal(err)
	}
	if done, _ := state.LoadState(statePath); len(done) != 2 {
		t.Fatalf("second pass within 10 minutes ran: %v", done)
	}
}

// An unlisted project on a remote endpoint sends nothing and waits for allow.
func TestCatchUpUnlistedProjectWaitsForAllow(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	old := http.DefaultClient.Transport
	http.DefaultClient.Transport = remoteTransport{target: srv.URL}
	t.Cleanup(func() { http.DefaultClient.Transport = old })
	statePath := isolateEnv(t, remoteHost, srv.URL)
	catchUpSession(t, statePath, "s-stale", time.Hour, nil)
	if err := runCatchUp(t, statePath, ""); err != nil {
		t.Fatal(err)
	}
	st, _ := summarize.LoadSession(summarize.SessionsDirFrom(statePath), "s-stale")
	fake.mu.Lock()
	calls := fake.llmCalls
	fake.mu.Unlock()
	if st.WaitingAllow != "demo" || calls != 0 {
		t.Fatalf("waiting_allow %q, llm calls %d; want demo and 0", st.WaitingAllow, calls)
	}
	if done, _ := state.LoadState(statePath); len(done) != 0 {
		t.Fatalf("done = %v", done)
	}
}

// inject starts the pass detached with its own session id, and returns without running
// it; once a pass has begun, the next inject starts nothing.
func TestInjectLaunchesCatchUpOncePerWindow(t *testing.T) {
	_, srv := newFakeServers(t, validSummary)
	statePath := isolateEnv(t, srv.URL, srv.URL)
	var starts [][]string
	summarize.StartCatchUp = func(a []string, _ string) error { starts = append(starts, a); return nil }
	inject := func() {
		var out, errOut bytes.Buffer
		in := strings.NewReader(`{"session_id":"s-now","cwd":"/work/demo"}`)
		if code := Run([]string{"inject", "--agent", "claude"}, in, &out, &errOut); code != 0 {
			t.Fatalf("inject = %d: %s", code, errOut.String())
		}
	}
	inject()
	if len(starts) != 1 || strings.Join(starts[0], " ") != "catchup --session s-now" {
		t.Fatalf("starts = %v", starts)
	}
	if err := runCatchUp(t, statePath, "s-now"); err != nil { // the detached run writes the timestamp
		t.Fatal(err)
	}
	inject()
	if len(starts) != 1 {
		t.Fatalf("second inject within 10 minutes started again: %v", starts)
	}
}
