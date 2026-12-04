package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/agents"
	"github.com/jkapila/recallmem/internal/hooks"
)

// stopCommands returns the Stop hook commands in the agent's hooks file.
func stopCommands(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	doc := decodeDoc(t, data)
	hooks, _ := doc["hooks"].(map[string]any)
	groups, _ := hooks["Stop"].([]any)
	var cmds []string
	for _, g := range groups {
		entries, _ := g.(map[string]any)["hooks"].([]any)
		for _, e := range entries {
			c, _ := e.(map[string]any)["command"].(string)
			cmds = append(cmds, c)
		}
	}
	return cmds
}

func countContaining(cmds []string, sub string) int {
	n := 0
	for _, c := range cmds {
		if strings.Contains(c, sub) {
			n++
		}
	}
	return n
}

func TestHooksStopCheckpointInstallIdempotentUninstall(t *testing.T) {
	hooksHome(t)
	for _, agent := range []string{"claude", "codex"} {
		path, err := hooks.HookFile(agent)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, code := runHooks(t, "install", "--agent", agent); code != 0 {
			t.Fatalf("%s install failed", agent)
		}
		cmds := stopCommands(t, path)
		if countContaining(cmds, " checkpoint --agent "+agent) != 1 {
			t.Fatalf("%s: Stop checkpoint entries = %v", agent, cmds)
		}
		if out, _, _ := runHooks(t, "install", "--agent", agent); !strings.Contains(out, "already installed") {
			t.Fatalf("%s: second install changed something: %s", agent, out)
		}
		if n := countContaining(stopCommands(t, path), "checkpoint"); n != 1 {
			t.Fatalf("%s: checkpoint entries after second install = %d", agent, n)
		}
		if out, _, _ := runHooks(t, "uninstall", "--agent", agent); !strings.Contains(out, "removed") {
			t.Fatalf("%s uninstall: %s", agent, out)
		}
		if n := countContaining(stopCommands(t, path), "checkpoint"); n != 0 {
			t.Fatalf("%s: checkpoint entry left after uninstall", agent)
		}
	}
}

func TestHooksStopKeepsOtherStopHooks(t *testing.T) {
	hooksHome(t)
	path, err := hooks.HookFile(agents.AgentClaude)
	if err != nil {
		t.Fatal(err)
	}
	other := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"/opt/plannotator/bin/plannotator stop","timeout":30}]}]}}`
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(other), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, code := runHooks(t, "install", "--agent", "claude"); code != 0 {
		t.Fatal("install failed")
	}
	cmds := stopCommands(t, path)
	if countContaining(cmds, "plannotator stop") != 1 || countContaining(cmds, " checkpoint --agent claude") != 1 {
		t.Fatalf("Stop commands after install = %v", cmds)
	}
	if _, _, code := runHooks(t, "uninstall", "--agent", "claude"); code != 0 {
		t.Fatal("uninstall failed")
	}
	cmds = stopCommands(t, path)
	if len(cmds) != 1 || !strings.Contains(cmds[0], "plannotator stop") {
		t.Fatalf("Stop commands after uninstall = %v, want only plannotator", cmds)
	}
}
