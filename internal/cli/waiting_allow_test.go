package cli

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/summarize"
)

// A session of an unlisted project is kept (waiting_allow, not done), retry leaves it
// alone and sends nothing, deny keeps it waiting, and after allow retry summarizes it.
func TestWaitingAllowSessionLifecycle(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	old := http.DefaultClient.Transport
	http.DefaultClient.Transport = remoteTransport{target: srv.URL}
	t.Cleanup(func() { http.DefaultClient.Transport = old })
	statePath := isolateEnv(t, remoteHost, srv.URL)
	var started [][]string
	summarize.StartRetry = func(a []string, _ string) error { started = append(started, a); return nil }
	transcript := claudeTranscript(t, "Add a retry to the upload client.")
	calls := func() int { fake.mu.Lock(); defer fake.mu.Unlock(); return fake.llmCalls }
	run := func(args ...string) (int, string) {
		var out, errOut bytes.Buffer
		code := Run(args, strings.NewReader(""), &out, &errOut)
		return code, out.String() + errOut.String()
	}

	if code, o := run("summarize-run", "--agent", "claude", "--session", "s-w", "--cwd", "/work/demo", "--transcript", transcript); code != 0 {
		t.Fatalf("summarize-run = %d: %s", code, o)
	}
	st, err := summarize.LoadSession(summarize.SessionsDirFrom(statePath), "s-w")
	if err != nil || st.WaitingAllow != "demo" || st.LastError != "" || st.Transcript != transcript || st.CWD != "/work/demo" {
		t.Fatalf("session state = %+v, err %v", st, err)
	}
	if done, _ := state.LoadState(statePath); len(done) != 0 || calls() != 0 {
		t.Fatalf("done = %v, llm calls = %d; want none", done, calls())
	}

	if code, o := run("retry"); code != 0 || calls() != 0 {
		t.Fatalf("retry while unlisted = %d, calls %d: %s", code, calls(), o)
	}
	if _, o := run("retry", "--dry-run"); !strings.Contains(o, "waiting for allow: session s-w") {
		t.Fatalf("dry-run output:\n%s", o)
	}

	if code, o := run("deny", "demo"); code != 0 {
		t.Fatalf("deny = %d: %s", code, o)
	}
	if code, _ := run("retry"); code != 0 || calls() != 0 {
		t.Fatalf("retry after deny: code %d, calls %d", code, calls())
	}
	if n := summarize.CountWaitingAllow(statePath, "demo"); n != 1 {
		t.Fatalf("waiting after deny = %d", n)
	}

	code, o := run("allow", "demo")
	if code != 0 || !strings.Contains(o, "1 waiting sessions of demo will be summarized") {
		t.Fatalf("allow = %d: %s", code, o)
	}
	if len(started) != 1 || strings.Join(started[0], " ") != "retry --project demo" {
		t.Fatalf("detached retry = %v", started)
	}
	if code, o := run("retry", "--project", "demo"); code != 0 || !strings.Contains(o, "retry: 1 sessions, 0 failed") {
		t.Fatalf("retry after allow = %d: %s", code, o)
	}
	if calls() == 0 {
		t.Fatal("llm was not called after allow")
	}
	if done, _ := state.LoadState(statePath); func() bool { _, ok := done["s-w"]; return !ok }() {
		t.Fatalf("session not done: %v", done)
	}
	if st, _ := summarize.LoadSession(summarize.SessionsDirFrom(statePath), "s-w"); st.WaitingAllow != "" {
		t.Fatalf("waiting_allow not cleared: %+v", st)
	}
}
