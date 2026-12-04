package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/store"
)

// initEnv isolates HOME, XDG dirs and config for init, with a fake engram that
// answers the doctor and project lookups. No config file exists yet.
func initEnv(t *testing.T) (*fakeServers, string) {
	fake, home, _ := initEnvURL(t)
	return fake, home
}

// initEnvURL is initEnv and also returns the fake server URL, for a config that points the LLM at it.
func initEnvURL(t *testing.T) (*fakeServers, string, string) {
	t.Helper()
	fake, srv := newFakeServers(t, validSummary)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("RECALLMEM_CONFIG", "")
	t.Setenv("RECALLMEM_STATE", "")
	t.Setenv("RECALLMEM_INNER", "")
	t.Setenv("ENGRAM_URL", srv.URL)
	return fake, home, srv.URL
}

// writeLLMConfig writes a config that sends the LLM calls to the fake server.
func writeLLMConfig(t *testing.T, home, llmURL, extra string) {
	t.Helper()
	cfgPath := filepath.Join(home, "config", "recallmem", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("[llm]\nbase_url = \""+llmURL+"/v1\"\nmodel = \"m\"\n"+extra), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runInit(t *testing.T, args ...string) (string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(append([]string{"init"}, args...), strings.NewReader(""), &out, &errOut)
	if code != 0 && code != 1 || strings.Contains(errOut.String(), "recallmem init:") {
		t.Logf("init stderr: %s", errOut.String())
	}
	return out.String(), code
}

func TestInitCreatesConfigAndInstallsHooks(t *testing.T) {
	_, home := initEnv(t)
	out, _ := runInit(t, "--agent", "codex", "--agent", "claude")
	cfgPath := filepath.Join(home, "config", "recallmem", "config.toml")
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("config not created: %v\n%s", err, out)
	}
	if string(data) != exampleConfig {
		t.Fatal("new config is not the defaults file")
	}
	if !strings.Contains(out, cfgPath) {
		t.Errorf("output does not print the config path:\n%s", out)
	}
	for _, p := range []string{filepath.Join(home, ".codex", "hooks.json"), filepath.Join(home, ".claude", "settings.json")} {
		doc := readFile(t, p)
		if !strings.Contains(string(doc), "checkpoint --agent") || !strings.Contains(string(doc), "summarize --agent") {
			t.Errorf("%s lacks the RecallMem hooks:\n%s", p, doc)
		}
	}
}

func TestInitLeavesExistingConfigByteIdentical(t *testing.T) {
	_, home := initEnv(t)
	cfgPath := filepath.Join(home, "config", "recallmem", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	mine := []byte("[llm]\nmodel = \"mine\"  # keep me\n")
	if err := os.WriteFile(cfgPath, mine, 0o600); err != nil {
		t.Fatal(err)
	}
	out, _ := runInit(t)
	after, err := os.ReadFile(cfgPath)
	if err != nil || !bytes.Equal(after, mine) {
		t.Fatalf("existing config changed: %q (%v)", after, err)
	}
	if !strings.Contains(out, "exists, left unchanged") {
		t.Errorf("output: %s", out)
	}
}

func TestInitDryRunWritesNothing(t *testing.T) {
	fake, home := initEnv(t)
	fake.recent = demoRows()
	out, _ := runInit(t, "--agent", "codex", "--seed", "3", "--dry-run")
	if _, err := os.Stat(filepath.Join(home, "config")); err == nil {
		t.Fatal("dry run created the config folder")
	}
	if _, err := os.Stat(filepath.Join(home, ".codex")); err == nil {
		t.Fatal("dry run created the codex hooks")
	}
	fake.mu.Lock()
	calls := fake.llmCalls
	fake.mu.Unlock()
	if calls != 0 {
		t.Fatalf("dry run called the LLM %d times", calls)
	}
	if !strings.Contains(out, "would create") || !strings.Contains(out, "would seed") {
		t.Errorf("dry run output does not describe the steps:\n%s", out)
	}
}

func TestInitSeedHonoursCount(t *testing.T) {
	fake, home, llm := initEnvURL(t)
	writeLLMConfig(t, home, llm, "")
	for i := 1; i <= 5; i++ {
		fake.recent = append(fake.recent, map[string]any{"type": store.SessionSummaryType, "title": "Session summary",
			"content": "## Goal\nGoal " + string(rune('0'+i)) + "\n"})
	}
	runInit(t, "--seed", "2")
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.briefBodies) != 1 {
		t.Fatalf("brief calls = %d, want 1", len(fake.briefBodies))
	}
	input := userContent(t, fake.briefBodies[0])
	if n := strings.Count(input, "--- session summary"); n != 2 {
		t.Fatalf("seed used %d summaries, want 2", n)
	}
	if !strings.Contains(input, "Goal 1") || !strings.Contains(input, "Goal 2") || strings.Contains(input, "Goal 3") {
		t.Fatalf("seed should take the newest two:\n%s", input)
	}
}

func TestSeedDropsOldestWhenOverBudget(t *testing.T) {
	fake, home, llm := initEnvURL(t)
	writeLLMConfig(t, home, llm, "max_input_tokens = 800\n")
	pad := strings.Repeat("x", 600)
	for i := 1; i <= 5; i++ {
		fake.recent = append(fake.recent, map[string]any{"type": store.SessionSummaryType, "title": "Session summary",
			"content": "## Goal\nGoal " + string(rune('0'+i)) + " " + pad + "\n"})
	}
	var out, errOut bytes.Buffer
	if code := Run([]string{"brief", "--seed", "--count", "5", "--cwd", "/work/demo"}, strings.NewReader(""), &out, &errOut); code != 0 {
		t.Fatalf("brief --seed = %d, stderr=%s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "brief seed used") {
		t.Errorf("log does not say how many summaries were used: %s", errOut.String())
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	input := userContent(t, fake.briefBodies[0])
	n := strings.Count(input, "--- session summary")
	if n < 1 || n >= 5 {
		t.Fatalf("summaries in input = %d, want some but not all", n)
	}
	if !strings.Contains(input, "Goal 1 ") || strings.Contains(input, "Goal 5 ") {
		t.Fatalf("the newest must stay and the oldest must go:\n%.200s", input)
	}
}
