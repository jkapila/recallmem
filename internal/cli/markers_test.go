package cli

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/memory"
)

func runSummary(t *testing.T, transcript string) string {
	t.Helper()
	code, _, errOut := runCLI("summarize-run", "--agent", "claude", "--session", "s-1", "--cwd", "/work/demo", "--transcript", transcript)
	if code != 0 {
		t.Fatalf("summarize-run = %d, %s", code, errOut)
	}
	return errOut
}

func TestMarkersSavedBySummary(t *testing.T) {
	fake := saveEnv(t)
	tr := claudeTranscript(t, "remember: [fact] db: postgres #infra\n```\nremember: [fact] fenced: x\n```\n> remember: [fact] quoted: x\n<private>remember: [fact] secret: x</private>")
	errOut := runSummary(t, tr)
	if !strings.Contains(errOut, "session s-1: memory: saved 1, replaced 0") {
		t.Fatalf("log %q", errOut)
	}
	path, _ := memory.File("demo")
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "- [fact] db: postgres #infra (since ") || strings.Contains(string(data), "fenced") ||
		strings.Contains(string(data), "quoted") || strings.Contains(string(data), "secret") {
		t.Fatalf("memory file:\n%s", data)
	}
	fake.mu.Lock()
	n := len(fake.observations)
	fake.mu.Unlock()
	if n != 3 { // memory sync, summary, brief
		t.Fatalf("observations = %d", n)
	}
}

func TestMarkersSavedWhenProjectNotAllowedForRemote(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	http.DefaultClient.Transport = remoteTransport{target: srv.URL}
	t.Cleanup(func() { http.DefaultClient.Transport = nil })
	isolateEnv(t, remoteHost, srv.URL)
	t.Setenv("XDG_DATA_HOME", filepath.Join(t.TempDir(), "data"))
	errOut := runSummary(t, claudeTranscript(t, "remember: [decision] db: postgres"))
	if !strings.Contains(errOut, "not in privacy.remote_projects") || !strings.Contains(errOut, "memory: saved 1") {
		t.Fatalf("log %q", errOut)
	}
	path, _ := memory.File("demo")
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), "- [decision] db: postgres") {
		t.Fatalf("memory file:\n%s", data)
	}
	if fake.llmCalls != 0 {
		t.Fatal("LLM was called")
	}
}

func TestBriefInputHasProjectMemoryNotUserMemory(t *testing.T) {
	fake := saveEnv(t)
	cwd := t.TempDir()
	runCLI("save", "fact", "db: postgres", "--cwd", cwd)
	runCLI("save", "user", "tone: blunt-secret-pref", "--cwd", cwd)
	runSummary(t, claudeTranscript(t, "hello there"))
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.briefBodies) != 1 {
		t.Fatalf("brief calls = %d", len(fake.briefBodies))
	}
	b := fake.briefBodies[0]
	if !strings.Contains(b, "CURRENT MEMORY (authoritative") || !strings.Contains(b, "db: postgres") || strings.Contains(b, "blunt-secret-pref") {
		t.Fatalf("brief body:\n%s", b)
	}
	for _, b := range fake.llmBodies {
		if strings.Contains(b, "blunt-secret-pref") {
			t.Fatal("user memory reached the LLM")
		}
	}
}
