package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/agents"
	"github.com/jkapila/recallmem/internal/summarize"
	"github.com/jkapila/recallmem/internal/transcripts"
)

// agHooksFile writes a hooks.json that already has another tool's group, and returns its path.
func agHooksFile(t *testing.T, home string) string {
	t.Helper()
	path := filepath.Join(home, ".gemini", "config", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	other := `{"agentmemory":{"enabled":true,"Stop":[{"type":"command","command":"node /x/agentmemory.js","timeout":10}],` +
		`"PostToolUse":[{"matcher":"","hooks":[{"type":"command","command":"node /x/post.js"}]}]}}`
	if err := os.WriteFile(path, []byte(other), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadHookAcceptsCamelCaseFields(t *testing.T) {
	h, err := agents.ReadHook(strings.NewReader(`{"conversationId":"c-1","transcriptPath":"/t.jsonl","workspacePaths":["/w/demo"],"hookEventName":"Stop"}`))
	if err != nil {
		t.Fatal(err)
	}
	if h.SessionID != "c-1" || h.TranscriptPath != "/t.jsonl" || h.CWD != "/w/demo" {
		t.Fatalf("hook = %+v", h)
	}
}

func TestAntigravityInstallKeepsOtherGroupsAndIsIdempotent(t *testing.T) {
	home := hooksHome(t)
	path := agHooksFile(t, home)
	before := readFile(t, path)

	if _, _, code := runHooks(t, "install", "--agent", "antigravity"); code != 0 {
		t.Fatal("install failed")
	}
	doc := decodeDoc(t, readFile(t, path))
	if _, ok := doc["agentmemory"]; !ok {
		t.Fatal("agentmemory group was removed")
	}
	group, _ := doc["recallmem"].(map[string]any)
	if group == nil {
		t.Fatal("no recallmem group")
	}
	// SessionStart and Stop are flat lists; PostToolUse takes a matcher group.
	start := group["SessionStart"].([]any)[0].(map[string]any)
	if !strings.HasSuffix(start["command"].(string), " inject --agent antigravity") {
		t.Fatalf("SessionStart = %v", start)
	}
	post := group["PostToolUse"].([]any)[0].(map[string]any)
	if post["matcher"] != "*" || !strings.Contains(post["hooks"].([]any)[0].(map[string]any)["command"].(string), " checkpoint --agent antigravity") {
		t.Fatalf("PostToolUse = %v", post)
	}

	after := readFile(t, path)
	if _, _, code := runHooks(t, "install", "--agent", "antigravity"); code != 0 {
		t.Fatal("second install failed")
	}
	if !bytes.Equal(after, readFile(t, path)) {
		t.Fatal("second install changed the file")
	}
	if bytes.Equal(before, after) {
		t.Fatal("first install changed nothing")
	}
	if _, err := os.Stat(path + ".recallmem.bak"); err != nil {
		t.Fatalf("no backup: %v", err)
	}
}

func TestAntigravityUninstallRemovesOnlyOurs(t *testing.T) {
	home := hooksHome(t)
	path := agHooksFile(t, home)
	runHooks(t, "install", "--agent", "antigravity")

	out, _, code := runHooks(t, "status", "--agent", "antigravity")
	if code != 0 || strings.Count(out, ": installed") != 3 {
		t.Fatalf("status after install:\n%s", out)
	}
	if _, _, code := runHooks(t, "uninstall", "--agent", "antigravity"); code != 0 {
		t.Fatal("uninstall failed")
	}
	doc := decodeDoc(t, readFile(t, path))
	if _, ok := doc["recallmem"]; ok {
		t.Fatal("recallmem group left behind")
	}
	if _, ok := doc["agentmemory"]; !ok {
		t.Fatal("agentmemory group removed by uninstall")
	}
	out, _, _ = runHooks(t, "status", "--agent", "antigravity")
	if strings.Count(out, "not installed") != 3 {
		t.Fatalf("status after uninstall:\n%s", out)
	}
}

func TestAntigravityDryRunWritesNothing(t *testing.T) {
	home := hooksHome(t)
	path := agHooksFile(t, home)
	before := readFile(t, path)
	if _, _, code := runHooks(t, "install", "--agent", "antigravity", "--dry-run"); code != 0 {
		t.Fatal("dry run failed")
	}
	if !bytes.Equal(before, readFile(t, path)) {
		t.Fatal("dry run changed the file")
	}
}

// inject for Antigravity prints exactly {"injectSteps":[{"systemMessage":{"systemMessage":"<text>"}}]}
// and launches the sweep detached.
func TestAntigravityInjectPrintsJSONAndLaunchesSweep(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)
	fake.recent = demoRows()
	var starts [][]string
	old := summarize.StartSweep
	summarize.StartSweep = func(args []string, _ string) error { starts = append(starts, args); return nil }
	t.Cleanup(func() { summarize.StartSweep = old })

	var out, errOut bytes.Buffer
	in := strings.NewReader(`{"conversationId":"c-inj","workspacePaths":["/work/demo"],"hookEventName":"SessionStart"}`)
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
	if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
		t.Fatalf("inject output is not JSON: %v\n%s", err, out.String())
	}
	if len(reply.InjectSteps) != 1 || !strings.Contains(reply.InjectSteps[0].SystemMessage.SystemMessage, "Last session") {
		t.Fatalf("reply = %s", out.String())
	}
	if len(starts) != 1 || strings.Join(starts[0], " ") != "sweep --agent antigravity --cwd /work/demo" {
		t.Fatalf("sweep starts = %v", starts)
	}
}

// With engram down there is nothing to say, so inject answers {}. (An empty engram is a new project and gets the first-session block.)
func TestAntigravityInjectEmptyIsEmptyObject(t *testing.T) {
	isolateEnv(t, closedURL(t), closedURL(t))
	old := summarize.StartSweep
	summarize.StartSweep = func([]string, string) error { return nil }
	t.Cleanup(func() { summarize.StartSweep = old })
	var out, errOut bytes.Buffer
	Run([]string{"inject", "--agent", "antigravity"}, strings.NewReader(`{"conversationId":"c-e","cwd":"/work/none"}`), &out, &errOut)
	if out.String() != "{}\n" && out.String() != "{}" {
		t.Fatalf("empty inject = %q", out.String())
	}
}

// Every hook path of checkpoint answers with a JSON object on stdout.
func TestAntigravityCheckpointAlwaysPrintsObject(t *testing.T) {
	isolateEnv(t, "http://127.0.0.1:1", "http://127.0.0.1:1")
	var out, errOut bytes.Buffer
	Run([]string{"checkpoint", "--agent", "antigravity"}, strings.NewReader("not json"), &out, &errOut)
	if out.String() != "{}" {
		t.Fatalf("checkpoint stdout = %q, want {}", out.String())
	}
}

func TestParseAntigravityKeepsUserAndAssistantText(t *testing.T) {
	src := strings.Join([]string{
		`{"type":"USER_INPUT","source":"USER_EXPLICIT","content":"fix the parser"}`,
		`{"type":"PLANNER_RESPONSE","source":"MODEL","content":"","tool_calls":[{"name":"view_file","args":{}}]}`,
		`{"type":"GENERIC","source":"MODEL","content":"file body that must not appear"}`,
		`{"type":"SYSTEM_MESSAGE","source":"SYSTEM","content":"system noise"}`,
		`{"type":"PLANNER_RESPONSE","source":"MODEL","content":"Done, the parser is fixed."}`,
		`{"type":"CHECKPOINT","source":"SYSTEM","content":"checkpoint"}`,
	}, "\n")
	turns, err := transcripts.ParseTranscript(agents.AgentAntigravity, strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 2 || turns[0] != (transcripts.Turn{Role: "user", Text: "fix the parser"}) || turns[1] != (transcripts.Turn{Role: "assistant", Text: "Done, the parser is fixed."}) {
		t.Fatalf("turns = %+v", turns)
	}
}
