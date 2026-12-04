package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/redact"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
)

// remoteHost is a base_url host that is not local. remoteTransport sends its
// requests to the fake LLM server, so the test can see what would leave.
const remoteHost = "http://llm.remote.example"

type remoteTransport struct{ target string }

func (rt remoteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r2 := r.Clone(r.Context())
	u := r2.URL
	u.Scheme, u.Host = "http", strings.TrimPrefix(rt.target, "http://")
	r2.Host = u.Host
	return http.DefaultTransport.RoundTrip(r2)
}

// appendConfig adds TOML to the isolated config file that isolateEnv wrote.
func appendConfig(t *testing.T, extra string) {
	t.Helper()
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "recallmem", "config.toml")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(extra); err != nil {
		t.Fatal(err)
	}
}

// claudeTranscript writes a Claude-format JSONL transcript with one user turn per text.
func claudeTranscript(t *testing.T, texts ...string) string {
	t.Helper()
	var b bytes.Buffer
	for _, s := range texts {
		line, err := json.Marshal(map[string]any{
			"type":    "user",
			"message": map[string]any{"role": "user", "content": s},
		})
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLocalBaseURL(t *testing.T) {
	tests := map[string]bool{
		"http://localhost:8080/v1":     true,
		"http://LOCALHOST/v1":          true,
		"http://127.0.0.1:8080/v1":     true,
		"http://[::1]:8080/v1":         true,
		"https://openrouter.ai/api/v1": false,
		"http://10.0.0.5:8080/v1":      false,
		"http://[::1":                  false, // does not parse: treated as remote
	}
	for base, want := range tests {
		if got := (config.Config{BaseURL: base}).IsLocal(); got != want {
			t.Errorf("isLocal(%q) = %v, want %v", base, got, want)
		}
	}
}

func TestLoadPrivacyConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	t.Setenv("RECALLMEM_CONFIG", path)

	tests := []struct {
		name    string
		src     string
		want    []string
		redact  bool
		wantErr bool
	}{
		{name: "defaults", src: "", want: nil, redact: true},
		{name: "allow-list", src: "[privacy]\nremote_projects = [\"mltreelib\", 'other']\n", want: []string{"mltreelib", "other"}, redact: true},
		{name: "empty list", src: "[privacy]\nremote_projects = []\n", want: nil, redact: true},
		{name: "redact off", src: "[privacy]\nredact = false\n", want: nil, redact: false},
		{name: "bad redact", src: "[privacy]\nredact = maybe\n", wantErr: true},
		{name: "not a list", src: "[privacy]\nremote_projects = demo\n", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tt.src), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := config.LoadConfig()
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if !strings.EqualFold(strings.Join(cfg.RemoteProjects, ","), strings.Join(tt.want, ",")) || cfg.Redact != tt.redact {
				t.Fatalf("RemoteProjects=%v Redact=%v, want %v %v", cfg.RemoteProjects, cfg.Redact, tt.want, tt.redact)
			}
		})
	}
}

func TestSummarizePolicy(t *testing.T) {
	const secret = "tok-live-9f8e7d6c5b4a"
	const email = "jane.doe@example.org"
	pem := "-----BEGIN " + "PRIVATE KEY-----\nMIIBOgIBAAJBAKj34GkxFhD90vcNLYLInFEX6Ppy1tPf9Cnzj4p4WGeKLs1Pt8Qu\n-----END " + "PRIVATE KEY-----"
	pemOpen := "-----BEGIN " + "PRIVATE KEY-----\nMIIBOgIBAAJBAKj34GkxFhD90vcNLYLInFEX6Ppy1tPf9Cnzj4p4WGeKLs1Pt8Qu"
	const entropy = "Tq8mV2zR9kL4pX7wN1bH6cY3sJ0dF5gA8eU2iOwx"
	clean := "fix the upload retry with " + email + " and " + secret

	tests := []struct {
		name      string
		remote    bool
		privacy   string // appended to config.toml
		content   string
		wantSent  bool
		wantLog   string // substring of summarize.log output
		wantDone  bool
		unredacts bool // the request is expected to contain the raw email (redact off, local)
	}{
		{name: "local endpoint sends and masks", remote: false, content: clean,
			wantSent: true, wantLog: "email=1", wantDone: true},
		{name: "local endpoint with redact off sends raw text", remote: false, privacy: "[privacy]\nredact = false\n",
			content: clean, wantSent: true, wantLog: "redaction off", wantDone: true, unredacts: true},
		{name: "remote project not listed is skipped", remote: true, content: clean,
			wantSent: false, wantLog: "not in privacy.remote_projects", wantDone: false},
		{name: "remote listed with complete PEM is sent masked", remote: true, privacy: "[privacy]\nremote_projects = [\"demo\"]\n",
			content: "here is the key\n" + pem, wantSent: true, wantLog: "pem-private-key=1", wantDone: true},
		{name: "remote listed with unterminated PEM is skipped", remote: true, privacy: "[privacy]\nremote_projects = [\"demo\"]\n",
			content: "here is the key\n" + pemOpen, wantSent: false, wantLog: "pem-partial found", wantDone: false},
		{name: "remote listed with entropy token is sent masked", remote: true, privacy: "[privacy]\nremote_projects = [\"demo\"]\n",
			content: "value " + entropy, wantSent: true, wantLog: "entropy=1", wantDone: true},
		{name: "remote listed and clean is sent without secrets", remote: true, privacy: "[privacy]\nremote_projects = [\"demo\"]\n",
			content: clean, wantSent: true, wantLog: "env:RECALLMEM_TEST_API_TOKEN=1", wantDone: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("RECALLMEM_TEST_API_TOKEN", secret)
			redact.ResetEnvSecrets()
			t.Cleanup(redact.ResetEnvSecrets)

			fake, srv := newFakeServers(t, validSummary)
			llm := srv.URL
			if tt.remote {
				llm = remoteHost
				old := http.DefaultClient.Transport
				http.DefaultClient.Transport = remoteTransport{target: srv.URL}
				t.Cleanup(func() { http.DefaultClient.Transport = old })
			}
			statePath := isolateEnv(t, llm, srv.URL)
			if tt.privacy != "" {
				appendConfig(t, tt.privacy)
			}
			transcript := claudeTranscript(t, tt.content)

			var out, errOut bytes.Buffer
			args := []string{"summarize-run", "--agent", "claude", "--session", "s-1",
				"--cwd", "/work/demo", "--transcript", transcript}
			if code := Run(args, strings.NewReader(""), &out, &errOut); code != 0 {
				t.Fatalf("summarize-run = %d, stderr=%s", code, errOut.String())
			}
			if !strings.Contains(errOut.String(), tt.wantLog) {
				t.Errorf("log %q lacks %q", errOut.String(), tt.wantLog)
			}

			fake.mu.Lock()
			sent := fake.llmCalls > 0
			body := strings.Join(fake.llmBodies, "\n") // every request, summary and brief
			fake.mu.Unlock()
			if sent != tt.wantSent {
				t.Fatalf("llm called = %v, want %v", sent, tt.wantSent)
			}
			if tt.wantSent && !tt.unredacts {
				for _, leak := range []string{secret, email, entropy, "MIIBOgIBAAJB"} {
					if strings.Contains(body, leak) {
						t.Errorf("llm request body contains %q", leak)
					}
				}
			}
			if tt.unredacts && !strings.Contains(body, email) {
				t.Errorf("redact=false should send the raw text")
			}

			state, err := state.LoadState(statePath)
			if err != nil {
				t.Fatal(err)
			}
			if _, done := state["s-1"]; done != tt.wantDone {
				t.Fatalf("marked done = %v, want %v", done, tt.wantDone)
			}
		})
	}
}

func TestPrivateTagsNeverSent(t *testing.T) {
	tests := []struct {
		name    string
		privacy string // appended to config.toml
	}{
		{name: "redaction on"},
		{name: "redaction off", privacy: "[privacy]\nredact = false\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake, srv := newFakeServers(t, validSummary)
			statePath := isolateEnv(t, srv.URL, srv.URL)
			appendConfig(t, tt.privacy)
			transcript := claudeTranscript(t,
				"use ZEBRA-VISIBLE-1 <private>ZEBRA-PRIVATE-42</private> here",
				"<Private>\nZEBRA-MULTI-3\nline two\n</private>",
				"<PRIVATE>ZEBRA-UNCLOSED-7 hides to the end of this turn",
				"ZEBRA-AFTER-OK is the next turn and stays",
			)
			logText := runSummarize(t, "s-1", transcript)
			if !strings.Contains(logText, "private=3") {
				t.Errorf("log lacks private=3: %q", logText)
			}
			fake.mu.Lock()
			bodies := append([]string(nil), fake.llmBodies...)
			fake.mu.Unlock()
			if len(bodies) == 0 {
				t.Fatal("no LLM call was made")
			}
			for _, body := range bodies {
				for _, secret := range []string{"ZEBRA-PRIVATE-42", "ZEBRA-MULTI-3", "ZEBRA-UNCLOSED-7"} {
					if strings.Contains(body, secret) {
						t.Errorf("LLM request contains %s: %s", secret, body)
					}
				}
			}
			if !strings.Contains(fake.llmBody, "ZEBRA-VISIBLE-1") || !strings.Contains(fake.llmBody, "ZEBRA-AFTER-OK") {
				t.Errorf("visible text was dropped from the summary request")
			}
			for _, o := range observationsOfType(fake, store.SessionSummaryType) {
				if strings.Contains(o["content"].(string), "ZEBRA-PRIVATE") {
					t.Errorf("private text stored in engram")
				}
			}
			if _, err := os.Stat(statePath); err != nil {
				t.Errorf("session not marked done: %v", err)
			}
		})
	}
}
