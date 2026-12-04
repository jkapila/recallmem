package llm

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/config"
)

// A 401 sent with no key names the missing key instead of echoing the server's text.
func TestUnauthorizedWithoutKeyNamesTheKey(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":"Missing Authentication header"}`)
	}))
	t.Cleanup(srv.Close)
	cfg := config.DefaultConfig()
	cfg.BaseURL = srv.URL + "/v1"
	cfg.APIKeyEnv = "OPENROUTER_API_KEY"
	var logw bytes.Buffer
	_, err := ChatComplete(context.Background(), cfg, "sys", "user", 10, &logw)
	want := "no API key reached RecallMem (env OPENROUTER_API_KEY not set and no api_key in config)"
	if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "Missing Authentication") {
		t.Fatalf("error = %v, want it to contain %q", err, want)
	}
}

// With a key sent, a 401 keeps the server's text: the key is the server's problem then.
func TestUnauthorizedWithKeyKeepsServerText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error":"invalid api key"}`)
	}))
	t.Cleanup(srv.Close)
	cfg := config.DefaultConfig()
	cfg.BaseURL = srv.URL + "/v1"
	cfg.APIKey = "sk-test"
	var logw bytes.Buffer
	_, err := ChatComplete(context.Background(), cfg, "sys", "user", 10, &logw)
	if err == nil || !strings.Contains(err.Error(), "invalid api key") || strings.Contains(err.Error(), "no API key reached") {
		t.Fatalf("error = %v", err)
	}
}
