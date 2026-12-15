package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jkapila/recallmem/internal/brief"
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/inject"
	"github.com/jkapila/recallmem/internal/llm"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
)

// observationsOfType returns the observations the fake engram received of one type.
func observationsOfType(fake *fakeServers, typ string) []map[string]any {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	var out []map[string]any
	for _, o := range fake.observations {
		if o["type"] == typ {
			out = append(out, o)
		}
	}
	return out
}

// userContent returns the user message of a recorded chat request, with its JSON escapes undone.
func userContent(t *testing.T, body string) string {
	t.Helper()
	var req struct {
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &req); err != nil || len(req.Messages) < 2 {
		t.Fatalf("not a chat request: %v %s", err, body)
	}
	return req.Messages[1].Content
}

func runSummarize(t *testing.T, session, transcript string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	args := []string{"summarize-run", "--agent", "claude", "--session", session, "--cwd", "/work/demo", "--transcript", transcript}
	if code := Run(args, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("summarize-run %s = %d, stderr=%s", session, code, errOut.String())
	}
	return errOut.String()
}

func TestBriefCreatedThenUpdated(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)

	fake.briefReply = "## Overall goal\nShip retry.\n## Current state\n- first pass"
	runSummarize(t, "s-1", claudeTranscript(t, "first prompt"))
	briefs := observationsOfType(fake, store.BriefType)
	if len(briefs) != 1 {
		t.Fatalf("after first session: %d brief observations, want 1", len(briefs))
	}
	if briefs[0]["topic_key"] != "recallmem/project/demo" || briefs[0]["title"] != "Project brief: demo" ||
		!strings.HasPrefix(fmt.Sprint(briefs[0]["content"]), "## Overall goal\nShip retry.\n\n## Current state\n- first pass") {
		t.Fatalf("brief observation = %v", briefs[0])
	}

	// Engram serves the saved brief back; the second session must merge into it, not start over.
	fake.mu.Lock()
	fake.recent = []map[string]any{{"type": store.BriefType, "title": "Project brief: demo", "content": fake.briefReply}}
	fake.briefReply = "## Overall goal\nShip retry.\n## Current state\n- second pass"
	fake.mu.Unlock()
	runSummarize(t, "s-2", claudeTranscript(t, "second prompt"))

	fake.mu.Lock()
	secondBody := ""
	if len(fake.briefBodies) == 2 {
		secondBody = fake.briefBodies[1]
	}
	fake.mu.Unlock()
	if secondBody == "" || !strings.Contains(userContent(t, secondBody), "- first pass") {
		t.Fatalf("second brief call must include the current brief")
	}
	briefs = observationsOfType(fake, store.BriefType)
	if len(briefs) != 2 || briefs[1]["topic_key"] != "recallmem/project/demo" {
		t.Fatalf("second brief should upsert under the same topic key: %v", briefs)
	}
	if !strings.Contains(briefs[1]["content"].(string), "second pass") {
		t.Fatalf("second brief content = %v", briefs[1]["content"])
	}
}

func TestBriefMergeWarnsForSessionOlderThanBrief(t *testing.T) {
	note := "NOTE: this session ended before the current brief was last updated. Add facts that are missing, never revert or override newer facts in the brief."
	briefUpdated := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name     string
		ended    time.Time
		wantNote bool
	}{
		{name: "older session", ended: briefUpdated.Add(-24 * time.Hour), wantNote: true},
		{name: "newer session", ended: briefUpdated.Add(24 * time.Hour), wantNote: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fake, srv := newFakeServers(t, validSummary)
			isolateEnv(t, srv.URL, srv.URL)

			path, err := brief.BriefFile("demo")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("## Overall goal\nCurrent brief.\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, briefUpdated, briefUpdated); err != nil {
				t.Fatal(err)
			}
			fake.mu.Lock()
			fake.recent = []map[string]any{{"type": store.BriefType, "title": "Project brief: demo",
				"content": "## Overall goal\nCurrent brief.\n", "created_at": "2025-01-02T12:00:00Z"}}
			fake.mu.Unlock()

			transcript := claudeTranscript(t, "a transcript with enough text")
			if err := os.Chtimes(transcript, tt.ended, tt.ended); err != nil {
				t.Fatal(err)
			}
			runSummarize(t, tt.name, transcript)

			fake.mu.Lock()
			if len(fake.briefBodies) != 1 {
				fake.mu.Unlock()
				t.Fatalf("brief calls = %d, want 1", len(fake.briefBodies))
			}
			input := userContent(t, fake.briefBodies[0])
			fake.mu.Unlock()
			if got := strings.Contains(input, note); got != tt.wantNote {
				t.Fatalf("stale-session note = %v, want %v; input:\n%s", got, tt.wantNote, input)
			}
			if tt.wantNote && strings.Index(input, note) > strings.Index(input, "Ended: ") {
				t.Fatalf("stale-session note must precede the summary:\n%s", input)
			}
		})
	}
}

func TestBriefFailureKeepsSummary(t *testing.T) {
	for name, reply := range map[string]string{
		"empty reply": "",
		"no sections": "Here is a summary of the project.",
	} {
		t.Run(name, func(t *testing.T) {
			fake, srv := newFakeServers(t, validSummary)
			fake.briefReply = reply
			statePath := isolateEnv(t, srv.URL, srv.URL)

			var out, errOut bytes.Buffer
			args := []string{"summarize-run", "--agent", "claude", "--session", "s-1", "--cwd", "/work/demo",
				"--transcript", claudeTranscript(t, "prompt")}
			if code := Run(args, strings.NewReader(""), &out, &errOut); code != 0 {
				t.Fatalf("summarize-run = %d, want 0 (the session is still done), stderr=%s", code, errOut.String())
			}
			if !strings.Contains(errOut.String(), "project brief not updated") {
				t.Errorf("log lacks the brief error: %q", errOut.String())
			}
			if n := len(observationsOfType(fake, store.SessionSummaryType)); n != 1 {
				t.Errorf("session summaries saved = %d, want 1", n)
			}
			if n := len(observationsOfType(fake, store.BriefType)); n != 0 {
				t.Errorf("brief saved = %d, want 0", n)
			}
			state, err := state.LoadState(statePath)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := state["s-1"]; !ok {
				t.Errorf("session not marked done")
			}
		})
	}
}

// The summary reply carries a token; the remote brief call must get it masked.
func TestBriefSentWithEntropyMasked(t *testing.T) {
	const entropy = "Tq8mV2zR9kL4pX7wN1bH6cY3sJ0dF5gA8eU2iOwx"
	fake, srv := newFakeServers(t, "## Goal\nkey "+entropy+"\n## Next steps\nx\n")
	old := http.DefaultClient.Transport
	http.DefaultClient.Transport = remoteTransport{target: srv.URL}
	t.Cleanup(func() { http.DefaultClient.Transport = old })
	isolateEnv(t, remoteHost, srv.URL)
	appendConfig(t, "[privacy]\nremote_projects = [\"demo\"]\n")

	logText := runSummarize(t, "s-1", claudeTranscript(t, "clean prompt"))
	if strings.Contains(logText, "brief not updated") || !strings.Contains(logText, "entropy=1") {
		t.Errorf("log = %q", logText)
	}
	fake.mu.Lock()
	briefBodies := append([]string(nil), fake.briefBodies...)
	fake.mu.Unlock()
	if len(briefBodies) != 1 {
		t.Fatalf("brief calls = %d, want 1", len(briefBodies))
	}
	if strings.Contains(briefBodies[0], entropy) {
		t.Fatalf("brief request to remote endpoint still holds the entropy token")
	}
	if n := len(observationsOfType(fake, store.SessionSummaryType)); n != 1 {
		t.Fatalf("summary saved = %d, want 1", n)
	}
}

// An unterminated PEM key in the summary may be only partly masked, so a remote brief call must not go out.
func TestBriefSkippedWhenPEMUnterminated(t *testing.T) {
	fake, srv := newFakeServers(t, "## Goal\nkey\n## Next steps\nx\n-----BEGIN "+"PRIVATE KEY-----\nMIIBOgIBAAJB\n")
	old := http.DefaultClient.Transport
	http.DefaultClient.Transport = remoteTransport{target: srv.URL}
	t.Cleanup(func() { http.DefaultClient.Transport = old })
	isolateEnv(t, remoteHost, srv.URL)
	appendConfig(t, "[privacy]\nremote_projects = [\"demo\"]\n")

	logText := runSummarize(t, "s-1", claudeTranscript(t, "clean prompt"))
	if !strings.Contains(logText, "brief not updated") || !strings.Contains(logText, "pem-partial") {
		t.Errorf("log = %q", logText)
	}
	fake.mu.Lock()
	briefCalls := len(fake.briefBodies)
	fake.mu.Unlock()
	if briefCalls != 0 {
		t.Fatalf("brief sent to remote endpoint despite an unterminated PEM key")
	}
	if n := len(observationsOfType(fake, store.SessionSummaryType)); n != 1 {
		t.Fatalf("summary saved = %d, want 1", n)
	}
}

func TestBriefPrintsCurrent(t *testing.T) {
	fake, srv := newFakeServers(t, "")
	isolateEnv(t, srv.URL, srv.URL)
	var out, errOut bytes.Buffer

	if code := Run([]string{"brief", "--cwd", "/work/demo"}, strings.NewReader(""), &out, &errOut); code != 0 || out.Len() != 0 {
		t.Fatalf("no brief: code %d, stdout %q", code, out.String())
	}
	fake.mu.Lock()
	fake.recent = []map[string]any{{"type": store.BriefType, "title": "Project brief: demo", "content": "## Overall goal\nShip retry."}}
	fake.mu.Unlock()
	if code := Run([]string{"brief", "--cwd", "/work/demo"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("brief = %d, stderr=%s", code, errOut.String())
	}
	if out.String() != "## Overall goal\nShip retry.\n" {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestBriefSeedUsesConfiguredCount(t *testing.T) {
	fake, srv := newFakeServers(t, "")
	for i := 1; i <= 12; i++ {
		fake.recent = append(fake.recent, map[string]any{"type": store.SessionSummaryType, "title": "Session summary",
			"content": fmt.Sprintf("## Goal\nGoal %d\n", i)})
	}
	isolateEnv(t, srv.URL, srv.URL)

	var out, errOut bytes.Buffer
	if code := Run([]string{"brief", "--seed", "--count", "5", "--cwd", "/work/demo"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("brief --seed = %d, stderr=%s", code, errOut.String())
	}
	fake.mu.Lock()
	if len(fake.briefBodies) != 1 {
		t.Fatalf("brief calls = %d, want 1", len(fake.briefBodies))
	}
	input := userContent(t, fake.briefBodies[0])
	fake.mu.Unlock()
	for i := 1; i <= 12; i++ {
		has := strings.Contains(input, fmt.Sprintf("Goal %d\n", i))
		if want := i <= 5; has != want {
			t.Errorf("summary %d in seed input = %v, want %v", i, has, want)
		}
	}
	if n := len(observationsOfType(fake, store.BriefType)); n != 1 {
		t.Fatalf("brief observations = %d, want 1", n)
	}
	if !strings.Contains(out.String(), "## Overall goal") {
		t.Fatalf("seed did not print the brief: %q", out.String())
	}
}

func TestCleanBriefCapsAtStoredLimit(t *testing.T) {
	cfg := config.DefaultConfig()
	limit := brief.StoredBriefBytes(cfg)
	if limit != 4000 {
		t.Fatalf("stored limit = %d, want 4 x brief_max_output_tokens (4000)", limit)
	}
	// A reply longer than brief_bytes but within the stored limit is kept whole.
	full := "## Overall goal\n" + strings.Repeat("line of text that is about forty bytes\n", 60)
	got, err := brief.CleanBrief(full, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got != strings.TrimSpace(full) {
		t.Fatalf("a full reply was cut when saved: %d of %d bytes", len(got), len(full))
	}
	long := "## Overall goal\n" + strings.Repeat("line of text that is about forty bytes\n", 200)
	got, _ = brief.CleanBrief(long, cfg)
	if len(got) > limit || !strings.HasPrefix(got, "## Overall goal\n") || !strings.HasSuffix(got, "bytes") {
		t.Fatalf("over the stored limit: len %d, want <= %d cut at a line", len(got), limit)
	}
	if _, missing := llm.NormalizeSections("no headings here", llm.BriefSet); len(missing) == 0 {
		t.Fatal("a reply without the sections must be rejected")
	}
}

func TestInjectOrderWithBrief(t *testing.T) {
	obs := []store.Observation{
		{Type: store.BriefType, Title: "Project brief: demo", Content: "## Overall goal\nShip retry.", CreatedAt: "2026-12-04 08:00:00"},
		{Type: store.SessionSummaryType, Title: "Session summary: demo", Content: "## Goal\nShip retry.\n## Next Steps\nWrite tests.\n", CreatedAt: "2026-12-04 07:00:09"},
		{Type: "decision", Title: "Use httptest fakes", CreatedAt: "2026-12-03 10:00:00"},
	}
	want := "## Project brief\n### Overall goal\nShip retry.\n\n" + demoInject
	if got, _ := inject.RenderInject(obs, config.DefaultConfig()); got != want {
		t.Fatalf("inject =\n%q\nwant\n%q", got, want)
	}
}

func TestInjectBudgetDropsRecentFirst(t *testing.T) {
	obs := []store.Observation{
		{Type: store.BriefType, Title: "Project brief: demo", Content: "## Overall goal\n" + strings.Repeat("g", 1400)},
		{Type: store.SessionSummaryType, Title: "Session summary", CreatedAt: "2026-12-04 07:00:09",
			Content: "## Goal\n" + strings.Repeat("a", 1200) + "\n## Next steps\n" + strings.Repeat("b", 1200)},
	}
	for i := 0; i < 15; i++ {
		obs = append(obs, store.Observation{Type: "note", Title: fmt.Sprintf("note %02d %s", i, strings.Repeat("x", 300)), CreatedAt: "2026-12-03 10:00:00"})
	}
	out, _ := inject.RenderInject(obs, config.DefaultConfig())
	if len(out) > config.DefaultConfig().Inject.MaxBytes {
		t.Fatalf("inject is %d bytes, cap %d", len(out), config.DefaultConfig().Inject.MaxBytes)
	}
	for _, must := range []string{"## Project brief\n", "## Last session\n", "### Next steps\n", "## Recent memory\n"} {
		if !strings.Contains(out, must) {
			t.Errorf("missing %q", must)
		}
	}
	if n := strings.Count(out, "- [note]"); n == 0 || n >= 15 {
		t.Errorf("recent titles kept = %d, want some but not all", n)
	}
	if strings.Index(out, "## Project brief") > strings.Index(out, "## Last session") ||
		strings.Index(out, "## Last session") > strings.Index(out, "## Recent memory") {
		t.Errorf("section order is wrong")
	}
}

func TestBriefTitlesStayOutOfRecentMemory(t *testing.T) {
	obs := []store.Observation{
		{Type: store.BriefType, Title: "Project brief: demo", Content: "## Overall goal\nx", CreatedAt: "2026-12-04 08:00:00"},
		{Type: "decision", Title: "Use httptest fakes", CreatedAt: "2026-12-03 10:00:00"},
	}
	out, _ := inject.RenderInject(obs, config.DefaultConfig())
	if strings.Contains(out, "[project_brief]") || strings.Contains(out, "Project brief: demo") {
		t.Fatalf("brief title leaked into the output: %q", out)
	}
}

func TestLocalBriefUsedWhenEngramHasNone(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	fake.recent = demoRows() // newest rows have no brief, as when engram reads only its newest 200
	isolateEnv(t, srv.URL, srv.URL)
	path, err := brief.BriefFile("demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("## Overall goal\nOLD LOCAL BRIEF\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	fake.briefReply = "## Overall goal\nMerged brief.\n"
	runSummarize(t, "s-1", claudeTranscript(t, "prompt"))

	fake.mu.Lock()
	if len(fake.briefBodies) != 1 {
		t.Fatalf("brief calls = %d, want 1", len(fake.briefBodies))
	}
	input := userContent(t, fake.briefBodies[0])
	fake.mu.Unlock()
	if !strings.Contains(input, "OLD LOCAL BRIEF") {
		t.Fatalf("merge prompt lacks the local brief: %q", input)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(saved), "## Overall goal\nMerged brief.\n") {
		t.Fatalf("local copy = %q, want the new brief", saved)
	}
}

func TestInjectUsesLocalBriefWhenEngramHasNone(t *testing.T) {
	fake, srv := newFakeServers(t, "")
	fake.recent = demoRows()
	isolateEnv(t, srv.URL, srv.URL)
	path, err := brief.BriefFile("demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("## Overall goal\nLOCAL INJECT BRIEF\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := Run([]string{"show", "--cwd", "/work/demo"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("show = %d, stderr=%s", code, errOut.String())
	}
	if !strings.HasPrefix(out.String(), "## Project brief\n### Overall goal\nLOCAL INJECT BRIEF\n") {
		t.Fatalf("show lacks the local brief first: %q", out.String())
	}
}

// systemContent returns the system message of a recorded chat request.
func systemContent(t *testing.T, body string) string {
	t.Helper()
	var req struct {
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &req); err != nil || len(req.Messages) < 2 {
		t.Fatalf("not a chat request: %v %s", err, body)
	}
	return req.Messages[0].Content
}

func TestSeedPromptNamesProjectAndListsNewestFirstWithDates(t *testing.T) {
	fake, srv := newFakeServers(t, "")
	dates := []string{"2026-12-04", "2026-12-02", "2026-11-28"} // engram serves newest first
	for i, d := range dates {
		fake.recent = append(fake.recent, map[string]any{"type": store.SessionSummaryType, "title": "Session summary", "created_at": d + " 09:00:00",
			"content": fmt.Sprintf("## Goal\nGoal from %s\n", d), "session_id": fmt.Sprintf("s-%d", i)})
	}
	isolateEnv(t, srv.URL, srv.URL)

	var out, errOut bytes.Buffer
	if code := Run([]string{"brief", "--seed", "--cwd", "/work/demo"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("brief --seed = %d, stderr=%s", code, errOut.String())
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	body := fake.briefBodies[0]
	if sys := systemContent(t, body); !strings.Contains(sys, `project "demo"`) || !strings.Contains(sys, "NEWEST FIRST") {
		t.Fatalf("system prompt lacks the project name or the newest-first rule")
	}
	input := userContent(t, body)
	last := -1
	for _, d := range dates {
		at := strings.Index(input, "Goal from "+d)
		head := strings.Index(input, "("+d+")")
		if at < 0 || head < 0 || head > at || at < last {
			t.Fatalf("summary %s is missing, undated, or out of order in:\n%s", d, input)
		}
		last = at
	}
}

func TestCleanBriefShortensHex(t *testing.T) {
	reply := "## Overall goal\nLineage review-f2f49d5fca19eec7 at sha256:e9a0ace66e47f14d3b39d5e914508a1767f66d5657727719034b951610151e2e, commit 78cb3f3 kept.\n"
	got, err := brief.CleanBrief(reply, config.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "e9a0ace66e47") || strings.Contains(got, "f2f49d5fca19eec7") {
		t.Fatalf("long hex left in brief: %q", got)
	}
	if !strings.Contains(got, "e9a0ace…") || !strings.Contains(got, "f2f49d5…") || !strings.Contains(got, "78cb3f3 kept") {
		t.Fatalf("hex shortening wrong: %q", got)
	}
}

func TestSeedSkipsAgentmemoryAndUserAsksSummaries(t *testing.T) {
	fake, srv := newFakeServers(t, "")
	fake.recent = []map[string]any{
		{"type": store.SessionSummaryType, "title": "Session summary: User asks about current session status", "session_id": "s-a", "content": "## Goal\nSKIP-ASKS\n"},
		{"type": store.SessionSummaryType, "title": "Session summary", "session_id": "agentmemory-7f", "content": "## Goal\nSKIP-AGENTMEMORY\n"},
		{"type": store.SessionSummaryType, "title": "Session summary", "session_id": "s-1", "content": "## Goal\nKEEP-ONE\n"},
		{"type": store.SessionSummaryType, "title": "Session summary: User asks what changed", "session_id": "s-b", "content": "## Goal\nSKIP-ASKS-2\n"},
		{"type": store.SessionSummaryType, "title": "Session summary", "session_id": "s-2", "content": "## Goal\nKEEP-TWO\n"},
		{"type": store.SessionSummaryType, "title": "Session summary", "session_id": "agentmemory-9c", "content": "## Goal\nSKIP-AGENTMEMORY-2\n"},
	}
	isolateEnv(t, srv.URL, srv.URL)

	var out, errOut bytes.Buffer
	if code := Run([]string{"brief", "--seed", "--count", "5", "--cwd", "/work/demo"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("brief --seed = %d, stderr=%s", code, errOut.String())
	}
	fake.mu.Lock()
	input := userContent(t, fake.briefBodies[0])
	fake.mu.Unlock()
	for _, keep := range []string{"KEEP-ONE", "KEEP-TWO"} {
		if !strings.Contains(input, keep) {
			t.Errorf("%s missing from seed input", keep)
		}
	}
	if strings.Contains(input, "SKIP-") {
		t.Errorf("low-value summary reached the LLM:\n%s", input)
	}
	if !strings.Contains(errOut.String(), "brief seed used 2 session summaries; skipped 4") {
		t.Errorf("stderr lacks the skip count: %q", errOut.String())
	}
}

func TestStoredBriefFullInjectedBriefTrimmed(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)
	var reply strings.Builder
	reply.WriteString("## Overall goal\nShip retry.\n## Current state\n")
	for i := 0; i < 28; i++ {
		fmt.Fprintf(&reply, "- item %02d %s\n", i, strings.Repeat("w", 100))
	}
	fake.briefReply = reply.String()
	runSummarize(t, "s-1", claudeTranscript(t, "prompt"))

	briefs := observationsOfType(fake, store.BriefType)
	if len(briefs) != 1 {
		t.Fatalf("brief observations = %d", len(briefs))
	}
	saved := briefs[0]["content"].(string)
	if len(saved) <= config.DefaultConfig().Inject.BriefBytes || strings.Contains(saved, "(trimmed)") || !strings.Contains(saved, "- item 27") {
		t.Fatalf("saved brief was cut: %d bytes", len(saved))
	}

	// Engram now serves the saved brief; inject must cut it for the session start.
	fake.mu.Lock()
	fake.recent = []map[string]any{{"type": store.BriefType, "title": "Project brief: demo", "content": saved}}
	fake.mu.Unlock()
	var out, errOut bytes.Buffer
	if code := Run([]string{"show", "--cwd", "/work/demo"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("show = %d, stderr=%s", code, errOut.String())
	}
	text := out.String()
	if !strings.Contains(text, "\n\n(dropped: ") {
		t.Fatalf("injected brief lacks the dropped line:\n%s", text)
	}
	body := text[len("## Project brief\n"):strings.Index(text, "\n\n(dropped: ")]
	if len(body) > config.DefaultConfig().Inject.BriefBytes || !strings.HasSuffix(body, "w") {
		t.Fatalf("injected brief is %d bytes, cut mid-bullet or over brief_bytes", len(body))
	}
}

func runSeed(args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := Run(append([]string{"brief", "--seed", "--cwd", "/work/demo"}, args...), strings.NewReader(""), &out, &errOut)
	return code, out.String(), errOut.String()
}

func summaryObs(title, session, content string) map[string]any {
	return map[string]any{"type": store.SessionSummaryType, "title": title, "session_id": session, "content": content}
}

func TestBriefSeedThreeDistinctErrors(t *testing.T) {
	fake, srv := newFakeServers(t, "")
	isolateEnv(t, srv.URL, srv.URL)
	if code, _, e := runSeed(); code != 1 || !strings.Contains(e, "no session summaries for project demo;") || !strings.Contains(e, "recallmem starter") || strings.Contains(e, "max_input_tokens") {
		t.Fatalf("no summaries: code %d, %q", code, e)
	}
	fake.recent = []map[string]any{summaryObs("Session summary: User asks x", "s1", "A"), summaryObs("Session summary", "agentmemory-1", "B")}
	if code, _, e := runSeed(); code != 1 || !strings.Contains(e, "all 2 session summaries") || !strings.Contains(e, "--force") {
		t.Fatalf("all skipped: code %d, %q", code, e)
	}
	fake.recent = []map[string]any{summaryObs("Session summary", "s1", strings.Repeat("x", 3000))}
	appendConfig(t, "max_input_tokens = 500\n")
	if code, _, e := runSeed(); code != 1 || !strings.Contains(e, "fit in llm.max_input_tokens") || !strings.Contains(e, "--force") {
		t.Fatalf("none fit: code %d, %q", code, e)
	}
	if len(fake.briefBodies) != 0 {
		t.Fatalf("LLM called %d times on error paths", len(fake.briefBodies))
	}
}

func TestBriefSeedForceUsesLowValue(t *testing.T) {
	fake, srv := newFakeServers(t, "")
	fake.recent = []map[string]any{summaryObs("Session summary: User asks x", "s1", "## Goal\nLOW-ONE\n"), summaryObs("Session summary", "agentmemory-1", "## Goal\nLOW-TWO\n")}
	isolateEnv(t, srv.URL, srv.URL)
	if code, _, e := runSeed("--force"); code != 0 {
		t.Fatalf("code %d: %s", code, e)
	}
	in := userContent(t, fake.briefBodies[0])
	if !strings.Contains(in, "LOW-ONE") || !strings.Contains(in, "LOW-TWO") || strings.Index(in, "LOW-ONE") > strings.Index(in, "LOW-TWO") {
		t.Fatalf("low-value summaries not used newest first:\n%s", in)
	}
}

func TestBriefSeedForceCutsOversizedWithinCap(t *testing.T) {
	fake, srv := newFakeServers(t, "")
	// Contiguous keys, so the cap falls inside one whatever the prompt length; a cut before
	// redaction would leave a fragment too short for the rule to match.
	var secrets []string
	var content strings.Builder
	content.WriteString(strings.Repeat("é", 300))
	for i := 0; i < 300; i++ {
		k := fmt.Sprintf("sk-or-%03dAbCdEfGhIjKlMnOpQrStUvWxYz0123456789", i)
		secrets = append(secrets, k)
		content.WriteString(" " + k)
	}
	fake.recent = []map[string]any{summaryObs("Session summary", "s1", content.String())}
	isolateEnv(t, srv.URL, srv.URL)
	// 12 caps, 4 runes apart, put the old cut at every offset of a key (period 48).
	for i := 0; i < 12; i++ {
		tokens := 1500 + i
		appendConfig(t, fmt.Sprintf("max_input_tokens = %d\n", tokens))
		fake.briefBodies = nil
		if code, _, e := runSeed("--force"); code != 0 {
			t.Fatalf("code %d: %s", code, e)
		}
		in := userContent(t, fake.briefBodies[0])
		if !strings.Contains(in, "[REDACTED:openrouter-key]") || strings.Contains(in, "sk-or-299") {
			t.Fatalf("expected redacted keys and a trimmed tail:\n%.300s", in)
		}
		for _, k := range secrets {
			if strings.Contains(in, k[:10]) {
				i0 := strings.Index(in, k[:10])
				t.Fatalf("cap %d: part of a secret reached the LLM request: %q in %q", tokens, k[:10], in[max(i0-60, 0):min(i0+80, len(in))])
			}
		}
		if got := utf8.RuneCountInString(in) + utf8.RuneCountInString(systemContent(t, fake.briefBodies[0])); got > tokens*4 {
			t.Fatalf("sent %d runes, over the cap %d", got, tokens*4)
		}
	}
	// A cap smaller than the prompt itself is a clear error, with no request.
	fake.briefBodies = nil
	appendConfig(t, "max_input_tokens = 10\n")
	if code, _, e := runSeed("--force"); code != 1 || !strings.Contains(e, "leaves no room") || len(fake.briefBodies) != 0 {
		t.Fatalf("tiny cap: code %d, %q", code, e)
	}
}

func TestBriefSeedForceNoSummariesFallsBackToStarter(t *testing.T) {
	fake, srv := newFakeServers(t, "")
	isolateEnv(t, srv.URL, srv.URL)
	dir := writeDocs(t, map[string]string{"README.md": "# Demo\nSTARTER-DOC\n"})
	var out, errOut bytes.Buffer
	if code := Run([]string{"brief", "--seed", "--force", "--cwd", dir}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("code %d: %s", code, errOut.String())
	}
	if len(fake.briefBodies) != 1 || !strings.Contains(userContent(t, fake.briefBodies[0]), "STARTER-DOC") {
		t.Fatalf("starter input not sent: %d calls", len(fake.briefBodies))
	}
	if !strings.Contains(out.String(), "## Overall goal") {
		t.Fatalf("saved brief not printed: %q", out.String())
	}
}

func TestBriefForceWithoutSeedIsUsageError(t *testing.T) {
	_, srv := newFakeServers(t, "")
	isolateEnv(t, srv.URL, srv.URL)
	var out, errOut bytes.Buffer
	if code := Run([]string{"brief", "--force", "--cwd", "/work/demo"}, strings.NewReader(""), &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "--force only works with --seed") {
		t.Fatalf("code %d: %q", code, errOut.String())
	}
}

func TestBriefSeedForceDoesNotBypassConsent(t *testing.T) {
	fake, srv := newFakeServers(t, "")
	fake.recent = []map[string]any{summaryObs("Session summary", "s1", "## Goal\nx\n")}
	old := http.DefaultClient.Transport
	http.DefaultClient.Transport = remoteTransport{target: srv.URL}
	t.Cleanup(func() { http.DefaultClient.Transport = old })
	isolateEnv(t, remoteHost, srv.URL)
	if code, _, e := runSeed("--force"); code != 1 || !strings.Contains(e, "not in privacy.remote_projects") {
		t.Fatalf("code %d: %q", code, e)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.llmCalls != 0 {
		t.Fatalf("LLM requests = %d, want 0", fake.llmCalls)
	}
}
