package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/memory"
)

func writeFakeEditor(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake editor requires unix")
	}
	script := filepath.Join(t.TempDir(), "fake-editor.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", script)
	return script
}

func TestMemoryPrintsPathAndItems(t *testing.T) {
	saveEnv(t)
	cwd := t.TempDir()
	if code, _, errOut := runCLI("save", "fact", "port: 8080", "--cwd", cwd); code != 0 {
		t.Fatalf("save failed: %d %s", code, errOut)
	}
	if code, _, errOut := runCLI("save", "user", "timezone: IST", "--cwd", cwd); code != 0 {
		t.Fatalf("save user failed: %d %s", code, errOut)
	}

	projPath, _ := memory.File("demo")
	code, out, errOut := runCLI("memory", "--cwd", cwd)
	if code != 0 || !strings.Contains(out, projPath) || !strings.Contains(out, "- [fact] port: 8080") {
		t.Fatalf("project memory: code=%d out=%q err=%q", code, out, errOut)
	}

	userPath, _ := memory.UserFile()
	code, out, errOut = runCLI("memory", "--user")
	if code != 0 || !strings.Contains(out, userPath) || !strings.Contains(out, "- [user] timezone: IST") {
		t.Fatalf("user memory: code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestMemoryEditRewritesValueAndNextMergeWritesWas(t *testing.T) {
	fake := saveEnv(t)
	cwd := t.TempDir()
	if code, _, errOut := runCLI("save", "fact", "port: 8080", "--cwd", cwd); code != 0 {
		t.Fatalf("save failed: %d %s", code, errOut)
	}
	fake.mu.Lock()
	fake.observations = nil
	fake.mu.Unlock()

	// Add an unknown line and rewrite port: 8080 -> port: 9090 in the editor buffer.
	writeFakeEditor(t, `sed -i 's/port: 8080/port: 9090/' "$1"
printf -- '- [ ] custom checklist line\n' >> "$1"`)

	code, out, errOut := runCLI("memory", "--edit", "--cwd", cwd)
	if code != 0 || !strings.Contains(out, "saved:") {
		t.Fatalf("edit failed: code=%d out=%q err=%q", code, out, errOut)
	}

	projPath, _ := memory.File("demo")
	data, err := os.ReadFile(projPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "- [fact] port: 9090") || !strings.Contains(string(data), "- [ ] custom checklist line") {
		t.Fatalf("unexpected file contents:\n%s", data)
	}

	// Verify engram sync ran for the project file.
	fake.mu.Lock()
	obsCount := len(fake.observations)
	fake.mu.Unlock()
	if obsCount != 1 {
		t.Fatalf("expected 1 engram observation, got %d", obsCount)
	}

	// Next merge replaces the edited value and turns it into a was: history line.
	code, _, errOut = runCLI("save", "fact", "port: 7070", "--cwd", cwd)
	if code != 0 {
		t.Fatalf("second save failed: %d %s", code, errOut)
	}
	data, err = os.ReadFile(projPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "- [fact] port: 7070") || !strings.Contains(string(data), "  - was: 9090 (") {
		t.Fatalf("expected was: 9090 history line in:\n%s", data)
	}
}

func TestMemoryEditConcurrentChangeReMerges(t *testing.T) {
	saveEnv(t)
	cwd := t.TempDir()
	if code, _, errOut := runCLI("save", "fact", "alpha: 1", "--cwd", cwd); code != 0 {
		t.Fatalf("save failed: %d %s", code, errOut)
	}
	projPath, _ := memory.File("demo")

	// While the editor is open, simulate another agent saving beta: 2 to projPath,
	// while the user's editor adds gamma: 3 to the edited buffer.
	writeFakeEditor(t, `cat <<'EOF' >> "`+projPath+`"
- [fact] beta: 2 (since 2026-12-10)
EOF
printf -- '- [fact] gamma: 3\n' >> "$1"`)

	code, out, errOut := runCLI("memory", "--edit", "--cwd", cwd)
	if code != 0 || !strings.Contains(out, "merged concurrent changes") || !strings.Contains(out, "gamma: 3") {
		t.Fatalf("concurrent edit failed: code=%d out=%q err=%q", code, out, errOut)
	}

	data, err := os.ReadFile(projPath)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	if !strings.Contains(s, "- [fact] alpha: 1") || !strings.Contains(s, "- [fact] beta: 2") || !strings.Contains(s, "- [fact] gamma: 3") {
		t.Fatalf("lost a change on re-merge:\n%s", s)
	}
}

func TestMemoryEditInvalidWritesRejectedAndLeavesOriginalUntouched(t *testing.T) {
	saveEnv(t)
	cwd := t.TempDir()
	if code, _, errOut := runCLI("save", "fact", "safe: ok", "--cwd", cwd); code != 0 {
		t.Fatalf("save failed: %d %s", code, errOut)
	}
	projPath, _ := memory.File("demo")
	before, err := os.ReadFile(projPath)
	if err != nil {
		t.Fatal(err)
	}

	writeFakeEditor(t, `printf -- '- [fact] bad: -----BEGIN PRIVATE KEY----- abc\n' >> "$1"`)

	code, _, errOut := runCLI("memory", "--edit", "--cwd", cwd)
	if code != 2 {
		t.Fatalf("expected exit 2, got %d (err=%q)", code, errOut)
	}
	if !strings.Contains(errOut, "unterminated private key") {
		t.Fatalf("expected validation reason in stderr, got %q", errOut)
	}

	after, err := os.ReadFile(projPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("original file was modified:\n%s", after)
	}

	rejected, err := os.ReadFile(projPath + ".rejected")
	if err != nil {
		t.Fatalf("missing .rejected file: %v", err)
	}
	if !strings.Contains(string(rejected), "-----BEGIN PRIVATE KEY----- abc") {
		t.Fatalf("unexpected .rejected contents:\n%s", rejected)
	}
}

func TestMemoryEditUserDoesNotSync(t *testing.T) {
	fake := saveEnv(t)
	writeFakeEditor(t, `printf -- '- [user] editor: vim\n' >> "$1"`)

	code, out, errOut := runCLI("memory", "--edit", "--user")
	if code != 0 || !strings.Contains(out, "saved:") {
		t.Fatalf("user edit failed: code=%d out=%q err=%q", code, out, errOut)
	}

	userPath, _ := memory.UserFile()
	data, err := os.ReadFile(userPath)
	if err != nil || !strings.Contains(string(data), "- [user] editor: vim") {
		t.Fatalf("unexpected user.md: %v\n%s", err, data)
	}

	fake.mu.Lock()
	obsCount := len(fake.observations)
	fake.mu.Unlock()
	if obsCount != 0 {
		t.Fatalf("user.md must never sync to engram, got %d observations", obsCount)
	}
}
