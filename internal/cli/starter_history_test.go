package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jkapila/recallmem/internal/brief"
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/store"
)

func jl(t *testing.T, lines ...any) string {
	t.Helper()
	var b strings.Builder
	for _, l := range lines {
		j, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(j)
		b.WriteByte('\n')
	}
	return b.String()
}

func put(t *testing.T, path, body string, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
}

type m = map[string]any

func claudeFixture(t *testing.T, cwd, name, user string, age time.Duration) {
	home, _ := os.UserHomeDir()
	dir := regexp.MustCompile(`[^A-Za-z0-9-]`).ReplaceAllString(cwd, "-")
	put(t, filepath.Join(home, ".claude", "projects", dir, name+".jsonl"), jl(t,
		m{"type": "user", "message": m{"content": user}},
		m{"type": "assistant", "message": m{"content": []m{
			{"type": "text", "text": "claude-answer " + name},
			{"type": "tool_use", "name": "Bash", "input": m{"command": "TOOLCALL-SECRET-CMD"}}}}},
		m{"type": "user", "message": m{"content": []m{{"type": "tool_result", "content": "TOOLRESULT-TEXT"}}}},
	), age)
}

func codexFixture(t *testing.T, cwd, user string, age time.Duration) {
	home, _ := os.UserHomeDir()
	put(t, filepath.Join(home, ".codex", "sessions", "2026", "12", "01", "rollout-1.jsonl"), jl(t,
		m{"type": "session_meta", "payload": m{"cwd": cwd}},
		m{"type": "response_item", "payload": m{"type": "message", "role": "user", "content": []m{{"type": "input_text", "text": user}}}},
		m{"type": "response_item", "payload": m{"type": "function_call_output", "output": "TOOLRESULT-TEXT"}},
	), age)
	// A rollout of another folder must stay out.
	put(t, filepath.Join(home, ".codex", "sessions", "2026", "12", "01", "rollout-2.jsonl"), jl(t,
		m{"type": "session_meta", "payload": m{"cwd": "/elsewhere"}},
		m{"type": "response_item", "payload": m{"type": "message", "role": "user", "content": []m{{"type": "input_text", "text": "OTHER-FOLDER-TEXT"}}}},
	), age)
}

func ompFixture(t *testing.T, cwd, user string, age time.Duration) {
	home, _ := os.UserHomeDir()
	dir := "--" + strings.ReplaceAll(strings.Trim(cwd, "/"), "/", "-") + "--"
	put(t, filepath.Join(home, ".omp", "agent", "sessions", dir, "2026_abc.jsonl"), jl(t,
		m{"type": "message", "message": m{"role": "user", "content": user}},
		m{"type": "message", "message": m{"role": "toolResult", "content": "TOOLRESULT-TEXT"}},
	), age)
}

func starterRun(t *testing.T, cwd string) (*fakeServers, string, error) {
	t.Helper()
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	var logw bytes.Buffer
	err = brief.RunStarter(t.Context(), cfg, store.NewEngram(5*time.Second), "demo", cwd, &logw)
	return nil, logw.String(), err
}

func TestStarterHistoryAllAgentsNewestFirst(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)
	dir := writeDocs(t, map[string]string{"README.md": "# Demo\nDOC-TEXT\n", "AGENTS.md": "# Agents\nRULE-TEXT\n"})
	ompFixture(t, dir, "omp-user-text", 1*time.Hour)
	codexFixture(t, dir, "codex-user-text", 2*time.Hour)
	claudeFixture(t, dir, "s1", "claude-user-text", 3*time.Hour)
	claudeFixture(t, dir, "s2", "claude-user-text s2", 4*time.Hour)
	claudeFixture(t, dir, "s3", "claude-user-text s3", 5*time.Hour)
	_, log, err := starterRun(t, dir)
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.briefBodies) != 1 {
		t.Fatalf("brief calls = %d", len(fake.briefBodies))
	}
	body := fake.briefBodies[0]
	var prev = -1
	for _, want := range []string{"DOC-TEXT", "omp-user-text", "codex-user-text", "claude-user-text", "claude-answer s1"} {
		i := strings.Index(body, want)
		if i < 0 || i < prev {
			t.Fatalf("%q missing or out of order (newest first) in the request", want)
		}
		prev = i
	}
	for _, bad := range []string{"TOOLCALL-SECRET-CMD", "TOOLRESULT-TEXT", "OTHER-FOLDER-TEXT"} {
		if strings.Contains(body, bad) {
			t.Fatalf("%q reached the LLM", bad)
		}
	}
	if !strings.Contains(log, "starter brief for demo saved from README.md, AGENTS.md + history: 5 sessions (claude 3, codex 1, omp 1) (") {
		t.Fatalf("saved line lacks sorted history counts:\n%s", log)
	}
	summaryLog, err := os.ReadFile(filepath.Join(os.Getenv("XDG_STATE_HOME"), "recallmem", "summarize.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(summaryLog), "recallmem: starter history:") || !strings.Contains(string(summaryLog), "starter brief for demo saved from README.md, AGENTS.md + history: 5 sessions (claude 3, codex 1, omp 1) (") {
		t.Fatalf("summarize log misses starter lines:\n%s", summaryLog)
	}
}

func TestStarterLogLinesNotDuplicatedForSummarizeLogWriter(t *testing.T) {
	_, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)
	dir := writeDocs(t, map[string]string{"README.md": "# Demo\n"})
	claudeFixture(t, dir, "s1", "claude-user-text", time.Hour)
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(os.Getenv("XDG_STATE_HOME"), "recallmem", "summarize.log")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	logw, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := brief.RunStarter(t.Context(), cfg, store.NewEngram(5*time.Second), "demo", dir, logw); err != nil {
		logw.Close()
		t.Fatal(err)
	}
	if err := logw.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "recallmem: starter history:") != 1 || strings.Count(string(data), "recallmem: starter brief for demo saved from") != 1 {
		t.Fatalf("starter log lines duplicated:\n%s", data)
	}
}

func TestStarterHistoryPrivateAndSecretNeverSent(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)
	dir := writeDocs(t, map[string]string{"README.md": "# Demo\n"})
	claudeFixture(t, dir, "s1", "keep this <private>HIDDEN-NOTE</private> and token "+fakeSecret, time.Hour)
	_, log, err := starterRun(t, dir)
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	body := fake.briefBodies[0]
	if strings.Contains(body, "HIDDEN-NOTE") || strings.Contains(body, fakeSecret) {
		t.Fatalf("private text or secret reached the LLM")
	}
	if !strings.Contains(log, "private spans removed 1") || !strings.Contains(log, "github-token") {
		t.Fatalf("log lacks the private and redaction counts:\n%s", log)
	}
}

func TestStarterHistoryUnlistedRemoteSendsNothing(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	old := http.DefaultClient.Transport
	http.DefaultClient.Transport = remoteTransport{target: srv.URL}
	t.Cleanup(func() { http.DefaultClient.Transport = old })
	isolateEnv(t, remoteHost, srv.URL)
	dir := writeDocs(t, map[string]string{"README.md": "# Demo\n"})
	claudeFixture(t, dir, "s1", "claude-user-text", time.Hour)
	if _, log, err := starterRun(t, dir); err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.llmCalls != 0 {
		t.Fatalf("LLM calls = %d, want 0", fake.llmCalls)
	}
}

func TestStarterHistoryHugeStaysUnderBudget(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)
	appendConfig(t, "[llm]\nmax_input_tokens = 4000\n[starter]\nmax_input_bytes = 8000\n") // starter and token ceilings both apply
	dir := writeDocs(t, map[string]string{"README.md": "# Demo\nDOC-KEPT\n"})
	for i, name := range []string{"newest", "mid", "oldest"} {
		claudeFixture(t, dir, name, "HIST-"+name+" "+strings.Repeat("word ", 20000)+" END-"+name, time.Duration(i+1)*time.Hour)
	}
	_, log, err := starterRun(t, dir)
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	body := fake.briefBodies[0]
	if len(body) > 9000 { // 8000-byte input cap plus system prompt and JSON framing
		t.Fatalf("request is %d bytes, over the budget", len(body))
	}
	if !strings.Contains(body, "DOC-KEPT") || !strings.Contains(body, "HIST-newest") || !strings.Contains(body, "END-newest") {
		t.Fatalf("docs or the head and tail of the newest session are missing")
	}
	if strings.Contains(body, "HIST-oldest") {
		t.Fatalf("the oldest session was not dropped")
	}
	if !strings.Contains(log, "cut 2") || !strings.Contains(log, "dropped") || strings.Contains(log, "word word") {
		t.Fatalf("log does not name what was cut:\n%s", log)
	}
}

func TestStarterHistoryZeroIsDocsOnly(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)
	appendConfig(t, "[starter]\nhistory_sessions = 0\n")
	dir := writeDocs(t, map[string]string{"README.md": "# Demo\nDOC-TEXT\n"})
	claudeFixture(t, dir, "s1", "claude-user-text", time.Hour)
	_, log, err := starterRun(t, dir)
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if b := fake.briefBodies[0]; !strings.Contains(b, "DOC-TEXT") || strings.Contains(b, "claude-user-text") {
		t.Fatalf("history_sessions = 0 must send docs only")
	}
	if strings.Contains(log, "+ history:") {
		t.Fatalf("saved line should omit history when none was used: %s", log)
	}
}
