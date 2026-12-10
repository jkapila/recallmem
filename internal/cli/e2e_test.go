package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jkapila/recallmem/internal/brief"
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/hooks"
	"github.com/jkapila/recallmem/internal/inject"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/summarize"
)

// The installer knows its own hook entries by "recallmem" in the command, and this
// package's test binary is cli.test, so the tests give it the real binary's name.
func init() {
	hooks.HookExecutable = func() (string, error) {
		exe, err := os.Executable()
		return filepath.Join(filepath.Dir(exe), "recallmem.test"), err
	}
}

// fakeServers stands in for the LLM and for engram. It records what it receives.
type fakeServers struct {
	mu           sync.Mutex
	llmCalls     int
	llmBody      string   // the last summary request (not a brief request)
	llmBodies    []string // every LLM request body
	llmAuth      string
	llmStatus    int    // non-zero: every LLM call answers with this status
	briefReply   string // reply to a project brief request
	briefBodies  []string
	observations []map[string]any
	sessions     []map[string]any
	ended        []string // ids from POST /sessions/{id}/end
	projectCwd   string
	recent       []map[string]any // rows served by GET /observations/recent
	recentDown   bool             // /observations/recent answers 500
	newProject   bool             // /observations/recent answers 404 like engram does for a project with no rows
}

// briefMarker is in the brief prompt only; the fake uses it to tell brief calls from summary calls.
const briefMarker = "PROJECT BRIEF"

func newFakeServers(t *testing.T, summary string) (*fakeServers, *httptest.Server) {
	t.Helper()
	fs := &fakeServers{briefReply: "## Overall goal\nFake brief.\n"}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		isBrief := strings.Contains(string(b), briefMarker)
		fs.mu.Lock()
		fs.llmCalls++
		fs.llmBodies = append(fs.llmBodies, string(b))
		if isBrief {
			fs.briefBodies = append(fs.briefBodies, string(b))
		} else {
			fs.llmBody = string(b)
		}
		fs.llmAuth = r.Header.Get("Authorization")
		status, reply := fs.llmStatus, summary
		if isBrief {
			reply = fs.briefReply
		}
		fs.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			io.WriteString(w, `{"error":{"message":"invalid api key"}}`)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": reply}}},
		})
	})
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"status":"ok","version":"3.7.2"}`)
	})
	mux.HandleFunc("/project/current", func(w http.ResponseWriter, r *http.Request) {
		fs.mu.Lock()
		fs.projectCwd = r.URL.Query().Get("cwd")
		fs.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"project": "demo", "project_source": "config"})
	})
	mux.HandleFunc("/sessions", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		fs.mu.Lock()
		fs.sessions = append(fs.sessions, body)
		fs.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{"id": body["id"], "status": "created"})
	})
	// Like engram: GET answers 404 for an unregistered id; POST .../end records the id.
	mux.HandleFunc("GET /sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		fs.mu.Lock()
		defer fs.mu.Unlock()
		for _, s := range fs.sessions {
			if s["id"] == id {
				json.NewEncoder(w).Encode(map[string]any{"id": id, "project": s["project"]})
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"error":"session not found"}`)
	})
	mux.HandleFunc("POST /sessions/{id}/end", func(w http.ResponseWriter, r *http.Request) {
		fs.mu.Lock()
		fs.ended = append(fs.ended, r.PathValue("id"))
		fs.mu.Unlock()
		io.WriteString(w, `{"status":"completed"}`)
	})
	mux.HandleFunc("/observations", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		fs.mu.Lock()
		fs.observations = append(fs.observations, body)
		fs.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"id":1}`)
	})
	mux.HandleFunc("/observations/recent", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("project") != "demo" || r.URL.Query().Get("limit") == "" {
			http.Error(w, `{"error":"bad query"}`, http.StatusBadRequest)
			return
		}
		fs.mu.Lock()
		rows, unknown := fs.recent, fs.newProject
		fs.mu.Unlock()
		if fs.recentDown {
			http.Error(w, `{"error":"boom"}`, http.StatusInternalServerError)
			return
		}
		if unknown {
			http.Error(w, `{"error":"project not found","available_projects":["other"]}`, http.StatusNotFound)
			return
		}
		if rows == nil {
			rows = []map[string]any{}
		}
		json.NewEncoder(w).Encode(rows)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return fs, srv
}

// isolateEnv points HOME, XDG dirs, config and engram at temp locations.
func isolateEnv(t *testing.T, llmURL, engramURL string) (statePath string) {
	t.Helper()
	// The short-session skip is tested on its own; the other tests use small fixtures.
	oldMin := summarize.MinSummaryTokens
	summarize.MinSummaryTokens = 0
	t.Cleanup(func() { summarize.MinSummaryTokens = oldMin })
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("RECALLMEM_INNER", "")
	t.Setenv("RECALLMEM_CONFIG", "") // an override set in the shell must not reach the tests
	t.Setenv("RECALLMEM_STATE", "")
	t.Setenv("ENGRAM_URL", engramURL)
	// Detached jobs are stubbed: a real launch would re-run the test binary.
	oldSweep, oldStarter, oldRetry, oldCatch := summarize.StartSweep, brief.StartStarter, summarize.StartRetry, summarize.StartCatchUp
	summarize.StartCatchUp = func([]string, string) error { return nil }
	summarize.StartRetry = func([]string, string) error { return nil }
	summarize.StartSweep = func([]string, string) error { return nil }
	brief.StartStarter = func([]string, string) error { return nil }
	t.Cleanup(func() {
		summarize.StartSweep, brief.StartStarter, summarize.StartRetry, summarize.StartCatchUp = oldSweep, oldStarter, oldRetry, oldCatch
	})
	cfgPath := filepath.Join(dir, "config", "recallmem", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := "[llm]\nbase_url = \"" + llmURL + "/v1\"\nmodel = \"test-model\"\napi_key_env = \"RECALLMEM_TEST_KEY\"\n"
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RECALLMEM_TEST_KEY", "secret-key")
	return filepath.Join(dir, "state", "recallmem", "done.json")
}

func TestSummarizeRunEndToEnd(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)

	var out, errOut bytes.Buffer
	args := []string{"summarize-run", "--agent", "claude", "--session", "s-claude-1",
		"--cwd", "/work/demo", "--transcript", "../../testdata/claude-session.jsonl"}
	if code := Run(args, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("summarize-run = %d, stderr=%s", code, errOut.String())
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	// One summary call and one project brief call.
	if fake.llmCalls != 2 || len(fake.briefBodies) != 1 {
		t.Fatalf("llm calls = %d, brief calls = %d, want 2 and 1", fake.llmCalls, len(fake.briefBodies))
	}
	if fake.llmAuth != "Bearer secret-key" {
		t.Errorf("llm auth = %q", fake.llmAuth)
	}
	if !strings.Contains(fake.llmBody, "USER: Add a retry to the upload client.") {
		t.Errorf("llm request lacks the user prompt: %s", fake.llmBody)
	}
	if strings.Contains(fake.llmBody, "private reasoning") || strings.Contains(fake.llmBody, "package upload") {
		t.Errorf("llm request leaked thinking or tool results")
	}
	if fake.projectCwd != "/work/demo" {
		t.Errorf("project asked for cwd %q", fake.projectCwd)
	}
	if len(fake.sessions) != 2 || fake.sessions[0]["id"] != "s-claude-1" || fake.sessions[0]["project"] != "demo" {
		t.Errorf("session registration = %v", fake.sessions)
	}
	if strings.Join(fake.ended, ",") != "s-claude-1,recallmem-brief-demo" {
		t.Errorf("ended sessions = %v, want the summary session and the brief session", fake.ended)
	}
	if len(fake.observations) != 2 {
		t.Fatalf("observations = %d, want the summary and the brief", len(fake.observations))
	}
	obs := fake.observations[0]
	content := fmt.Sprint(obs["content"])
	if obs["topic_key"] != "recallmem/session/s-claude-1" || obs["project"] != "demo" ||
		!strings.HasPrefix(content, "Ended: ") || !strings.Contains(content, "\n## Goal\nAdd retry.\n") || obs["session_id"] != "s-claude-1" {
		t.Errorf("observation = %v", obs)
	}
}

func TestSummarizeRunSkipsDoneSession(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	statePath := isolateEnv(t, srv.URL, srv.URL)
	args := []string{"summarize-run", "--agent", "codex", "--session", "s-codex-1",
		"--cwd", "/work/demo", "--transcript", "../../testdata/codex-rollout.jsonl"}

	var out, errOut bytes.Buffer
	if code := Run(args, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("first run = %d, stderr=%s", code, errOut.String())
	}
	if code := Run(args, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("second run = %d, stderr=%s", code, errOut.String())
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.llmCalls != 2 || len(fake.observations) != 2 {
		t.Fatalf("llm calls = %d, observations = %d; a done session must not be summarized twice (1 summary + 1 brief)", fake.llmCalls, len(fake.observations))
	}
	state, err := state.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := state["s-codex-1"]; !ok {
		t.Fatalf("state file lacks the session: %v", state)
	}
}

func TestSummarizeRunKeepsSessionWhenEngramIsDown(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	statePath := isolateEnv(t, srv.URL, closedURL(t))
	args := []string{"summarize-run", "--agent", "claude", "--session", "s-claude-1",
		"--cwd", "/work/demo", "--transcript", "../../testdata/claude-session.jsonl"}
	var out, errOut bytes.Buffer
	if code := Run(args, strings.NewReader(""), &out, &errOut); code == 0 {
		t.Fatal("want nonzero exit when engram is down")
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("session must not be marked done when the save failed (stat err %v)", err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.observations) != 0 {
		t.Fatal("nothing should be saved")
	}
}

// demoRows is what engram would return for project "demo", newest first.
func demoRows() []map[string]any {
	return []map[string]any{
		{"type": "session_summary", "title": "Session summary: demo", "created_at": "2026-12-04 07:00:09",
			"content": "## Goal\nShip retry.\n## Next Steps\nWrite tests.\n"},
		{"type": "decision", "title": "Use httptest fakes", "created_at": "2026-12-03 10:00:00", "content": "x"},
	}
}

const demoInject = "## Last session\n### Goal\nShip retry.\n\n### Next steps\nWrite tests.\n\n" +
	"## Recent memory\n" +
	"- [decision] Use httptest fakes (2026-12-03)\n"

func TestInjectEndToEnd(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	fake, srv := newFakeServers(t, "")
	fake.recent = demoRows()
	isolateEnv(t, srv.URL, srv.URL)

	var out, errOut bytes.Buffer
	in := strings.NewReader(`{"session_id":"s-claude-1","cwd":"/work/demo"}`)
	if code := Run([]string{"inject", "--agent", "claude"}, in, &out, &errOut); code != 0 {
		t.Fatalf("inject = %d, stderr=%s", code, errOut.String())
	}
	reply := claudeHookReply(t, out.String())
	if got := reply.HookSpecificOutput.AdditionalContext; got != demoInject {
		t.Fatalf("additionalContext = %q\nwant             %q", got, demoInject)
	}
	if !strings.HasPrefix(reply.SystemMessage, "\x1b[1mRecallMem\x1b[0m · ") || strings.Contains(reply.SystemMessage, "Resume:") ||
		!strings.Contains(reply.SystemMessage, "\n\n  \x1b[32mGoal:\x1b[0m        Ship retry.") {
		t.Fatalf("systemMessage = %q, want the first line and coloured Goal but no Resume line", reply.SystemMessage)
	}
	if n := len([]rune(reply.SystemMessage)); n > 700 {
		t.Fatalf("systemMessage is %d runes, want <= 700", n)
	}
	saved, err := os.ReadFile(lastInjectFile(t, "claude"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimPrefix(string(saved), "<!-- recallmem project: demo -->\n") != demoInject {
		t.Fatalf("last-inject file = %q, want the plain context text", saved)
	}
	if strings.Contains(errOut.String(), "tokens (") {
		t.Fatalf("inject must print only the context, stderr = %q", errOut.String())
	}
}

// claudeHookOutput is Claude Code's SessionStart hook JSON.
type claudeHookOutput struct {
	SystemMessage      string `json:"systemMessage"`
	HookSpecificOutput struct {
		HookEventName     string `json:"hookEventName"`
		AdditionalContext string `json:"additionalContext"`
	} `json:"hookSpecificOutput"`
}

// claudeHookReply decodes the hook JSON that inject printed.
func claudeHookReply(t *testing.T, out string) claudeHookOutput {
	t.Helper()
	var reply claudeHookOutput
	if err := json.Unmarshal([]byte(out), &reply); err != nil {
		t.Fatalf("inject stdout is not hook JSON: %v\n%s", err, out)
	}
	return reply
}

// Claude Code gets one JSON object: the one-line notice the user sees and the full text
// in the model's context, cut to 9500 characters. Nothing to inject prints nothing.
func TestInjectClaudeHookJSON(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	fake, srv := newFakeServers(t, "")
	fake.recent = []map[string]any{
		{"type": "session_summary", "title": "Session summary 01a240e9", "created_at": "2026-12-04 07:00:09",
			"content": "Ended: 2026-12-04T07:00:00Z\n## Handoff\nResume with: run the failing tests\nCheck first: inspect the tree\n## Goal\nShip retry.\n## Next steps\nWrite tests.\n"},
	}
	isolateEnv(t, srv.URL, srv.URL)
	claude := func(session string) string {
		var out, errOut bytes.Buffer
		in := strings.NewReader(`{"session_id":"` + session + `","cwd":"/work/demo"}`)
		if code := Run([]string{"inject", "--agent", "claude"}, in, &out, &errOut); code != 0 {
			t.Fatalf("inject = %d, stderr=%s", code, errOut.String())
		}
		return out.String()
	}

	reply := claudeHookReply(t, claude("s-notice"))
	if reply.HookSpecificOutput.HookEventName != "SessionStart" {
		t.Fatalf("hookEventName = %q, want SessionStart", reply.HookSpecificOutput.HookEventName)
	}
	if !strings.Contains(reply.SystemMessage, "\x1b[1mRecallMem\x1b[0m") ||
		!strings.Contains(reply.SystemMessage, "\n\n  \x1b[35mResume:\x1b[0m      run the failing tests") ||
		!strings.Contains(reply.SystemMessage, "\x1b[33mCheck first:\x1b[0m inspect the tree") ||
		!strings.Contains(reply.SystemMessage, "\x1b[32mGoal:\x1b[0m        Ship retry.") {
		t.Fatalf("systemMessage = %q, want coloured header, blank line, and details", reply.SystemMessage)
	}
	if n := len([]rune(reply.SystemMessage)); n > 700 {
		t.Fatalf("systemMessage is %d runes, want <= 700", n)
	}
	if ctx := reply.HookSpecificOutput.AdditionalContext; !strings.Contains(ctx, "### Handoff\nResume with: run the failing tests") || strings.Contains(ctx, "\x1b") {
		t.Fatalf("additionalContext = %q, want plain handoff text", ctx)
	}
	t.Setenv("NO_COLOR", "1")
	noColor := claudeHookReply(t, claude("s-no-color")).SystemMessage
	if strings.Contains(noColor, "\x1b") {
		t.Fatalf("NO_COLOR systemMessage contains ANSI: %q", noColor)
	}
	t.Setenv("NO_COLOR", "")
	// Without a Handoff (or Goal), no detail lines follow the session line.
	fake.mu.Lock()
	fake.recent = []map[string]any{
		{"type": "session_summary", "title": "Session summary no-handoff", "created_at": "2026-12-04 07:00:09",
			"content": "## Next steps\nWrite tests.\n"},
	}
	fake.mu.Unlock()
	notice := claudeHookReply(t, claude("s-no-handoff")).SystemMessage
	if strings.Contains(notice, "\n") {
		t.Fatalf("systemMessage without Handoff = %q, want only line 1", notice)
	}

	// Over 9500 characters the context is cut, keeping the head and marking the cut.
	appendConfig(t, "[inject]\nmax_bytes = 30000\nbrief_bytes = 20000\n")
	fake.mu.Lock()
	fake.recent = []map[string]any{
		{"type": "project_brief", "title": "Project brief: demo", "content": "## Overall goal\n" + strings.Repeat("x", 11000) + "\n"},
	}
	fake.mu.Unlock()
	ctx := claudeHookReply(t, claude("s-long")).HookSpecificOutput.AdditionalContext
	if n := len([]rune(ctx)); n > 9500 {
		t.Fatalf("additionalContext is %d characters, want <= 9500", n)
	}
	if !strings.HasPrefix(ctx, "## Project brief\n") || !strings.HasSuffix(ctx, " (trimmed)") {
		t.Fatalf("cut context must keep the head and mark the cut: %q...%q", ctx[:32], ctx[len(ctx)-32:])
	}

	// Long summary details are individually cut and the whole notice stays under its cap.
	fake.mu.Lock()
	fake.recent = []map[string]any{
		{"type": "session_summary", "title": "Session summary long", "created_at": "2026-12-04 07:00:09",
			"content": "## Handoff\nResume with: " + strings.Repeat("r", 200) + "\nCheck first: " + strings.Repeat("c", 200) + "\n## Goal\n" + strings.Repeat("g", 200) + "\n"},
	}
	fake.mu.Unlock()
	longNotice := claudeHookReply(t, claude("s-long-notice")).SystemMessage
	if n := len([]rune(longNotice)); n > 700 {
		t.Fatalf("long systemMessage is %d runes, want <= 700", n)
	}
	// Nothing to inject prints nothing at all, never empty or partial JSON.
	fake.mu.Lock()
	fake.recent = []map[string]any{{"type": "session_summary", "title": "Session summary", "content": "no sections in this summary"}}
	fake.mu.Unlock()
	if out := claude("s-empty"); out != "" {
		t.Fatalf("stdout = %q, want nothing", out)
	}
}

func TestInjectNewProjectPrintsFirstRunBlock(t *testing.T) {
	fake, srv := newFakeServers(t, "")
	fake.newProject = true
	isolateEnv(t, srv.URL, srv.URL)

	var out, errOut bytes.Buffer
	in := strings.NewReader(`{"session_id":"s-codex-1","cwd":"/work/demo"}`)
	if code := Run([]string{"inject", "--agent", "codex"}, in, &out, &errOut); code != 0 {
		t.Fatalf("inject = %d", code)
	}
	if out.Len() == 0 || strings.Contains(errOut.String(), "404") {
		t.Fatalf("new project must get the first-run block, stdout=%q stderr=%q", out.String(), errOut.String())
	}
}

func TestShowPrintsWithoutWritingLastInject(t *testing.T) {
	fake, srv := newFakeServers(t, "")
	fake.recent = demoRows()
	isolateEnv(t, srv.URL, srv.URL)

	var out, errOut bytes.Buffer
	in := strings.NewReader(`{"session_id":"s-claude-1","cwd":"/work/demo"}`)
	if code := Run([]string{"inject", "--agent", "claude"}, in, &out, &errOut); code != 0 {
		t.Fatalf("inject = %d", code)
	}
	fake.mu.Lock()
	fake.recent = []map[string]any{{"type": "bugfix", "title": "other", "created_at": "2026-12-04 00:00:00"}}
	fake.mu.Unlock()

	out.Reset()
	if code := Run([]string{"show", "--cwd", "/work/demo"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("show = %d, stderr=%s", code, errOut.String())
	}
	wantBudget := fmt.Sprintf("~%d tokens (%d bytes) injected; dropped: none\n", len(out.String())/4, len(out.String()))
	if errOut.String() != wantBudget {
		t.Fatalf("show stderr = %q, want the budget line %q", errOut.String(), wantBudget)
	}
	if !strings.Contains(out.String(), "- [bugfix] other (2026-12-04)") {
		t.Fatalf("show did not print the current engram state: %q", out.String())
	}
	saved, err := os.ReadFile(lastInjectFile(t, "claude"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimPrefix(string(saved), "<!-- recallmem project: demo -->\n") != demoInject {
		t.Fatalf("show overwrote last-inject file: %q", saved)
	}
}

// lastInjectFile is where inject writes for an agent, inside the isolated state dir.
func lastInjectFile(t *testing.T, agent string) string {
	t.Helper()
	p, err := config.UserDir("XDG_STATE_HOME", "", "recallmem", "last-inject-"+agent+".md")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestInjectSilentWhenEngramIsDown(t *testing.T) {
	isolateEnv(t, closedURL(t), closedURL(t))
	var out, errOut bytes.Buffer
	in := strings.NewReader(`{"session_id":"s-claude-1","cwd":"/work/demo"}`)
	if code := Run([]string{"inject", "--agent", "claude"}, in, &out, &errOut); code != 0 {
		t.Fatalf("inject with engram down = %d, want 0", code)
	}
	if out.Len() != 0 {
		t.Fatalf("stdout = %q, want nothing", out.String())
	}
}

// closedURL returns a local URL with nothing listening, so connects fail fast.
func closedURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	u := srv.URL
	srv.Close()
	return u
}

func TestSummaryPromptAsksForFixedSectionsAndTags(t *testing.T) {
	fake, srv := newFakeServers(t, "## Goal\nShip retry.\n## Investigated\n- read retry.go\n## Learned\n- [gotcha] timeouts are 3 s\n## Next steps\n- write tests\n## Handoff\nResume with: run the tests\nCheck first: inspect the working tree\n")
	isolateEnv(t, srv.URL, srv.URL)
	transcript := claudeTranscript(t, "add retry")
	runSummarize(t, "s-1", transcript)

	fake.mu.Lock()
	body := fake.llmBody
	fake.mu.Unlock()
	for _, want := range []string{"## Goal", "## Investigated", "## Learned", "## Accomplished", "## Next steps", "## Handoff", "## Relevant files",
		"Resume with:", "one prompt the user can paste to start the next session, naming the first concrete task",
		"Check first:", "what to verify before continuing, e.g. uncommitted work, failing tests, unpushed commits; or 'nothing'",
		"[decision]", "[gotcha]", "[bugfix]", "[discovery]"} {
		if !strings.Contains(body, want) {
			t.Errorf("summary request lacks %q", want)
		}
	}
	if strings.Contains(body, "## Instructions") {
		t.Errorf("summary request still asks for the old Instructions section")
	}
	// The saved summary is what inject reads, so the new sections must still give Goal and Next steps.
	obs := observationsOfType(fake, store.SessionSummaryType)
	if len(obs) != 1 {
		t.Fatalf("summaries saved = %d", len(obs))
	}
	content := obs[0]["content"].(string)
	info, err := os.Stat(transcript)
	if err != nil {
		t.Fatal(err)
	}
	endedLine := "Ended: " + info.ModTime().UTC().Format(time.RFC3339) + "\n"
	if !strings.HasPrefix(content, endedLine) {
		t.Fatalf("summary Ended metadata = %q, want prefix %q", content, endedLine)
	}
	handoff, goal, next := inject.SummarySections(content)
	if handoff != "Resume with: run the tests\nCheck first: inspect the working tree" || goal != "Ship retry." || next != "- write tests" {
		t.Fatalf("handoff=%q goal=%q next=%q", handoff, goal, next)
	}
}

func TestBriefPromptMapsTags(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)
	runSummarize(t, "s-1", claudeTranscript(t, "prompt"))

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.briefBodies) != 1 {
		t.Fatalf("brief calls = %d", len(fake.briefBodies))
	}
	for _, want := range []string{"[decision] items go under Decisions", "[gotcha] items go under Pitfalls", "[discovery] items and ideas go under Open ideas"} {
		if !strings.Contains(fake.briefBodies[0], want) {
			t.Errorf("brief request lacks %q", want)
		}
	}
}

// validSummary is a session summary reply with the two required sections.
const validSummary = "## Goal\nAdd retry.\n## Next steps\nWrite tests.\n"
