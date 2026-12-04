package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkapila/recallmem/internal/agents"
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/summarize"
)

// writeLines writes one Claude user turn per text into path, replacing it.
func writeLines(t *testing.T, path string, texts ...string) int64 {
	t.Helper()
	var b bytes.Buffer
	for _, s := range texts {
		line, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": s}})
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return int64(b.Len())
}

// AGY can rewrite a transcript shorter. A saved offset past the end is reset, and the
// session still summarizes the whole current file, merged with the checkpoint summary.
func TestShrunkTranscriptSummarizesFromStart(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	statePath := isolateEnv(t, srv.URL, srv.URL)
	path := filepath.Join(t.TempDir(), "s.jsonl")
	size := writeLines(t, path, strings.Repeat("alpha ", 300), strings.Repeat("beta ", 300), "old tail")
	dir := summarize.SessionsDirFrom(statePath)
	if err := summarize.SaveSession(dir, "s-shrink", summarize.SessionState{Offset: size, Summary: "## Goal\nOld goal.\n"}); err != nil {
		t.Fatal(err)
	}
	writeLines(t, path, "short rewritten turn about the retry fix")

	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	var logw bytes.Buffer
	h := agents.HookInput{SessionID: "s-shrink", CWD: "/work/demo", TranscriptPath: path}
	if err := summarize.RunSummary(t.Context(), cfg, store.NewEngram(5*time.Second), statePath, agents.AgentClaude, h, path, &logw); err != nil {
		t.Fatalf("runSummary: %v\n%s", err, logw.String())
	}
	if !strings.Contains(logw.String(), "transcript shrank, re-reading from start") {
		t.Fatalf("reset not logged:\n%s", logw.String())
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	body := fake.llmBody
	if !strings.Contains(body, "Old goal.") || !strings.Contains(body, "short rewritten turn") {
		t.Fatalf("merge did not use the checkpoint summary and the rewritten file: %q", body)
	}
	m, _ := state.LoadState(statePath)
	if _, ok := m["s-shrink"]; !ok {
		t.Fatal("session not marked done")
	}
}

// The checkpoint path resets the saved offset to the new file's length, not old offset plus consumed.
func TestShrunkTranscriptCheckpointResetsOffset(t *testing.T) {
	_, srv := newFakeServers(t, validSummary)
	statePath := isolateEnv(t, srv.URL, srv.URL)
	path := filepath.Join(t.TempDir(), "c.jsonl")
	size := writeLines(t, path, strings.Repeat("gamma ", 400), "long first turn")
	dir := summarize.SessionsDirFrom(statePath)
	if err := summarize.SaveSession(dir, "s-ck", summarize.SessionState{Offset: size + 5000}); err != nil {
		t.Fatal(err)
	}
	short := writeLines(t, path, "a short turn after the rewrite")
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	var logw bytes.Buffer
	h := agents.HookInput{SessionID: "s-ck", CWD: "/work/demo", TranscriptPath: path}
	if err := summarize.RunCheckpointSummary(t.Context(), cfg, store.NewEngram(5*time.Second), statePath, agents.AgentClaude, h, path, &logw); err != nil {
		t.Fatalf("checkpoint: %v\n%s", err, logw.String())
	}
	st, _ := summarize.LoadSession(dir, "s-ck")
	if st.Offset != short {
		t.Fatalf("offset = %d, want %d (the new file's length)", st.Offset, short)
	}
	if !strings.Contains(logw.String(), "transcript shrank") {
		t.Fatalf("reset not logged: %s", logw.String())
	}
}

// The fast scan resets its own offset the same way.
func TestShrunkTranscriptFastScanResetsOffset(t *testing.T) {
	_, srv := newFakeServers(t, validSummary)
	statePath := isolateEnv(t, srv.URL, srv.URL)
	path := filepath.Join(t.TempDir(), "f.jsonl")
	writeLines(t, path, "tiny")
	dir := summarize.SessionsDirFrom(statePath)
	if err := summarize.SaveSession(dir, "s-fast", summarize.SessionState{ScanOffset: 99999}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	var logw bytes.Buffer
	if err := summarize.CheckpointIfDueTo(cfg, agents.AgentClaude, agents.HookInput{SessionID: "s-fast", CWD: "/work/demo", TranscriptPath: path}, &logw); err != nil {
		t.Fatal(err)
	}
	st, _ := summarize.LoadSession(dir, "s-fast")
	fi, _ := os.Stat(path)
	if st.ScanOffset != fi.Size() || !strings.Contains(logw.String(), "transcript shrank") {
		t.Fatalf("ScanOffset = %d (file %d), log %q", st.ScanOffset, fi.Size(), logw.String())
	}
}
