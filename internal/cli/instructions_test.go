package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkapila/recallmem"
)

func runInstructions(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(append([]string{"instructions"}, args...), strings.NewReader(""), &out, &errOut)
	return out.String(), errOut.String(), code
}

func writeTestFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o640); err != nil {
		t.Fatal(err)
	}
}

// A synthetic GEMINI.md with other tools' managed blocks; they must stay byte-for-byte.
const geminiFixture = "<!-- BEGIN ENGRAM MEMORY PROTOCOL — managed by engram setup -->\n## Engram\n- save things\n<!-- END ENGRAM MEMORY PROTOCOL -->\n\n# Mine\r\n" +
	"<!-- agentmemory:start -->\n## Agent memory (agentmemory)\nTools: `memory_recall`.\n<!-- agentmemory:end -->\n"

func TestInstructionsInstallKeepsOtherBlocksAndUninstallRestores(t *testing.T) {
	_, home := initEnv(t)
	gem := filepath.Join(home, ".gemini", "GEMINI.md")
	writeTestFile(t, gem, geminiFixture)
	if err := os.MkdirAll(filepath.Join(home, ".gemini", "antigravity"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := runInstructions(t, "install", "--agent", "antigravity")
	if code != 0 {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
	got := string(readFile(t, gem))
	if !strings.HasPrefix(got, geminiFixture) || !strings.HasSuffix(got, strings.ReplaceAll(recallmem.InstructionsBlock, "\n", "\r\n")) {
		t.Fatalf("GEMINI.md other blocks not preserved:\n%s", got)
	}
	if fi, _ := os.Stat(gem); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode changed to %v", fi.Mode().Perm())
	}
	if b := readFile(t, gem+".recallmem.bak"); string(b) != geminiFixture {
		t.Error("backup is not the original")
	}
	skillDir := filepath.Join(home, ".gemini", "antigravity", "skills")
	if _, err := os.Stat(skillDir); err == nil {
		t.Fatal("install created a skills folder")
	}
	// Idempotent: no write, so the backup is not touched.
	os.Remove(gem + ".recallmem.bak")
	if out, _, _ := runInstructions(t, "install", "--agent", "antigravity"); !strings.Contains(out, "already current") {
		t.Errorf("second install: %s", out)
	}
	if _, err := os.Stat(gem + ".recallmem.bak"); err == nil {
		t.Error("second install wrote a backup")
	}
	if _, _, code := runInstructions(t, "uninstall", "--agent", "antigravity"); code != 0 {
		t.Fatal("uninstall failed")
	}
	if got := string(readFile(t, gem)); got != geminiFixture {
		t.Errorf("uninstall did not restore the original:\n%q", got)
	}
}

func TestInstructionsRefusesMalformedMarkers(t *testing.T) {
	_, home := initEnv(t)
	md := filepath.Join(home, ".claude", "CLAUDE.md")
	bad := "# Mine\n<!-- recallmem:begin v1 -->\nhalf a block\n"
	writeTestFile(t, md, bad)
	_, errOut, code := runInstructions(t, "install", "--agent", "claude")
	if code == 0 || !strings.Contains(errOut, "malformed") {
		t.Fatalf("exit %d, stderr %s", code, errOut)
	}
	if string(readFile(t, md)) != bad {
		t.Error("malformed file was changed")
	}
}

func TestInstructionsLeavesForeignSkills(t *testing.T) {
	_, home := initEnv(t)
	// A foreign SKILL.md in ~/.agents/skills, and ~/.claude/skills/recallmem as a symlink into it.
	foreign := filepath.Join(home, ".agents", "skills", "recallmem", "SKILL.md")
	writeTestFile(t, foreign, "---\nname: recallmem\n---\nmine\n")
	if err := os.MkdirAll(filepath.Join(home, ".claude", "skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(foreign), filepath.Join(home, ".claude", "skills", "recallmem")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	for _, a := range []string{"claude", "codex"} {
		out, errOut, code := runInstructions(t, "install", "--agent", a)
		if code != 0 {
			t.Errorf("%s: exit %d, out %s%s", a, code, out, errOut)
		}
		if out, _, _ := runInstructions(t, "uninstall", "--agent", a); !strings.Contains(out, "left alone") {
			t.Errorf("%s uninstall: %s", a, out)
		}
	}
	if string(readFile(t, foreign)) != "---\nname: recallmem\n---\nmine\n" {
		t.Error("foreign skill overwritten")
	}
	if fi, err := os.Lstat(filepath.Join(home, ".claude", "skills", "recallmem")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Error("symlink replaced")
	}
	if out, _, _ := runInstructions(t, "status", "--agent", "claude"); !strings.Contains(out, "installed (skills CLI)") {
		t.Errorf("status: %s", out)
	}
}

func TestInstructionsOtherNameIsNotOurSkill(t *testing.T) {
	_, home := initEnv(t)
	const body = "---\nname: other\n---\nmine\n"
	foreign := filepath.Join(home, ".claude", "skills", "recallmem", "SKILL.md")
	writeTestFile(t, foreign, body)
	if out, _, _ := runInstructions(t, "status", "--agent", "claude"); !strings.Contains(out, "skill: missing (npx skills add jkapila/recallmem -g -s recallmem -a claude-code)") {
		t.Errorf("status: %s", out)
	}
	for _, a := range []string{"install", "uninstall"} {
		if _, _, code := runInstructions(t, a, "--agent", "claude"); code != 0 {
			t.Errorf("%s exit %d", a, code)
		}
	}
	if string(readFile(t, foreign)) != body {
		t.Error("foreign skill overwritten")
	}
}

func TestInstructionsUninstallRemovesOldManagedCopy(t *testing.T) {
	_, home := initEnv(t)
	old := filepath.Join(home, ".claude", "skills", "recallmem", "SKILL.md")
	writeTestFile(t, old, "---\nname: recallmem\n---\n<!-- managed by recallmem; recallmem instructions uninstall removes it -->\nbody\n")
	if out, _, _ := runInstructions(t, "status", "--agent", "claude"); !strings.Contains(out, "old RecallMem copy") {
		t.Errorf("status: %s", out)
	}
	if out, _, code := runInstructions(t, "uninstall", "--agent", "claude"); code != 0 || !strings.Contains(out, "removed skill") {
		t.Fatalf("exit %d: %s", code, out)
	}
	if _, err := os.Stat(filepath.Dir(old)); err == nil {
		t.Error("old copy left behind")
	}
}

func TestInstructionsStatusFromLockFileAndHints(t *testing.T) {
	_, home := initEnv(t)
	for a, id := range map[string]string{"claude": "claude-code", "codex": "codex", "antigravity": "antigravity", "pi": "pi"} {
		out, _, _ := runInstructions(t, "status", "--agent", a)
		if !strings.Contains(out, "-a "+id+")") {
			t.Errorf("%s status lacks hint for %s: %s", a, id, out)
		}
	}
	if out, _, _ := runInstructions(t, "status", "--agent", "omp"); !strings.Contains(out, "no skills CLI target") {
		t.Errorf("omp status: %s", out)
	}
	writeTestFile(t, filepath.Join(home, ".agents", ".skill-lock.json"), `{"version":3,"skills":{"recallmem":{"source":"x"}}}`)
	for _, a := range []string{"claude", "codex", "antigravity", "pi"} { // a lock entry alone proves nothing for this agent
		if out, _, _ := runInstructions(t, "status", "--agent", a); !strings.Contains(out, "skill: missing (npx skills add") {
			t.Errorf("%s status with lock file only: %s", a, out)
		}
	}
	canon := filepath.Join(home, ".agents", "skills", "recallmem")
	writeTestFile(t, filepath.Join(canon, "SKILL.md"), "---\nname: recallmem\n---\nbody\n")
	if err := os.MkdirAll(filepath.Join(home, ".claude", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(canon, filepath.Join(home, ".claude", "skills", "recallmem")); err != nil {
		t.Skip("no symlinks:", err)
	}
	if out, _, _ := runInstructions(t, "status", "--agent", "claude"); !strings.Contains(out, "skill: installed (skills CLI)") {
		t.Errorf("claude symlinked skill: %s", out)
	}
	if out, _, _ := runInstructions(t, "status", "--agent", "pi"); !strings.Contains(out, "skill: missing") {
		t.Errorf("pi must not borrow claude's skill: %s", out)
	}
}

func TestInstructionsDryRunWritesNothing(t *testing.T) {
	_, home := initEnv(t)
	out, _, code := runInstructions(t, "install", "--agent", "codex", "--dry-run")
	if code != 0 || !strings.Contains(out, "would write this block") {
		t.Fatalf("exit %d: %s", code, out)
	}
	for _, d := range []string{".codex", ".agents"} {
		if _, err := os.Stat(filepath.Join(home, d)); err == nil {
			t.Errorf("dry run created %s", d)
		}
	}
}

func TestInitInstallsInstructionsUnlessSkipped(t *testing.T) {
	_, home := initEnv(t)
	runInit(t, "--agent", "claude", "--no-instructions")
	for _, p := range []string{filepath.Join(home, ".claude", "CLAUDE.md"), filepath.Join(home, ".claude", "skills")} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("--no-instructions wrote %s", p)
		}
	}
	out, _ := runInit(t, "--agent", "claude")
	if !strings.Contains(string(readFile(t, filepath.Join(home, ".claude", "CLAUDE.md"))), "<!-- recallmem:begin v1") {
		t.Fatalf("init did not write the block:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills")); err == nil {
		t.Error("init created a skills folder")
	}
	// init prints the short doctor: claude has the block but no skill; the others have neither.
	if !strings.Contains(out, "! Skill missing: claude") || !strings.Contains(out, "! Instructions incomplete: codex") || !strings.Contains(out, "recallmem doctor --full") {
		t.Errorf("doctor line missing:\n%s", out)
	}
}
