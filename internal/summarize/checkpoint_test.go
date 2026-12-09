package summarize

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jkapila/recallmem/internal/agents"
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
)

func TestSaveSessionConcurrent(t *testing.T) {
	dir := t.TempDir()
	const n = 20
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := SaveSession(dir, "s1", SessionState{Offset: int64(i + 1), Summary: fmt.Sprintf("state %d", i+1)}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	st, err := LoadSession(dir, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if st.Offset < 1 || st.Offset > n || st.Summary != fmt.Sprintf("state %d", st.Offset) {
		t.Fatalf("loaded state is not one that was written: %+v", st)
	}
	if tmps, _ := filepath.Glob(filepath.Join(dir, "*.tmp")); len(tmps) > 0 {
		t.Fatalf("temp files left: %v", tmps)
	}
}

// writeTrailing writes the real corrupt shape: one valid object followed by "\n}".
func writeTrailing(t *testing.T, dir, id string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, id+".json"), []byte(`{"offset":42,"summary":"kept"}`+"\n}"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadSessionTrailingBytes(t *testing.T) {
	dir := t.TempDir()
	writeTrailing(t, dir, "s1")
	st, err := LoadSession(dir, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if st.Offset != 42 || st.Summary != "kept" {
		t.Fatalf("got %+v", st)
	}
}

func TestRunRecordedFailureOnTrailingBytesFile(t *testing.T) {
	root := t.TempDir()
	statePath := filepath.Join(root, "done.json")
	dir := SessionsDirFrom(statePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeTrailing(t, dir, "s1")
	// A directory as transcript makes RunSummary fail after loading state, with no engram or LLM call.
	h := agents.HookInput{SessionID: "s1", CWD: root}
	if err := runRecorded(context.Background(), config.Config{}, nil, statePath, "end", "claude", h, root, io.Discard); err == nil {
		t.Fatal("want an error from a directory transcript")
	}
	st, err := LoadSession(dir, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if st.LastError == "" || st.Mode != "end" || st.Offset != 42 {
		t.Fatalf("failure not recorded over the old state: %+v", st)
	}
}

type fakeProjectStore struct {
	store.Store
	project string
}

func (f fakeProjectStore) ProjectFor(string) (string, error) { return f.project, nil }

func TestSessionProjectPinned(t *testing.T) {
	eng := fakeProjectStore{project: "business"}
	if p, _ := sessionProject(eng, "hq", "/hq/gtm"); p != "hq" {
		t.Fatalf("pinned project ignored: %q", p)
	}
	if p, _ := sessionProject(eng, "", "/hq/gtm"); p != "business" {
		t.Fatalf("unpinned session not resolved: %q", p)
	}
}

func TestEnded(t *testing.T) {
	done := map[string]string{"s1": "2026-12-08T04:48:27Z"}
	cases := []struct {
		name, id, scan string
		want           bool
	}{
		{"not in done", "s2", "2026-12-09T07:00:00Z", false},
		{"scan before done", "s1", "2026-12-08T04:40:00.5Z", true},
		{"scan in the done second", "s1", "2026-12-08T04:48:27.9Z", true},
		{"scan after done", "s1", "2026-12-09T07:17:47.1Z", false},
		{"no scan time", "s1", "", true},
	}
	for _, c := range cases {
		if got := ended(done, c.id, SessionState{LastScan: c.scan}); got != c.want {
			t.Errorf("%s: ended = %v, want %v", c.name, got, c.want)
		}
	}
}

// A session catch-up marked done that the user came back to is caught again once it is
// quiet; a session with no scan after its done time is left alone.
func TestCatchUpTakesResumedSession(t *testing.T) {
	root := t.TempDir()
	statePath := filepath.Join(root, "done.json")
	dir := SessionsDirFrom(statePath)
	transcript := filepath.Join(root, "t.jsonl")
	if err := os.WriteFile(transcript, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	old := now.Add(-2 * time.Hour)
	if err := os.Chtimes(transcript, old, old); err != nil {
		t.Fatal(err)
	}
	defer func(f func() time.Time) { state.Now = f }(state.Now)
	state.Now = func() time.Time { return now }
	if err := os.WriteFile(statePath, []byte(`{"resumed":"2026-12-08T04:48:27Z","ended":"2026-12-08T04:48:27Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for id, scan := range map[string]string{"resumed": "2026-12-09T09:00:00Z", "ended": "2026-12-08T04:40:00Z"} {
		if err := SaveSession(dir, id, SessionState{Session: id, Agent: "claude", Transcript: transcript, LastScan: scan}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := catchUpSessions(statePath, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Session != "resumed" {
		t.Fatalf("got %+v, want only the resumed session", list)
	}
}
