package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/summarize"
)

// claudeEvent is one Claude Code transcript line: a user prompt or an assistant reply with tool calls.
func claudeEvent(role, text string, tools int) string {
	var m map[string]any
	if role == "user" {
		m = map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}}
	} else {
		blocks := []any{map[string]any{"type": "text", "text": text}}
		for i := 0; i < tools; i++ {
			blocks = append(blocks, map[string]any{"type": "tool_use", "id": fmt.Sprint("t", i), "name": "Read", "input": map[string]any{}})
		}
		m = map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": blocks}}
	}
	b, _ := json.Marshal(m)
	return string(b) + "\n"
}

func appendTranscript(t *testing.T, path string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, l := range lines {
		f.WriteString(l)
	}
}

// checkpointEnv sets up fake servers, a config extra block, an empty transcript and
// a recorder for detached starts. It returns the transcript path and the done.json path.
func checkpointEnv(t *testing.T, cfgExtra string) (*fakeServers, string, string, *[][]string) {
	t.Helper()
	fake, srv := newFakeServers(t, validSummary)
	statePath := isolateEnv(t, srv.URL, srv.URL)
	appendConfig(t, cfgExtra)
	var started [][]string
	old := summarize.StartCheckpoint
	summarize.StartCheckpoint = func(args []string, _ string) error {
		started = append(started, args)
		return nil
	}
	t.Cleanup(func() { summarize.StartCheckpoint = old })
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return fake, path, statePath, &started
}

func hookJSON(id, transcript string) string {
	return fmt.Sprintf(`{"session_id":%q,"cwd":"/work/demo","transcript_path":%q}`, id, transcript)
}

func runCheckpointHook(t *testing.T, id, transcript string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	if code := Run([]string{"checkpoint", "--agent", "claude"}, strings.NewReader(hookJSON(id, transcript)), &out, &errOut); code != 0 {
		t.Fatalf("checkpoint = %d, stderr=%s", code, errOut.String())
	}
	return errOut.String()
}

// summaryBodies returns the user messages of the summary requests (not the brief ones).
func summaryUserMessages(t *testing.T, fake *fakeServers) []string {
	t.Helper()
	fake.mu.Lock()
	defer fake.mu.Unlock()
	var out []string
	for _, b := range fake.llmBodies {
		if !strings.Contains(b, briefMarker) {
			out = append(out, userContent(t, b))
		}
	}
	return out
}

func TestCheckpointUnderThresholdsDoesNothing(t *testing.T) {
	fake, tr, _, started := checkpointEnv(t, "")
	appendTranscript(t, tr, claudeEvent("user", "a prompt with enough words to count", 0), claudeEvent("assistant", "a short reply", 2))
	runCheckpointHook(t, "s-cp", tr)
	if len(*started) != 0 {
		t.Fatalf("started %d runs under the thresholds", len(*started))
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.llmCalls != 0 {
		t.Fatalf("llm calls = %d, want 0", fake.llmCalls)
	}
}

func TestCheckpointToolThresholdStartsRun(t *testing.T) {
	_, tr, _, started := checkpointEnv(t, "[checkpoint]\nevery_tools = 3\nmin_new_tokens = 1\n")
	appendTranscript(t, tr, claudeEvent("user", "do the work", 0), claudeEvent("assistant", "done with tools", 3))
	runCheckpointHook(t, "s-cp", tr)
	if len(*started) != 1 {
		t.Fatalf("started %d runs, want 1", len(*started))
	}
	args := strings.Join((*started)[0], " ")
	if !strings.Contains(args, "summarize-run --mode checkpoint --agent claude --session s-cp") {
		t.Fatalf("run args = %s", args)
	}
}

func TestCheckpointMinutesThresholdUsesClock(t *testing.T) {
	_, tr, _, started := checkpointEnv(t, "[checkpoint]\nevery_minutes = 20\nmin_new_tokens = 1\n")
	start := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	old := state.Now
	t.Cleanup(func() { state.Now = old })
	state.Now = func() time.Time { return start }
	appendTranscript(t, tr, claudeEvent("user", "a prompt with text", 0), claudeEvent("assistant", "a reply with text", 0))
	runCheckpointHook(t, "s-cp", tr) // first sighting: starts the clock
	if len(*started) != 0 {
		t.Fatal("started before 20 minutes")
	}
	state.Now = func() time.Time { return start.Add(19 * time.Minute) }
	runCheckpointHook(t, "s-cp", tr)
	if len(*started) != 0 {
		t.Fatal("started at 19 minutes")
	}
	state.Now = func() time.Time { return start.Add(21 * time.Minute) }
	runCheckpointHook(t, "s-cp", tr)
	if len(*started) != 1 {
		t.Fatalf("started %d at 21 minutes, want 1", len(*started))
	}
}

func TestCheckpointMinNewTokensSkips(t *testing.T) {
	fake, tr, statePath, started := checkpointEnv(t, "[checkpoint]\nevery_tools = 1\nmin_new_tokens = 1000\n")
	appendTranscript(t, tr, claudeEvent("user", "tiny", 0), claudeEvent("assistant", "ok", 2))
	runCheckpointHook(t, "s-cp", tr)
	if len(*started) != 0 {
		t.Fatal("a checkpoint started below min_new_tokens")
	}
	st, err := summarize.LoadSession(summarize.SessionsDirFrom(statePath), "s-cp")
	if err != nil || st.Offset != 0 {
		t.Fatalf("offset moved while skipping: %+v %v", st, err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.llmCalls != 0 {
		t.Fatal("llm called")
	}
}

func TestCheckpointDisabledDoesNothing(t *testing.T) {
	_, tr, _, started := checkpointEnv(t, "[checkpoint]\nenabled = false\nevery_tools = 1\nmin_new_tokens = 1\n")
	appendTranscript(t, tr, claudeEvent("user", "work", 0), claudeEvent("assistant", "tools", 5))
	runCheckpointHook(t, "s-cp", tr)
	if len(*started) != 0 {
		t.Fatal("disabled checkpoint started a run")
	}
}

func TestCheckpointIncrementalSliceOnly(t *testing.T) {
	fake, tr, _, _ := checkpointEnv(t, "")
	appendTranscript(t, tr, claudeEvent("user", "alpha work starts", 0), claudeEvent("assistant", "alpha reply", 0))
	runSummarizeRunMode(t, "checkpoint", "s-inc", tr)
	appendTranscript(t, tr, claudeEvent("user", "beta-new-text arrives", 0), claudeEvent("assistant", "beta answer", 0))
	runSummarizeRunMode(t, "checkpoint", "s-inc", tr)

	msgs := summaryUserMessages(t, fake)
	if len(msgs) != 2 {
		t.Fatalf("summary calls = %d, want 2", len(msgs))
	}
	second := msgs[1]
	if !strings.HasPrefix(second, "CURRENT SUMMARY:\nEnded: ") || !strings.Contains(second, "\n## Goal\nAdd retry.\n") {
		t.Fatalf("second call lacks the previous summary metadata and content: %q", second)
	}
	if !strings.Contains(second, "beta-new-text") || strings.Contains(second, "alpha") {
		t.Fatalf("second call must hold only the new slice: %q", second)
	}
	saved := observationsOfType(fake, store.SessionSummaryType)
	if len(saved) != 2 || !strings.HasPrefix(saved[1]["content"].(string), "Ended: ") {
		t.Fatalf("checkpointed summary lacks Ended metadata: %v", saved)
	}
}

func runSummarizeRunMode(t *testing.T, mode, session, transcript string) {
	t.Helper()
	var out, errOut bytes.Buffer
	args := []string{"summarize-run", "--mode", mode, "--agent", "claude", "--session", session, "--cwd", "/work/demo", "--transcript", transcript}
	if code := Run(args, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("summarize-run %s = %d, stderr=%s", mode, code, errOut.String())
	}
}

func TestCheckpointOffsetAdvancesOnlyOnSuccess(t *testing.T) {
	fake, tr, statePath, _ := checkpointEnv(t, "")
	appendTranscript(t, tr, claudeEvent("user", "first work", 0), claudeEvent("assistant", "first reply", 0))
	fake.mu.Lock()
	fake.llmStatus = 500
	fake.mu.Unlock()
	var out, errOut bytes.Buffer
	if code := Run([]string{"summarize-run", "--mode", "checkpoint", "--agent", "claude", "--session", "s-ok", "--cwd", "/work/demo", "--transcript", tr}, strings.NewReader(""), &out, &errOut); code == 0 {
		t.Fatal("a failed LLM call must exit nonzero")
	}
	dir := summarize.SessionsDirFrom(statePath)
	st, _ := summarize.LoadSession(dir, "s-ok")
	if st.Offset != 0 || st.Summary != "" {
		t.Fatalf("state moved after a failed checkpoint: %+v", st)
	}
	fake.mu.Lock()
	fake.llmStatus = 0
	fake.mu.Unlock()
	runSummarizeRunMode(t, "checkpoint", "s-ok", tr)
	st, _ = summarize.LoadSession(dir, "s-ok")
	if st.Offset == 0 || st.Summary == "" {
		t.Fatalf("state not saved after success: %+v", st)
	}
}

func TestCheckpointLockPreventsConcurrentRun(t *testing.T) {
	fake, tr, statePath, _ := checkpointEnv(t, "")
	appendTranscript(t, tr, claudeEvent("user", "work", 0), claudeEvent("assistant", "reply", 0))
	lock := summarize.LockPath(summarize.SessionsDirFrom(statePath), "s-lock")
	if err := os.MkdirAll(filepath.Dir(lock), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock, []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runSummarizeRunMode(t, "checkpoint", "s-lock", tr)
	fake.mu.Lock()
	calls := fake.llmCalls
	fake.mu.Unlock()
	if calls != 0 {
		t.Fatalf("llm calls = %d while locked, want 0", calls)
	}
	// A stale lock (older than 10 minutes) is ignored.
	old := time.Now().Add(-11 * time.Minute)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	runSummarizeRunMode(t, "checkpoint", "s-lock", tr)
	fake.mu.Lock()
	calls = fake.llmCalls
	fake.mu.Unlock()
	if calls == 0 {
		t.Fatal("stale lock blocked the checkpoint")
	}
	if _, err := os.Stat(lock); err == nil {
		t.Fatal("lock not released after the run")
	}
}

func TestAcquireLockIsExclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	release, ok, err := summarize.AcquireLock(path, 0)
	if err != nil || !ok {
		t.Fatalf("first acquire: ok=%v err=%v", ok, err)
	}
	if _, ok, _ := summarize.AcquireLock(path, 0); ok {
		t.Fatal("second acquire succeeded while held")
	}
	release()
	if _, ok, _ := summarize.AcquireLock(path, 0); !ok {
		t.Fatal("acquire after release failed")
	}
}

func TestSessionEndAfterCheckpointSendsOnlyRemainder(t *testing.T) {
	fake, tr, _, _ := checkpointEnv(t, "")
	appendTranscript(t, tr, claudeEvent("user", "alpha work starts", 0), claudeEvent("assistant", "alpha reply", 0))
	runSummarizeRunMode(t, "checkpoint", "s-end", tr)
	appendTranscript(t, tr, claudeEvent("user", "beta-final-text", 0), claudeEvent("assistant", "beta closing", 0))
	runSummarizeRunMode(t, "end", "s-end", tr)

	msgs := summaryUserMessages(t, fake)
	last := msgs[len(msgs)-1]
	if !strings.HasPrefix(last, "CURRENT SUMMARY:\nEnded: ") || !strings.Contains(last, "\n## Goal\nAdd retry.\n") || !strings.Contains(last, "beta-final-text") || strings.Contains(last, "alpha") {
		t.Fatalf("session end request = %q", last)
	}
	obs := observationsOfType(fake, store.SessionSummaryType)
	if len(obs) != 2 {
		t.Fatalf("session summary saves = %d, want 2 (checkpoint and end, same topic key)", len(obs))
	}
	if obs[1]["topic_key"] != "recallmem/session/s-end" {
		t.Fatalf("end summary topic key = %v", obs[1]["topic_key"])
	}
}

func TestPreCompactCheckpointSkipsThresholds(t *testing.T) {
	_, tr, _, started := checkpointEnv(t, "[checkpoint]\nevery_tools = 100\nevery_minutes = 600\nmin_new_tokens = 100000\n")
	appendTranscript(t, tr, claudeEvent("user", "a prompt", 0), claudeEvent("assistant", "a reply", 1))
	runCheckpointHook(t, "s-pc", tr) // a scan just now: PreCompact must not be debounced by it
	if len(*started) != 0 {
		t.Fatal("a plain hook started a run under the thresholds")
	}
	var out, errOut bytes.Buffer
	in := fmt.Sprintf(`{"session_id":"s-pc","cwd":"/work/demo","transcript_path":%q,"hook_event_name":"PreCompact"}`, tr)
	if code := Run([]string{"checkpoint", "--agent", "claude"}, strings.NewReader(in), &out, &errOut); code != 0 {
		t.Fatalf("checkpoint = %d, stderr=%s", code, errOut.String())
	}
	if len(*started) != 1 || !strings.Contains(strings.Join((*started)[0], " "), "summarize-run --mode checkpoint --agent claude --session s-pc") {
		t.Fatalf("started = %v, want one checkpoint run", *started)
	}
}
