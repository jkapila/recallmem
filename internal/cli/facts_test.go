package cli

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/memory"
)

const factsSummary = validSummary + "## Facts\n- [fact] early bird price: 1499\n- [decision] db: postgres\n- [user] tone: blunt\n- [fact] nokey\n"

func TestFactsExtractedFromSummaryReply(t *testing.T) {
	fake, srv := newFakeServers(t, factsSummary)
	isolateEnv(t, srv.URL, srv.URL)
	t.Setenv("XDG_DATA_HOME", filepath.Join(t.TempDir(), "data"))
	cwd := t.TempDir()
	runCLI("save", "fact", "color: teal", "--cwd", cwd)
	runCLI("save", "user", "tone: secret-user-pref", "--cwd", cwd)
	up, _ := memory.UserFile()
	os.MkdirAll(filepath.Dir(up), 0o700)
	os.WriteFile(up, []byte("## User\n- [fact] secretkey: x\n"), 0o600)
	errOut := runSummary(t, claudeTranscript(t, "hello there"))
	if !strings.Contains(errOut, "session s-1: facts: saved 2, replaced 0") {
		t.Fatalf("log %q", errOut)
	}
	path, _ := memory.File("demo")
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "- [fact] early bird price: 1499") || !strings.Contains(string(data), "- [decision] db: postgres") ||
		strings.Contains(string(data), "blunt") || strings.Contains(string(data), "nokey") {
		t.Fatalf("memory file:\n%s", data)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	body := fake.llmBody
	if !strings.Contains(body, "KNOWN KEYS: color") || strings.Contains(body, "secret-user-pref") || strings.Contains(body, "tone") || strings.Contains(body, "secretkey") {
		t.Fatalf("llm body lacks project keys or leaks user keys:\n%s", body)
	}
	for _, o := range fake.observations {
		if c, _ := o["content"].(string); strings.Contains(c, "## Goal") && strings.Contains(c, "## Facts") {
			t.Fatalf("summary kept the Facts section: %q", c)
		}
	}
}

func TestSummaryWithoutFactsStillSaved(t *testing.T) {
	fake := saveEnv(t)
	errOut := runSummary(t, claudeTranscript(t, "hello there"))
	if strings.Contains(errOut, "facts:") || strings.Contains(errOut, "failed") {
		t.Fatalf("log %q", errOut)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.observations) != 2 || strings.Contains(fake.llmBody, "KNOWN KEYS:") { // summary, brief; no keys yet
		t.Fatalf("observations %d, body %q", len(fake.observations), fake.llmBody)
	}
}

func TestFactsNotExtractedWhenPrivacySkips(t *testing.T) {
	fake, srv := newFakeServers(t, factsSummary)
	http.DefaultClient.Transport = remoteTransport{target: srv.URL}
	t.Cleanup(func() { http.DefaultClient.Transport = nil })
	isolateEnv(t, remoteHost, srv.URL)
	t.Setenv("XDG_DATA_HOME", filepath.Join(t.TempDir(), "data"))
	errOut := runSummary(t, claudeTranscript(t, "remember: [fact] kept: yes"))
	path, _ := memory.File("demo")
	data, _ := os.ReadFile(path)
	if fake.llmCalls != 0 || strings.Contains(string(data), "postgres") || !strings.Contains(string(data), "kept: yes") || strings.Contains(errOut, "facts:") {
		t.Fatalf("calls %d log %q\n%s", fake.llmCalls, errOut, data)
	}
}

func TestKnownKeysAreCleanedBeforeLLM(t *testing.T) {
	fake, srv := newFakeServers(t, validSummary)
	isolateEnv(t, srv.URL, srv.URL)
	t.Setenv("XDG_DATA_HOME", filepath.Join(t.TempDir(), "data"))
	path, _ := memory.File("demo")
	os.MkdirAll(filepath.Dir(path), 0o700)
	doc := "## Facts\n- [fact] sk-ant-api03-XXXXXXXXXXXXXXXXXXXXXXXX: v\n- [fact] pre<private>x</private>fix: v\n- [fact] goodkey: v\n"
	os.WriteFile(path, []byte(doc), 0o600)
	runSummary(t, claudeTranscript(t, "hello there"))
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if b := fake.llmBody; !strings.Contains(b, "KNOWN KEYS: goodkey") || strings.Contains(b, "sk-ant") || strings.Contains(b, "private") || strings.Contains(b, "prefix") {
		t.Fatalf("llm body:\n%s", b)
	}
}

func TestExtractedFactsDoNotReplaceExplicitItems(t *testing.T) {
	reply := validSummary + "## Facts\n- [fact] k: garbled\n- [fact] old: new value\n"
	_, srv := newFakeServers(t, reply)
	isolateEnv(t, srv.URL, srv.URL)
	t.Setenv("XDG_DATA_HOME", filepath.Join(t.TempDir(), "data"))
	path, _ := memory.File("demo")
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte("## Facts\n- [fact] old: old value (since 2020-01-01)\n"), 0o600)
	errOut := runSummary(t, claudeTranscript(t, "remember: [fact] k: marker value"))
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "k: marker value") || strings.Contains(string(data), "garbled") || !strings.Contains(string(data), "old: new value") ||
		!strings.Contains(errOut, "facts: saved 0, replaced 1, kept 1 (explicit)") {
		t.Fatalf("log %q\n%s", errOut, data)
	}
}
