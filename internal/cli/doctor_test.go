package cli

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// runDoctor runs `recallmem doctor` and returns its exit code and all output.
func runDoctor(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(append([]string{"doctor"}, args...), strings.NewReader(""), &out, &errOut)
	return code, out.String() + errOut.String()
}

// writeHooks installs the example hook files from hooks/ into the isolated HOME.
func writeHooks(t *testing.T) {
	t.Helper()
	home := os.Getenv("HOME")
	for src, dst := range map[string]string{
		"../../hooks/claude.json": filepath.Join(home, ".claude", "settings.json"),
		"../../hooks/codex.json":  filepath.Join(home, ".codex", "hooks.json"),
	} {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDoctorAllGood(t *testing.T) {
	fake, srv := newFakeServers(t, "OK")
	isolateEnv(t, srv.URL, srv.URL)
	writeHooks(t)

	code, out := runDoctor(t, "--cwd", "/work/demo")
	if code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, out)
	}
	for _, want := range []string{"✓ config", "✓ engram", "✓ project: demo", "✓ api key", "✓ router", "✓ privacy", "✓ hooks claude", "✓ hooks codex"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "✗") {
		t.Errorf("unexpected failure:\n%s", out)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.llmCalls != 1 {
		t.Errorf("router made %d LLM requests, want 1", fake.llmCalls)
	}
}

func TestDoctorLLMUnauthorized(t *testing.T) {
	fake, srv := newFakeServers(t, "OK")
	fake.llmStatus = http.StatusUnauthorized
	isolateEnv(t, srv.URL, srv.URL)

	code, out := runDoctor(t, "--cwd", "/work/demo")
	if code != 1 {
		t.Fatalf("exit %d, want 1:\n%s", code, out)
	}
	if !strings.Contains(out, "✗ router") || !strings.Contains(out, "401") {
		t.Fatalf("router failure should name the 401:\n%s", out)
	}
}

func TestDoctorEngramDown(t *testing.T) {
	_, srv := newFakeServers(t, "OK")
	isolateEnv(t, srv.URL, closedURL(t))

	code, out := runDoctor(t, "--cwd", "/work/demo")
	if code != 1 {
		t.Fatalf("exit %d, want 1:\n%s", code, out)
	}
	if !strings.Contains(out, "✗ engram") {
		t.Fatalf("output lacks the engram failure:\n%s", out)
	}
}

func TestDoctorRemoteUnlistedProject(t *testing.T) {
	fake, srv := newFakeServers(t, "OK")
	old := http.DefaultClient.Transport
	http.DefaultClient.Transport = remoteTransport{target: srv.URL}
	t.Cleanup(func() { http.DefaultClient.Transport = old })
	isolateEnv(t, remoteHost, srv.URL)

	code, out := runDoctor(t, "--cwd", "/work/demo", "--no-llm")
	if code != 1 {
		t.Fatalf("exit %d, want 1:\n%s", code, out)
	}
	if !strings.Contains(out, "✗ privacy") || !strings.Contains(out, "summaries for this project will be skipped") {
		t.Fatalf("output lacks the privacy failure:\n%s", out)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.llmCalls != 0 {
		t.Errorf("--no-llm still made %d LLM requests", fake.llmCalls)
	}
}

func TestDoctorNoLLMMakesNoRequest(t *testing.T) {
	fake, srv := newFakeServers(t, "OK")
	isolateEnv(t, srv.URL, srv.URL)

	code, out := runDoctor(t, "--cwd", "/work/demo", "--no-llm")
	if code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, out)
	}
	if !strings.Contains(out, "router: skipped (--no-llm)") {
		t.Errorf("output lacks the skip line:\n%s", out)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.llmCalls != 0 {
		t.Fatalf("--no-llm made %d LLM requests", fake.llmCalls)
	}
}

// The key must never appear in output, whether it comes from the env or from the config file.
func TestDoctorNeverPrintsKey(t *testing.T) {
	const canary = "sk-doctor-canary-7f3a9c"
	t.Run("env", func(t *testing.T) {
		_, srv := newFakeServers(t, "OK")
		isolateEnv(t, srv.URL, srv.URL)
		t.Setenv("RECALLMEM_TEST_KEY", canary)
		code, out := runDoctor(t, "--cwd", "/work/demo")
		if code != 0 || strings.Contains(out, canary) {
			t.Fatalf("exit %d, key in output %v:\n%s", code, strings.Contains(out, canary), out)
		}
	})
	t.Run("config file, readable by others", func(t *testing.T) {
		_, srv := newFakeServers(t, "OK")
		isolateEnv(t, srv.URL, srv.URL)
		t.Setenv("RECALLMEM_TEST_KEY", "")
		appendConfig(t, "api_key = \""+canary+"\"\n")
		path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "recallmem", "config.toml")
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		code, out := runDoctor(t, "--cwd", "/work/demo")
		if strings.Contains(out, canary) {
			t.Fatalf("key printed:\n%s", out)
		}
		if code != 0 || !strings.Contains(out, "! api key") || !strings.Contains(out, "chmod 600") {
			t.Fatalf("exit %d, want a chmod warning and exit 0:\n%s", code, out)
		}
	})
}

func TestDoctorReportsConfigParseError(t *testing.T) {
	_, srv := newFakeServers(t, "OK")
	isolateEnv(t, srv.URL, srv.URL)
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "recallmem", "config.toml")
	if err := os.WriteFile(path, []byte("[llm]\nbase_url = \"x\"\nmodel\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := runDoctor(t, "--cwd", "/work/demo", "--no-llm")
	if code != 1 || !strings.Contains(out, "✗ config") || !strings.Contains(out, "line 3") {
		t.Fatalf("exit %d, want a config failure naming line 3:\n%s", code, out)
	}
}

func TestDoctorFailsOnEmptyReply(t *testing.T) {
	_, srv := newFakeServers(t, "")
	isolateEnv(t, srv.URL, srv.URL)

	code, out := runDoctor(t, "--cwd", "/work/demo")
	if code != 1 {
		t.Fatalf("exit %d, want 1:\n%s", code, out)
	}
	if !strings.Contains(out, "✗ router: model test-model, HTTP 200 but empty reply (finish_reason=stop)") {
		t.Fatalf("empty 200 reply should fail the router check:\n%s", out)
	}
}

func TestDoctorFlagsInjectFailure(t *testing.T) {
	fake, srv := newFakeServers(t, "OK")
	fake.recentDown = true
	isolateEnv(t, srv.URL, srv.URL)
	writeHooks(t)

	code, out := runDoctor(t, "--no-llm", "--cwd", "/work/other")
	if code == 0 || !strings.Contains(out, "✗ inject: prints nothing for /work/other") {
		t.Fatalf("exit %d, want an inject failure line:\n%s", code, out)
	}
}
