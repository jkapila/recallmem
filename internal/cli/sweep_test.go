package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/summarize"
	"github.com/jkapila/recallmem/internal/transcripts"
)

// synthetic conversation rows: no real conversation content is used.
func writeAGFixture(t *testing.T, root string, t0 time.Time) {
	t.Helper()
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(root, "conversation_summaries.db")
	fmtT := func(d time.Duration) string {
		return t0.Add(-d).Format("2006-01-02 15:04:05.000000000") + "+00:00"
	}
	sql := "create table conversation_summaries (conversation_id text primary key, last_modified_time text not null, " +
		"workspace_uris text not null, parent_conversation_id text not null default '');" +
		"insert into conversation_summaries (conversation_id, last_modified_time, workspace_uris, parent_conversation_id) values " +
		"('c-old', '" + fmtT(time.Hour) + "', '[\"file:///work/demo\"]', ''), " +
		"('c-recent', '" + fmtT(time.Minute) + "', '[\"file:///work/demo\"]', ''), " +
		"('c-other', '" + fmtT(time.Hour) + "', '[\"file:///work/other\"]', ''), " +
		"('c-child', '" + fmtT(time.Hour) + "', '[\"file:///work/demo\"]', 'c-old'), " +
		"('c-notranscript', '" + fmtT(time.Hour) + "', '[\"file:///work/demo\"]', '');"
	if out, err := exec.Command("sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 fixture: %v: %s", err, out)
	}
	for _, id := range []string{"c-old", "c-recent", "c-other", "c-child"} {
		dir := filepath.Join(root, "brain", id, ".system_generated", "logs")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		lines := `{"type":"USER_INPUT","content":"synthetic user text for ` + id + `"}` + "\n" +
			`{"type":"PLANNER_RESPONSE","content":"synthetic reply for ` + id + `"}` + "\n"
		if err := os.WriteFile(filepath.Join(dir, "transcript.jsonl"), []byte(lines), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// The sweep takes only finished conversations of the folder, skips sub-agents and
// conversations with no transcript, and moves the watermark to now-10m.
func TestSweepSummarizesFinishedFolderConversations(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	fake, srv := newFakeServers(t, validSummary)
	statePath := isolateEnv(t, srv.URL, srv.URL)
	root, err := transcripts.AntigravityDir()
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	oldNow := state.Now
	state.Now = func() time.Time { return t0 }
	t.Cleanup(func() { state.Now = oldNow })
	writeAGFixture(t, root, t0)

	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	var logw strings.Builder
	if err := summarize.SweepRun(t.Context(), cfg, store.NewEngram(5*time.Second), statePath, "/work/demo", &logw); err != nil {
		t.Fatalf("sweep: %v\n%s", err, logw.String())
	}

	fake.mu.Lock()
	summarized := map[string]bool{}
	for _, o := range fake.observations {
		if o["type"] == store.SessionSummaryType {
			summarized[o["session_id"].(string)] = true
		}
	}
	fake.mu.Unlock()
	if !summarized["c-old"] || len(summarized) != 1 {
		t.Fatalf("summarized sessions = %v, want only c-old", summarized)
	}
	if !strings.Contains(logw.String(), "c-notranscript") {
		t.Errorf("missing-transcript conversation not logged:\n%s", logw.String())
	}

	marks, err := summarize.LoadWatermarks(filepath.Join(filepath.Dir(statePath), "sweep.json"))
	if err != nil {
		t.Fatal(err)
	}
	cut, err := time.Parse(time.RFC3339Nano, marks["/work/demo"])
	if err != nil || !cut.Equal(t0.Add(-summarize.SweepQuiet)) {
		t.Fatalf("watermark = %q, want now-10m", marks["/work/demo"])
	}
	var check map[string]string
	data, _ := os.ReadFile(filepath.Join(filepath.Dir(statePath), "sweep.json"))
	json.Unmarshal(data, &check)
	if len(check) != 1 {
		t.Fatalf("sweep.json = %v", check)
	}
}

// inject starts the sweep as a detached command, once per session start.
func TestSweepLaunchUsesStubbableStarter(t *testing.T) {
	var got []string
	old := summarize.StartSweep
	summarize.StartSweep = func(args []string, _ string) error { got = args; return nil }
	t.Cleanup(func() { summarize.StartSweep = old })
	var errOut strings.Builder
	summarize.LaunchSweep("/work/demo", &errOut)
	if strings.Join(got, " ") != "sweep --agent antigravity --cwd /work/demo" {
		t.Fatalf("launched %v", got)
	}
}
