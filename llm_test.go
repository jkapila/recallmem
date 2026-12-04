package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// requestOf decodes a recorded chat request.
func requestOf(t *testing.T, body string) (maxTokens float64, messages []struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}) {
	t.Helper()
	var req struct {
		MaxTokens float64 `json:"max_tokens"`
		Messages  []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatalf("bad request JSON: %v", err)
	}
	return req.MaxTokens, req.Messages
}

func TestMaxTokensSentPerCall(t *testing.T) {
	tests := []struct {
		name                   string
		config                 string
		wantSummary, wantBrief float64
	}{
		{name: "defaults", config: "", wantSummary: 2000, wantBrief: 1000},
		{name: "config lowers both", config: "[llm]\nmax_output_tokens = 300\nbrief_max_output_tokens = 300\n", wantSummary: 300, wantBrief: 300},
		{name: "brief limit is its own key", config: "[llm]\nmax_output_tokens = 900\n", wantSummary: 900, wantBrief: 1000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake, srv := newFakeServers(t, "## Goal\nx\n")
			isolateEnv(t, srv.URL, srv.URL)
			appendConfig(t, tt.config)
			runSummarize(t, "s-1", claudeTranscript(t, "prompt"))

			fake.mu.Lock()
			defer fake.mu.Unlock()
			if got, _ := requestOf(t, fake.llmBody); got != tt.wantSummary {
				t.Errorf("summary max_tokens = %v, want %v", got, tt.wantSummary)
			}
			if len(fake.briefBodies) != 1 {
				t.Fatalf("brief calls = %d", len(fake.briefBodies))
			}
			if got, _ := requestOf(t, fake.briefBodies[0]); got != tt.wantBrief {
				t.Errorf("brief max_tokens = %v, want %v", got, tt.wantBrief)
			}
		})
	}
}

func TestInputCeilingTrimsTranscript(t *testing.T) {
	fake, srv := newFakeServers(t, "## Goal\nx\n")
	isolateEnv(t, srv.URL, srv.URL)
	appendConfig(t, "[llm]\nmax_input_tokens = 400\n")
	long := strings.Repeat("alpha beta gamma ", 400)
	logText := runSummarize(t, "s-1", claudeTranscript(t, "OLDEST-MARK "+long, "NEWEST-MARK kept"))

	fake.mu.Lock()
	defer fake.mu.Unlock()
	_, msgs := requestOf(t, fake.llmBody)
	var size int
	for _, m := range msgs {
		size += utf8.RuneCountInString(m.Content)
	}
	if size > 400*4 {
		t.Errorf("request is %d characters, ceiling is %d", size, 400*4)
	}
	if strings.Contains(fake.llmBody, "OLDEST-MARK") || !strings.Contains(fake.llmBody, "NEWEST-MARK kept") {
		t.Errorf("trimming must keep the newest turn and drop the oldest")
	}
	if !strings.Contains(logText, "transcript trimmed") {
		t.Errorf("log lacks the trim line: %q", logText)
	}
}

func TestChatCompleteBackstopCutsInput(t *testing.T) {
	fake, srv := newFakeServers(t, "## Goal\nx\n")
	cfg := defaultConfig()
	cfg.BaseURL = srv.URL + "/v1"
	cfg.MaxInputTokens = 50
	var logw bytes.Buffer
	user := "START " + strings.Repeat("y", 1000)
	if _, err := chatComplete(context.Background(), cfg, "sys", user, 100, &logw); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	maxTokens, msgs := requestOf(t, fake.llmBodies[0])
	if maxTokens != 100 {
		t.Errorf("max_tokens = %v, want 100", maxTokens)
	}
	if got := utf8.RuneCountInString(msgs[0].Content) + utf8.RuneCountInString(msgs[1].Content); got > 50*4 {
		t.Errorf("input is %d characters, ceiling is %d", got, 50*4)
	}
	if !strings.HasPrefix(msgs[1].Content, "START") {
		t.Errorf("backstop must keep the start of the input")
	}
	if !strings.Contains(logw.String(), "input trimmed to 50 tokens") {
		t.Errorf("log = %q", logw.String())
	}
}

func TestLLMLimitsMustBePositive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("RECALLMEM_CONFIG", path)
	for _, src := range []string{"[llm]\nmax_input_tokens = 0\n", "[llm]\nmax_output_tokens = many\n"} {
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadConfig(); err == nil {
			t.Errorf("%q: want an error", src)
		}
	}
}
