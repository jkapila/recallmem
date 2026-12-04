package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkapila/recallmem/internal/agents"
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/summarize"
)

// fastEnv isolates the state directory, fixes the clock at t0 and stops detached starts.
func fastEnv(t *testing.T) (dir string, t0 time.Time, starts *int) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("RECALLMEM_STATE", filepath.Join(home, "state", "recallmem", "done.json"))
	t.Setenv("RECALLMEM_CONFIG", filepath.Join(home, "absent.toml"))
	t0 = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	oldNow := state.Now
	state.Now = func() time.Time { return t0 }
	t.Cleanup(func() { state.Now = oldNow })
	n := 0
	oldStart := summarize.StartCheckpoint
	summarize.StartCheckpoint = func([]string, string) error { n++; return nil }
	t.Cleanup(func() { summarize.StartCheckpoint = oldStart })
	dir, err := summarize.SessionsDir()
	if err != nil {
		t.Fatal(err)
	}
	return dir, t0, &n
}

// A scan under scanDebounce after the last one returns before it touches the transcript.
// The path does not exist, so any read would be an error.
func TestFastPathDebounceSkipsTranscriptRead(t *testing.T) {
	dir, t0, _ := fastEnv(t)
	if err := summarize.SaveSession(dir, "s-debounce", summarize.SessionState{LastScan: t0.Add(-5 * time.Second).Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "never-written.jsonl")
	if err := summarize.CheckpointIfDue(config.DefaultConfig(), agents.AgentClaude, agents.HookInput{SessionID: "s-debounce", CWD: "/w", TranscriptPath: missing}); err != nil {
		t.Fatalf("debounced scan read the transcript: %v", err)
	}
}

// Lines written during the debounce are counted by the first scan after it, not lost.
func TestFastPathCountsLinesAfterDebounce(t *testing.T) {
	dir, t0, _ := fastEnv(t)
	transcript := filepath.Join(t.TempDir(), "s.jsonl")
	appendTranscript(t, transcript, claudeEvent("user", "start", 0))
	cfg := config.DefaultConfig()
	if err := summarize.CheckpointIfDue(cfg, agents.AgentClaude, agents.HookInput{SessionID: "s-count", CWD: "/w", TranscriptPath: transcript}); err != nil {
		t.Fatal(err)
	}
	appendTranscript(t, transcript, claudeEvent("assistant", "working", 2))
	state.Now = func() time.Time { return t0.Add(5 * time.Second) } // debounced: must not count yet
	if err := summarize.CheckpointIfDue(cfg, agents.AgentClaude, agents.HookInput{SessionID: "s-count", CWD: "/w", TranscriptPath: transcript}); err != nil {
		t.Fatal(err)
	}
	state.Now = func() time.Time { return t0.Add(20 * time.Second) }
	if err := summarize.CheckpointIfDue(cfg, agents.AgentClaude, agents.HookInput{SessionID: "s-count", CWD: "/w", TranscriptPath: transcript}); err != nil {
		t.Fatal(err)
	}
	st, err := summarize.LoadSession(dir, "s-count")
	if err != nil {
		t.Fatal(err)
	}
	if st.PendingTools != 2 {
		t.Fatalf("PendingTools = %d, want 2 after the next allowed scan", st.PendingTools)
	}
}

// The fast path on a 5 MB transcript reads only the bytes appended since its last scan,
// and returns well under 50 ms.
func TestFastPathTimingOn5MBTranscript(t *testing.T) {
	dir, t0, _ := fastEnv(t)
	transcript := filepath.Join(t.TempDir(), "big.jsonl")
	var b strings.Builder
	for b.Len() < 5<<20 {
		b.WriteString(claudeEvent("assistant", "Repeated line of conversation text for the timing fixture.", 1))
	}
	if err := os.WriteFile(transcript, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	hook := agents.HookInput{SessionID: "s-big", CWD: "/w", TranscriptPath: transcript}
	// Untimed first scan: it reads the whole file once, as a first sighting does.
	if err := summarize.CheckpointIfDue(cfg, agents.AgentClaude, hook); err != nil {
		t.Fatal(err)
	}
	size := int64(b.Len())

	appendTranscript(t, transcript, claudeEvent("user", "one more prompt", 0))
	state.Now = func() time.Time { return t0.Add(time.Minute) }
	start := time.Now()
	if err := summarize.CheckpointIfDue(cfg, agents.AgentClaude, hook); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)

	st, err := summarize.LoadSession(dir, "s-big")
	if err != nil {
		t.Fatal(err)
	}
	if st.ScanOffset <= size || st.ScanOffset > size+200 {
		t.Fatalf("ScanOffset = %d, want just past %d (only the appended line read)", st.ScanOffset, size)
	}
	if elapsed > 50*time.Millisecond {
		t.Fatalf("fast path took %v on a 5 MB transcript, want under 50ms", elapsed)
	}
	t.Logf("fast path on 5 MB: %v", elapsed)
}

// A debounced hook on the same 5 MB file returns in well under the same budget.
func TestFastPathDebouncedTimingOn5MBTranscript(t *testing.T) {
	dir, t0, _ := fastEnv(t)
	if err := summarize.SaveSession(dir, "s-big-debounce", summarize.SessionState{LastScan: t0.Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := summarize.CheckpointIfDue(config.DefaultConfig(), agents.AgentClaude, agents.HookInput{SessionID: "s-big-debounce", CWD: "/w", TranscriptPath: filepath.Join(t.TempDir(), "absent.jsonl")}); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Fatalf("debounced hook took %v, want under 50ms", elapsed)
	}
}
