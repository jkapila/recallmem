package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/llm"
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
			fake, srv := newFakeServers(t, validSummary)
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
	fake, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)
	appendConfig(t, "[llm]\nmax_input_tokens = 500\n")
	long := strings.Repeat("alpha beta gamma ", 400)
	logText := runSummarize(t, "s-1", claudeTranscript(t, "OLDEST-MARK "+long, "NEWEST-MARK kept"))

	fake.mu.Lock()
	defer fake.mu.Unlock()
	_, msgs := requestOf(t, fake.llmBody)
	var size int
	for _, m := range msgs {
		size += utf8.RuneCountInString(m.Content)
	}
	if size > 500*4 {
		t.Errorf("request is %d characters, ceiling is %d", size, 500*4)
	}
	if strings.Contains(fake.llmBody, "OLDEST-MARK") || !strings.Contains(fake.llmBody, "NEWEST-MARK kept") {
		t.Errorf("trimming must keep the newest turn and drop the oldest")
	}
	if !strings.Contains(logText, "transcript trimmed") {
		t.Errorf("log lacks the trim line: %q", logText)
	}
}

func TestChatCompleteBackstopCutsInput(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	cfg := config.DefaultConfig()
	cfg.BaseURL = srv.URL + "/v1"
	cfg.MaxInputTokens = 50
	var logw bytes.Buffer
	user := "START " + strings.Repeat("y", 1000)
	if _, err := llm.ChatComplete(context.Background(), cfg, "sys", user, 100, &logw); err != nil {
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
		if _, err := config.LoadConfig(); err == nil {
			t.Errorf("%q: want an error", src)
		}
	}
}

// rawServer answers every chat request with body, so a test controls the JSON exactly.
func rawServer(t *testing.T, body string) (*string, *httptest.Server) {
	t.Helper()
	var last string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		last = string(b)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return &last, srv
}

func TestEmptyReplyNamesFinishReasonAndTokens(t *testing.T) {
	const body = `{"choices":[{"finish_reason":"length","message":{"role":"assistant","content":null,"reasoning":"hidden thoughts"}}],` +
		`"usage":{"completion_tokens":1000,"completion_tokens_details":{"reasoning_tokens":980}}}`
	_, srv := rawServer(t, body)
	cfg := config.DefaultConfig()
	cfg.BaseURL = srv.URL + "/v1"
	var logw bytes.Buffer
	_, err := llm.ChatComplete(context.Background(), cfg, "sys", "user", 1000, &logw)
	if err == nil {
		t.Fatal("null content must be an error, not text")
	}
	want := "model returned no text (finish_reason=length, 1000 completion tokens, 980 reasoning): likely a reasoning model"
	if !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "hidden thoughts") {
		t.Fatalf("error = %q", err)
	}
}

func TestReasoningTextIsNeverTheReply(t *testing.T) {
	_, srv := rawServer(t, `{"choices":[{"finish_reason":"stop","message":{"content":"","reasoning":"thinking aloud"}}]}`)
	cfg := config.DefaultConfig()
	cfg.BaseURL = srv.URL + "/v1"
	var logw bytes.Buffer
	if got, err := llm.ChatComplete(context.Background(), cfg, "sys", "user", 100, &logw); err == nil {
		t.Fatalf("reasoning field returned as reply: %q", got)
	}
}

func TestReasoningParamOnlyForOpenRouter(t *testing.T) {
	tests := []struct {
		name, baseURL, reasoning string
		wantKey                  string // "" means no reasoning key is sent
		wantNote                 bool
	}{
		{name: "openrouter off", baseURL: "https://openrouter.ai", reasoning: "off", wantKey: `"reasoning":{"enabled":false}`},
		{name: "openrouter low", baseURL: "https://openrouter.ai", reasoning: "low", wantKey: `"reasoning":{"effort":"low"}`},
		{name: "openrouter default sends nothing", baseURL: "https://openrouter.ai", reasoning: "default"},
		{name: "other endpoint ignores off", baseURL: "", reasoning: "off", wantNote: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			llm.ReasoningNoted.Store(false)
			fake, srv := newFakeServers(t, validSummary)
			old := http.DefaultClient.Transport
			http.DefaultClient.Transport = remoteTransport{target: srv.URL}
			t.Cleanup(func() { http.DefaultClient.Transport = old })
			cfg := config.DefaultConfig()
			cfg.BaseURL = srv.URL + "/v1" // a local fake, unless the case names OpenRouter
			if tt.baseURL != "" {
				cfg.BaseURL = tt.baseURL + "/v1"
			}
			cfg.Reasoning = tt.reasoning
			var logw bytes.Buffer
			if _, err := llm.ChatComplete(context.Background(), cfg, "sys", "user", 100, &logw); err != nil {
				t.Fatal(err)
			}
			fake.mu.Lock()
			defer fake.mu.Unlock()
			body := fake.llmBodies[0]
			if tt.wantKey == "" && strings.Contains(body, `"reasoning"`) {
				t.Errorf("request has a reasoning key: %s", body)
			}
			if tt.wantKey != "" && !strings.Contains(body, tt.wantKey) {
				t.Errorf("request lacks %s: %s", tt.wantKey, body)
			}
			if got := strings.Contains(logw.String(), "llm.reasoning"); got != tt.wantNote {
				t.Errorf("stderr note = %v, want %v: %q", got, tt.wantNote, logw.String())
			}
		})
	}
}

func TestReasoningValuesValidated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("RECALLMEM_CONFIG", path)
	if err := os.WriteFile(path, []byte("[llm]\nreasoning = \"high\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.LoadConfig(); err == nil {
		t.Fatal("reasoning = high should be rejected")
	}
}
