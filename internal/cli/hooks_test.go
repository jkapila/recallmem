package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/hooks"
)

// hooksHome points HOME (and USERPROFILE, for Windows) at a temp dir and returns it.
func hooksHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("RECALLMEM_INNER", "")
	return dir
}

func runHooks(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(append([]string{"hooks"}, args...), strings.NewReader(""), &out, &errOut)
	return out.String(), errOut.String(), code
}

func decodeDoc(t *testing.T, data []byte) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, data)
	}
	return m
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// entriesOf returns the hook entries (objects) of one event, flattened across groups.
func entriesOf(t *testing.T, doc map[string]any, event string) []map[string]any {
	t.Helper()
	hooks, _ := doc["hooks"].(map[string]any)
	groups, _ := hooks[event].([]any)
	var out []map[string]any
	for _, g := range groups {
		gm := g.(map[string]any)
		for _, e := range gm["hooks"].([]any) {
			out = append(out, e.(map[string]any))
		}
	}
	return out
}

func TestHooksInstallIntoMissingFile(t *testing.T) {
	home := hooksHome(t)
	exe, _ := hooks.HookExecutable()
	exe, _ = filepath.Abs(exe)

	out, errOut, code := runHooks(t, "install", "--agent", "claude")
	if code != 0 {
		t.Fatalf("install = %d, stderr=%s", code, errOut)
	}
	path := filepath.Join(home, ".claude", "settings.json")
	doc := decodeDoc(t, readFile(t, path))
	if len(doc) != 1 || doc["hooks"] == nil {
		t.Fatalf("file should hold only hooks, got %v", doc)
	}
	start := doc["hooks"].(map[string]any)["SessionStart"].([]any)
	if len(start) != 1 || start[0].(map[string]any)["matcher"] != "startup|resume|clear|compact" {
		t.Fatalf("SessionStart = %v", start)
	}
	in := entriesOf(t, doc, "SessionStart")[0]
	if in["command"] != exe+" inject --agent claude" || in["timeout"] != json.Number("10") || in["type"] != "command" {
		t.Fatalf("inject entry = %v", in)
	}
	end := doc["hooks"].(map[string]any)["SessionEnd"].([]any)
	if _, has := end[0].(map[string]any)["matcher"]; has {
		t.Fatalf("SessionEnd group should have no matcher: %v", end[0])
	}
	se := entriesOf(t, doc, "SessionEnd")[0]
	if se["command"] != exe+" summarize --agent claude" || se["timeout"] != json.Number("5") {
		t.Fatalf("summarize entry = %v", se)
	}
	if !strings.Contains(out, "SessionStart (inject): installed") || !strings.Contains(out, "Stop (checkpoint): installed") || !strings.Contains(out, "SessionEnd (summarize): installed") {
		t.Fatalf("stdout:\n%s", out)
	}
	if strings.Contains(out, "trust") {
		t.Fatal("claude install should not print the codex trust hint")
	}
}

func TestHooksCodexInstallPrintsTrustHint(t *testing.T) {
	home := hooksHome(t)
	out, errOut, code := runHooks(t, "install", "--agent", "codex")
	if code != 0 {
		t.Fatalf("install = %d, stderr=%s", code, errOut)
	}
	doc := decodeDoc(t, readFile(t, filepath.Join(home, ".codex", "hooks.json")))
	if g := doc["hooks"].(map[string]any)["SessionStart"].([]any)[0].(map[string]any); g["matcher"] != "startup|resume|clear" {
		t.Fatalf("codex matcher = %v", g["matcher"])
	}
	for _, want := range []string{hooks.CodexTrustLine, hooks.CodexConfigLine} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q", want)
		}
	}
}

func TestHooksKeepOtherEntriesOnRoundTrip(t *testing.T) {
	home := hooksHome(t)
	path := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	original := `{
  "model": "opus",
  "env": {"TIMEOUT": 1000, "NOTE": "a && b"},
  "hooks": {
    "SessionStart": [
      {"hooks": [{"type": "command", "command": "node other.js", "timeout": 30}]}
    ],
    "PreToolUse": [
      {"matcher": "Edit|Write", "hooks": [{"type": "command", "command": "node guard.js"}]}
    ]
  }
}
`
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	before := decodeDoc(t, []byte(original))

	if _, errOut, code := runHooks(t, "install", "--agent", "claude"); code != 0 {
		t.Fatalf("install = %d, stderr=%s", code, errOut)
	}
	after := decodeDoc(t, readFile(t, path))
	if after["model"] != "opus" || !reflect.DeepEqual(after["env"], before["env"]) {
		t.Fatalf("other keys changed: %v", after)
	}
	if got := entriesOf(t, after, "SessionStart"); len(got) != 2 || got[0]["command"] != "node other.js" {
		t.Fatalf("SessionStart entries after install = %v", got)
	}
	if !reflect.DeepEqual(after["hooks"].(map[string]any)["PreToolUse"], before["hooks"].(map[string]any)["PreToolUse"]) {
		t.Fatal("PreToolUse changed on install")
	}

	if _, errOut, code := runHooks(t, "uninstall", "--agent", "claude"); code != 0 {
		t.Fatalf("uninstall = %d, stderr=%s", code, errOut)
	}
	if got := decodeDoc(t, readFile(t, path)); !reflect.DeepEqual(got, before) {
		t.Fatalf("uninstall did not restore the file:\n got %v\nwant %v", got, before)
	}
}

func TestHooksKeepOtherHooksInSameGroup(t *testing.T) {
	home := hooksHome(t)
	path := filepath.Join(home, ".codex", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	// A user who merged RecallMem by hand next to their own hook in one group.
	src := `{"hooks":{"SessionStart":[{"matcher":"startup","hooks":[{"type":"command","command":"other-tool"},{"type":"command","command":"/x/recallmem inject --agent codex","timeout":10}]}]}}`
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, errOut, code := runHooks(t, "uninstall", "--agent", "codex"); code != 0 {
		t.Fatalf("uninstall = %d, stderr=%s", code, errOut)
	}
	doc := decodeDoc(t, readFile(t, path))
	start := doc["hooks"].(map[string]any)["SessionStart"].([]any)
	group := start[0].(map[string]any)
	if len(start) != 1 || group["matcher"] != "startup" || len(group["hooks"].([]any)) != 1 {
		t.Fatalf("SessionStart after uninstall = %v", start)
	}
	if entriesOf(t, doc, "SessionStart")[0]["command"] != "other-tool" {
		t.Fatalf("other hook removed: %v", doc)
	}
}

func TestHooksInstallTwiceAddsNothing(t *testing.T) {
	home := hooksHome(t)
	path := filepath.Join(home, ".claude", "settings.json")
	if _, _, code := runHooks(t, "install", "--agent", "claude"); code != 0 {
		t.Fatal("first install failed")
	}
	first := readFile(t, path)
	out, _, code := runHooks(t, "install", "--agent", "claude")
	if code != 0 {
		t.Fatal("second install failed")
	}
	if !bytes.Equal(first, readFile(t, path)) {
		t.Fatal("second install changed the file")
	}
	if !strings.Contains(out, "already installed") {
		t.Fatalf("stdout = %q", out)
	}
	doc := decodeDoc(t, first)
	if n := len(entriesOf(t, doc, "SessionStart")) + len(entriesOf(t, doc, "SessionEnd")); n != 2 {
		t.Fatalf("entries = %d, want 2", n)
	}
}

func TestHooksStaleCommandPathIsUpdatedNotDuplicated(t *testing.T) {
	home := hooksHome(t)
	path := filepath.Join(home, ".codex", "hooks.json")
	old := hooks.HookExecutable
	t.Cleanup(func() { hooks.HookExecutable = old })

	hooks.HookExecutable = func() (string, error) { return "/opt/Old/recallmem", nil }
	if _, _, code := runHooks(t, "install", "--agent", "codex"); code != 0 {
		t.Fatal("install with old path failed")
	}
	// A path with a space is quoted, and the entry is still recognized.
	hooks.HookExecutable = func() (string, error) { return "/opt/New Dir/recallmem", nil }
	if _, _, code := runHooks(t, "install", "--agent", "codex"); code != 0 {
		t.Fatal("install with new path failed")
	}
	doc := decodeDoc(t, readFile(t, path))
	in := entriesOf(t, doc, "SessionStart")
	if len(in) != 1 || in[0]["command"] != `"/opt/New Dir/recallmem" inject --agent codex` {
		t.Fatalf("SessionStart entries = %v", in)
	}
	if n := len(entriesOf(t, doc, "SessionEnd")); n != 1 {
		t.Fatalf("SessionEnd entries = %d, want 1", n)
	}
}

func TestHooksUninstallCleansEmptyKeys(t *testing.T) {
	home := hooksHome(t)
	path := filepath.Join(home, ".codex", "hooks.json")
	if _, _, code := runHooks(t, "install", "--agent", "codex"); code != 0 {
		t.Fatal("install failed")
	}
	out, errOut, code := runHooks(t, "uninstall", "--agent", "codex")
	if code != 0 {
		t.Fatalf("uninstall = %d, stderr=%s", code, errOut)
	}
	if got := strings.TrimSpace(string(readFile(t, path))); got != "{}" {
		t.Fatalf("file after uninstall = %q, want {}", got)
	}
	if !strings.Contains(out, "removed RecallMem hooks") {
		t.Fatalf("stdout = %q", out)
	}
	out, _, _ = runHooks(t, "uninstall", "--agent", "codex")
	if !strings.Contains(out, "nothing changed") {
		t.Fatalf("second uninstall stdout = %q", out)
	}
}

func TestHooksRefuseInvalidJSON(t *testing.T) {
	for _, src := range []string{"{not json", "[]", "null", `{"a":1} {"b":2}`} {
		t.Run(src, func(t *testing.T) {
			home := hooksHome(t)
			path := filepath.Join(home, ".claude", "settings.json")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}
			_, errOut, code := runHooks(t, "install", "--agent", "claude")
			if code == 0 || !strings.Contains(errOut, "nothing changed") {
				t.Fatalf("install = %d, stderr=%q", code, errOut)
			}
			if string(readFile(t, path)) != src {
				t.Fatal("refused file was changed")
			}
			if _, err := os.Stat(path + ".recallmem.bak"); err == nil {
				t.Fatal("backup written for a refused file")
			}
		})
	}
}

func TestHooksRefuseWrongTypes(t *testing.T) {
	home := hooksHome(t)
	path := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	src := `{"hooks": {"SessionStart": "nope"}}`
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, code := runHooks(t, "install", "--agent", "claude"); code == 0 {
		t.Fatal("a non-array event should be refused")
	}
	if string(readFile(t, path)) != src {
		t.Fatal("file changed")
	}
}

func TestHooksDryRunWritesNothing(t *testing.T) {
	home := hooksHome(t)
	out, _, code := runHooks(t, "install", "--agent", "codex", "--dry-run")
	if code != 0 {
		t.Fatalf("dry-run = %d", code)
	}
	if !strings.Contains(out, `"SessionEnd"`) || !strings.Contains(out, "inject --agent codex") {
		t.Fatalf("dry-run stdout lacks the JSON:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex")); err == nil {
		t.Fatal("dry-run created the directory")
	}

	path := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	src := `{"model":"x"}`
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, code := runHooks(t, "install", "--agent", "claude", "--dry-run"); code != 0 {
		t.Fatal("dry-run failed")
	}
	if string(readFile(t, path)) != src {
		t.Fatal("dry-run changed the file")
	}
	if _, err := os.Stat(path + ".recallmem.bak"); err == nil {
		t.Fatal("dry-run wrote a backup")
	}
}

func TestHooksBackupIsTheLatestOriginal(t *testing.T) {
	home := hooksHome(t)
	path := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	orig := `{"model":"first"}`
	if err := os.WriteFile(path, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, code := runHooks(t, "install", "--agent", "claude"); code != 0 {
		t.Fatal("install failed")
	}
	if string(readFile(t, path+".recallmem.bak")) != orig {
		t.Fatal("backup does not hold the original file")
	}
	installed := readFile(t, path)
	if _, _, code := runHooks(t, "uninstall", "--agent", "claude"); code != 0 {
		t.Fatal("uninstall failed")
	}
	if string(readFile(t, path+".recallmem.bak")) != string(installed) {
		t.Fatal("the backup was not replaced by the latest pre-write copy")
	}
	if matches, _ := filepath.Glob(path + ".tmp-*"); len(matches) != 0 {
		t.Fatalf("temp files left behind: %v", matches)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o644 {
		t.Fatalf("mode after write = %v, %v (want 0644 kept)", fi.Mode().Perm(), err)
	}
}

func TestHooksStatus(t *testing.T) {
	hooksHome(t)
	out, _, code := runHooks(t, "status", "--agent", "claude")
	if code != 0 || !strings.Contains(out, "(file does not exist)") || strings.Count(out, "not installed") != 5 {
		t.Fatalf("status before install = %d:\n%s", code, out)
	}
	if _, _, code := runHooks(t, "install", "--agent", "claude"); code != 0 {
		t.Fatal("install failed")
	}
	out, _, _ = runHooks(t, "status", "--agent", "claude")
	if strings.Count(out, ": installed") != 5 || strings.Contains(out, "not installed") {
		t.Fatalf("status after install:\n%s", out)
	}
}

func TestHooksBadUsage(t *testing.T) {
	hooksHome(t)
	for _, args := range [][]string{{}, {"enable", "--agent", "claude"}, {"install"}, {"install", "--agent", "cursor"}} {
		if _, _, code := runHooks(t, args...); code != 2 {
			t.Errorf("hooks %v = %d, want 2", args, code)
		}
	}
}

func TestIsRecallMemCmdAcceptsQuotedPath(t *testing.T) {
	for cmd, want := range map[string]bool{
		`"/opt/New Dir/recallmem" inject --agent codex`:         true,
		`/home/u/.local/bin/recallmem summarize --agent claude`: true,
		`/usr/bin/other inject --agent codex`:                   false,
	} {
		if got := hooks.IsRecallMemCmd(cmd, "inject") || hooks.IsRecallMemCmd(cmd, "summarize"); got != want {
			t.Errorf("isRecallMemCmd(%q) = %v, want %v", cmd, got, want)
		}
	}
}

func TestHooksInstallRegistersPreCompactOnce(t *testing.T) {
	for _, agent := range []string{"claude", "codex"} {
		t.Run(agent, func(t *testing.T) {
			home := hooksHome(t)
			path := filepath.Join(home, ".claude", "settings.json")
			if agent == "codex" {
				path = filepath.Join(home, ".codex", "hooks.json")
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			other := `{"type":"command","command":"node save-before-compact.js"}`
			if err := os.WriteFile(path, []byte(`{"hooks":{"PreCompact":[{"matcher":"manual","hooks":[`+other+`]}]}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if _, errOut, code := runHooks(t, "install", "--agent", agent); code != 0 {
					t.Fatalf("install = %d, stderr=%s", code, errOut)
				}
			}
			got := entriesOf(t, decodeDoc(t, readFile(t, path)), "PreCompact")
			if len(got) != 2 || got[0]["command"] != "node save-before-compact.js" {
				t.Fatalf("PreCompact entries = %v", got)
			}
			if c, _ := got[1]["command"].(string); !strings.HasSuffix(c, " checkpoint --agent "+agent) || got[1]["timeout"] != json.Number("5") {
				t.Fatalf("PreCompact entry = %v", got[1])
			}
			out, _, _ := runHooks(t, "status", "--agent", agent)
			if !strings.Contains(out, "PreCompact (checkpoint): installed") {
				t.Fatalf("status:\n%s", out)
			}
		})
	}
}
