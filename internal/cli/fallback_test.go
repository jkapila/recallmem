package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/llm"
	"github.com/jkapila/recallmem/internal/summarize"
)

// newModelServer answers per model name: status and reply text. calls lists the models asked, in order.
func newModelServer(t *testing.T, answers map[string][2]string) (*[]string, config.Config) {
	t.Helper()
	var mu sync.Mutex
	calls := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &req)
		mu.Lock()
		*calls = append(*calls, req.Model)
		mu.Unlock()
		a := answers[req.Model]
		if a[0] != "" && a[0] != "200" {
			code := map[string]int{"401": 401, "404": 404, "429": 429, "500": 500}[a[0]]
			http.Error(w, "boom", code)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": a[1]}}}})
	}))
	t.Cleanup(srv.Close)
	cfg := config.DefaultConfig()
	cfg.BaseURL = srv.URL + "/v1"
	cfg.Model = "primary"
	cfg.FallbackModels = []string{"fb1", "fb2"}
	isolateEnv(t, srv.URL, srv.URL)
	return calls, cfg
}

const goodReply = "## Goal\nG\n## Next steps\nN\n"

func runFallback(t *testing.T, cfg config.Config) (string, string, error) {
	var logw bytes.Buffer
	text, err := llm.SectionReply(t.Context(), cfg, llm.SummarySet, summarize.SummaryPrompt, "USER: hi\n", 100, &logw)
	return text, logw.String(), err
}

func TestFallbackOn500(t *testing.T) {
	calls, cfg := newModelServer(t, map[string][2]string{"primary": {"500", ""}, "fb1": {"200", goodReply}})
	text, log, err := runFallback(t, cfg)
	if err != nil || !strings.Contains(text, "## Goal\nG") {
		t.Fatalf("text %q err %v", text, err)
	}
	if strings.Join(*calls, ",") != "primary,fb1" {
		t.Fatalf("calls = %v", *calls)
	}
	for _, w := range []string{"model primary failed (HTTP 500); trying fb1", "from fallback model fb1"} {
		if !strings.Contains(log, w) {
			t.Errorf("log lacks %q: %s", w, log)
		}
	}
}

func TestFallbackOnNoUsableReply(t *testing.T) {
	calls, cfg := newModelServer(t, map[string][2]string{"primary": {"200", "just prose, no headings"}, "fb1": {"200", goodReply}})
	text, log, err := runFallback(t, cfg)
	if err != nil || !strings.Contains(text, "## Next steps\nN") {
		t.Fatalf("text %q err %v", text, err)
	}
	if strings.Join(*calls, ",") != "primary,primary,fb1" { // primary gets its skeleton retry first
		t.Fatalf("calls = %v", *calls)
	}
	if !strings.Contains(log, "model primary failed (no usable reply); trying fb1") {
		t.Errorf("log = %s", log)
	}
}

func TestNoFallbackOn401(t *testing.T) {
	calls, cfg := newModelServer(t, map[string][2]string{"primary": {"401", ""}})
	if _, _, err := runFallback(t, cfg); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("calls = %v, want only the primary", *calls)
	}
}

func TestEmptyFallbackListKeepsOldBehaviour(t *testing.T) {
	calls, cfg := newModelServer(t, map[string][2]string{"primary": {"500", ""}})
	cfg.FallbackModels = nil
	if _, log, err := runFallback(t, cfg); err == nil || len(*calls) != 1 || strings.Contains(log, "trying") {
		t.Fatalf("err %v calls %v log %q", err, *calls, log)
	}
}

func TestFallbackOn404(t *testing.T) {
	calls, cfg := newModelServer(t, map[string][2]string{"primary": {"404", ""}, "fb1": {"200", goodReply}})
	if _, _, err := runFallback(t, cfg); err != nil || strings.Join(*calls, ",") != "primary,fb1" {
		t.Fatalf("err %v calls %v", err, *calls)
	}
}
