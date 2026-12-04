package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedactNotedContext(t *testing.T) {
	var got []string
	text := "mail jane.doe@example.org today"
	out, hits := redactNoted(text, func(rule, before, after string) {
		got = append(got, rule+"|"+before+"|"+after)
	})
	if len(got) != 1 || got[0] != "email|mail | today" {
		t.Fatalf("notes = %q", got)
	}
	if out != "mail [REDACTED:email] today" || len(hits) != 1 {
		t.Fatalf("out=%q hits=%v", out, hits)
	}
}

// checkOutput runs redact-check and returns its stdout; it fails the test on a non-zero exit.
func checkOutput(t *testing.T, args ...string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	if code := run(append([]string{"redact-check"}, args...), strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("redact-check = %d, stderr=%s", code, errOut.String())
	}
	return out.String()
}

func TestRedactCheckFileNeverPrintsValues(t *testing.T) {
	const secret = "tok-check-9f8e7d6c5b4a"
	const email = "jane.doe@example.org"
	const token = "Tq8mV2zR9kL4pX7wN1bH6cY3sJ0dF5gA8eU2iOwx"
	t.Setenv("RECALLMEM_TEST_CHECK_TOKEN", secret)
	resetEnvSecrets()
	t.Cleanup(resetEnvSecrets)
	path := filepath.Join(t.TempDir(), "in.txt")
	text := "contact " + email + " with " + secret + " and value " + token + " here\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}

	out := checkOutput(t, "--file", path)
	for _, want := range []string{"per rule: email=1 entropy=1 env:RECALLMEM_TEST_CHECK_TOKEN=1", "<email>", "<entropy>", "<env:RECALLMEM_TEST_CHECK_TOKEN>"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	for _, leak := range []string{email, secret, token} {
		if strings.Contains(out, leak) {
			t.Errorf("output contains a matched value %q:\n%s", leak, out)
		}
	}
}

func TestRedactCheckSeedInput(t *testing.T) {
	fake, srv := newFakeServers(t, "")
	isolateEnv(t, srv.URL, srv.URL)
	fake.recent = []map[string]any{
		{"type": "session_summary", "content": "Goal: retry. Contact jane.doe@example.org."},
		{"type": "project_brief", "content": "## Overall goal\nClean brief."},
		{"type": "session_summary", "content": "Goal: clean retry."},
	}
	out := checkOutput(t, "--cwd", "/work/demo")
	if !strings.Contains(out, "brief seed input for demo") || !strings.Contains(out, "per rule: email=1") {
		t.Fatalf("output:\n%s", out)
	}
	if strings.Contains(out, "jane.doe") {
		t.Fatalf("output contains the matched email:\n%s", out)
	}

	fake.recent = []map[string]any{{"type": "session_summary", "content": "Goal: clean."}}
	if out := checkOutput(t, "--cwd", "/work/demo"); !strings.Contains(out, "hits: none") {
		t.Fatalf("clean input should report no hits:\n%s", out)
	}
}
