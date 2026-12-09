package store

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeEngram mimics engram 3.7.2's session endpoints; existing ids answer GET 200.
type fakeEngram struct {
	mu       sync.Mutex
	existing map[string]bool
	regID    string // id echoed by POST /sessions; "" echoes the requested id
	ended    []string
	obs      []map[string]any
}

func newFakeEngram(t *testing.T, f *fakeEngram) *Engram {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if !f.existing[r.PathValue("id")] {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"error":"session not found"}`)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": r.PathValue("id"), "project": "demo"})
	})
	mux.HandleFunc("POST /sessions", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		id := f.regID
		if id == "" {
			id, _ = body["id"].(string)
		}
		json.NewEncoder(w).Encode(map[string]any{"id": id, "status": "created"})
	})
	mux.HandleFunc("POST /sessions/{id}/end", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.ended = append(f.ended, r.URL.EscapedPath())
		f.mu.Unlock()
		io.WriteString(w, `{"status":"completed"}`)
	})
	mux.HandleFunc("POST /observations", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.obs = append(f.obs, body)
		f.mu.Unlock()
		io.WriteString(w, `{"id":1}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &Engram{Base: srv.URL, http: &http.Client{Timeout: 5 * time.Second}}
}

func TestSaveSummaryEndsNewSession(t *testing.T) {
	f := &fakeEngram{}
	if err := newFakeEngram(t, f).SaveSummary("s-new", "demo", "/w", "x"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.ended, ",") != "/sessions/s-new/end" {
		t.Errorf("ended = %v, want s-new", f.ended)
	}
}

func TestSaveSummaryLeavesActiveSessionOpen(t *testing.T) {
	f := &fakeEngram{existing: map[string]bool{"s-live": true}}
	if err := newFakeEngram(t, f).SaveSummary("s-live", "demo", "/w", "x"); err != nil {
		t.Fatal(err)
	}
	if len(f.ended) != 0 {
		t.Errorf("ended = %v, want none: the agent owns its live session", f.ended)
	}
	if len(f.obs) != 1 || f.obs[0]["session_id"] != "s-live" {
		t.Errorf("observations = %v", f.obs)
	}
}

func TestSaveSummaryEndsContinuation(t *testing.T) {
	f := &fakeEngram{existing: map[string]bool{"s/old": true}, regID: "s/old:resume:2"}
	if err := newFakeEngram(t, f).SaveSummary("s/old", "demo", "/w", "x"); err != nil {
		t.Fatal(err)
	}
	if len(f.obs) != 1 || f.obs[0]["session_id"] != "s/old:resume:2" || f.obs[0]["topic_key"] != "recallmem/session/s/old" {
		t.Errorf("observations = %v", f.obs)
	}
	if strings.Join(f.ended, ",") != "/sessions/s%2Fold:resume:2/end" {
		t.Errorf("ended = %v, want the escaped continuation id", f.ended)
	}
}

func writeConfig(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".engram"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".engram", "config.json"), []byte(`{"project_name":"`+name+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestConfigProject(t *testing.T) {
	root := t.TempDir()
	writeConfig(t, root, "hq")
	writeConfig(t, filepath.Join(root, "gtm"), "business")
	deep := filepath.Join(root, "content", "references", "newsletters")
	repo := filepath.Join(root, "code", "repo")
	for _, d := range []string{deep, filepath.Join(root, "gtm", "sub"), filepath.Join(repo, ".git"), filepath.Join(repo, "pkg")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cases := map[string]string{
		deep:                              "hq",
		filepath.Join(root, "gtm", "sub"): "business",
		filepath.Join(repo, "pkg"):        "", // the repo root stops the walk
	}
	for dir, want := range cases {
		if got := configProject(dir); got != want {
			t.Errorf("configProject(%s) = %q, want %q", dir, got, want)
		}
	}
	t.Chdir(deep)
	if got := configProject("."); got != "hq" {
		t.Errorf("configProject(.) = %q, want hq", got)
	}
}
