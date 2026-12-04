package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/agents"
	"github.com/jkapila/recallmem/internal/hooks"
	"github.com/jkapila/recallmem/internal/transcripts"
)

// ompConfig is a config.yml shaped like a real one: an existing extensions item, other keys, and no final newline.
const ompConfig = "modelRoles:\n  default: x\nextensions:\n  - /home/someone/.omp/agent/agentmemory\nupdate:\n  auto: false"

func writeOmpConfig(t *testing.T, home, body string) string {
	t.Helper()
	path := filepath.Join(home, ".omp", "agent", "config.yml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOmpInstallListsExtensionAndKeepsOtherItems(t *testing.T) {
	home := hooksHome(t)
	cfg := writeOmpConfig(t, home, ompConfig)
	ext := filepath.Join(home, ".omp", "agent", "recallmem", "index.ts")

	if out, _, code := runHooks(t, "install", "--agent", "omp"); code != 0 {
		t.Fatalf("install = %d:\n%s", code, out)
	}
	c := string(readFile(t, cfg))
	if !strings.Contains(c, "  - /home/someone/.omp/agent/agentmemory\n") || !strings.Contains(c, "  - "+filepath.Join(home, ".omp", "agent", "recallmem")+"\n") {
		t.Fatalf("config after install:\n%s", c)
	}
	if !strings.HasSuffix(c, "auto: false\n") || !strings.Contains(c, "update:\n  auto: false") {
		t.Fatalf("rest of config changed:\n%s", c)
	}
	if _, err := os.Stat(cfg + ".recallmem.bak"); err != nil {
		t.Fatalf("no backup: %v", err)
	}
	src := string(readFile(t, ext))
	if !strings.Contains(src, "RECALLMEM_EXTENSION") || strings.Contains(src, "__RECALLMEM_BIN__") {
		t.Fatalf("extension not written with the binary path")
	}
	exe, _ := hooks.HookExecutable()
	if !strings.Contains(src, exe) && !strings.Contains(src, strings.ReplaceAll(exe, `\`, `\\`)) {
		t.Fatalf("extension lacks the binary path %q", exe)
	}
}

func TestOmpInstallIsIdempotent(t *testing.T) {
	home := hooksHome(t)
	cfg := writeOmpConfig(t, home, ompConfig)
	runHooks(t, "install", "--agent", "omp")
	before := readFile(t, cfg)
	out, _, code := runHooks(t, "install", "--agent", "omp")
	if code != 0 || !strings.Contains(out, "already installed") {
		t.Fatalf("second install = %d:\n%s", code, out)
	}
	if !bytes.Equal(before, readFile(t, cfg)) {
		t.Fatal("second install changed config.yml")
	}
}

func TestOmpDryRunWritesNothing(t *testing.T) {
	home := hooksHome(t)
	cfg := writeOmpConfig(t, home, ompConfig)
	before := readFile(t, cfg)
	if _, _, code := runHooks(t, "install", "--agent", "omp", "--dry-run"); code != 0 {
		t.Fatal("dry run failed")
	}
	if _, err := os.Stat(filepath.Join(home, ".omp", "agent", "recallmem")); err == nil {
		t.Fatal("dry run wrote the extension")
	}
	if !bytes.Equal(before, readFile(t, cfg)) {
		t.Fatal("dry run changed config.yml")
	}
}

func TestOmpUninstallReversesInstall(t *testing.T) {
	home := hooksHome(t)
	cfg := writeOmpConfig(t, home, ompConfig)
	runHooks(t, "install", "--agent", "omp")
	if _, _, code := runHooks(t, "uninstall", "--agent", "omp"); code != 0 {
		t.Fatal("uninstall failed")
	}
	c := string(readFile(t, cfg))
	if strings.Contains(c, "recallmem") || !strings.Contains(c, "  - /home/someone/.omp/agent/agentmemory") {
		t.Fatalf("config after uninstall:\n%s", c)
	}
	if _, err := os.Stat(filepath.Join(home, ".omp", "agent", "recallmem", "index.ts")); err == nil {
		t.Fatal("extension file left behind")
	}
	out, _, _ := runHooks(t, "status", "--agent", "omp")
	if !strings.Contains(out, "not installed") || !strings.Contains(out, "not listed") {
		t.Fatalf("status:\n%s", out)
	}
}

// An unexpected extensions structure is refused, and nothing is written.
func TestOmpRefusesUnexpectedStructure(t *testing.T) {
	for name, body := range map[string]string{
		"flow list":  "extensions: []\nupdate: x\n",
		"two keys":   "extensions:\n  - /a\nextensions:\n  - /b\n",
		"bad indent": "extensions:\n    - /a\n",
	} {
		home := hooksHome(t)
		cfg := writeOmpConfig(t, home, body)
		_, errOut, code := runHooks(t, "install", "--agent", "omp")
		if code == 0 || !strings.Contains(errOut, "nothing changed") {
			t.Fatalf("%s: install = %d, stderr %q", name, code, errOut)
		}
		if string(readFile(t, cfg)) != body {
			t.Fatalf("%s: config changed", name)
		}
		if _, err := os.Stat(filepath.Join(home, ".omp", "agent", "recallmem")); err == nil {
			t.Fatalf("%s: extension written despite refusal", name)
		}
	}
}

func TestPiInstallAndUninstallSingleFile(t *testing.T) {
	home := hooksHome(t)
	file := filepath.Join(home, ".pi", "agent", "extensions", "recallmem.ts")
	if _, _, code := runHooks(t, "install", "--agent", "pi"); code != 0 {
		t.Fatal("pi install failed")
	}
	if !strings.Contains(string(readFile(t, file)), "const AGENT = \"pi\"") {
		t.Fatal("pi extension lacks its agent name")
	}
	if _, _, code := runHooks(t, "uninstall", "--agent", "pi"); code != 0 {
		t.Fatal("pi uninstall failed")
	}
	if _, err := os.Stat(file); err == nil {
		t.Fatal("pi extension left behind")
	}
}

func TestPiRefusesForeignFile(t *testing.T) {
	home := hooksHome(t)
	file := filepath.Join(home, ".pi", "agent", "extensions", "recallmem.ts")
	os.MkdirAll(filepath.Dir(file), 0o700)
	os.WriteFile(file, []byte("export default () => {}\n"), 0o600)
	if _, _, code := runHooks(t, "install", "--agent", "pi"); code == 0 {
		t.Fatal("install overwrote a file that is not RecallMem's")
	}
	if string(readFile(t, file)) != "export default () => {}\n" {
		t.Fatal("foreign file changed")
	}
}

func TestParsePiSessionKeepsUserAndAssistantText(t *testing.T) {
	src := strings.Join([]string{
		`{"type":"session","id":"x","cwd":"/w"}`,
		`{"type":"message","id":"1","message":{"role":"user","content":[{"type":"text","text":"add a flag"}]}}`,
		`{"type":"message","id":"2","message":{"role":"assistant","content":[{"type":"thinking","thinking":"hidden"},{"type":"toolCall","name":"read"},{"type":"text","text":"Added the flag."}]}}`,
		`{"type":"message","id":"3","message":{"role":"toolResult","content":[{"type":"text","text":"tool output"}]}}`,
		`{"type":"custom_message","customType":"recallmem","content":"injected memory"}`,
	}, "\n")
	turns, err := transcripts.ParseTranscript(agents.AgentPi, strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 2 || turns[0] != (transcripts.Turn{Role: "user", Text: "add a flag"}) || turns[1] != (transcripts.Turn{Role: "assistant", Text: "Added the flag."}) {
		t.Fatalf("turns = %+v", turns)
	}
}

func TestPiSessionPathFindsFileByID(t *testing.T) {
	home := hooksHome(t)
	dir := filepath.Join(home, ".omp", "agent", "sessions", "-w-demo")
	os.MkdirAll(dir, 0o700)
	want := filepath.Join(dir, "2026-12-04T10-00-00_abc123.jsonl")
	os.WriteFile(want, []byte("{}\n"), 0o600)
	got, err := transcripts.PiSessionPath(agents.AgentOMP, "abc123")
	if err != nil || got != want {
		t.Fatalf("path = %q, %v", got, err)
	}
}

func TestEditOmpConfigRemovesEmptiedKey(t *testing.T) {
	entry := "/x/recallmem"
	added, changed, err := hooks.EditOmpConfig("update:\n  auto: false\n", entry, true)
	if err != nil || !changed {
		t.Fatalf("add: %v %v", changed, err)
	}
	removed, changed, err := hooks.EditOmpConfig(added, entry, false)
	if err != nil || !changed || removed != "update:\n  auto: false\n" {
		t.Fatalf("remove gave %q (%v, %v)", removed, changed, err)
	}
}
