package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// init --agent antigravity uses the same installer: the hooks land in the recallmem group,
// a second init adds nothing, and --dry-run writes nothing.
func TestInitAntigravityInstallsAndIsIdempotent(t *testing.T) {
	_, home := initEnv(t)
	path := filepath.Join(home, ".gemini", "config", "hooks.json")

	if out, code := runInit(t, "--agent", "antigravity", "--dry-run"); code != 0 || !strings.Contains(out, "would install") {
		t.Fatalf("dry run = %d:\n%s", code, out)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("dry run wrote the hooks file")
	}

	if out, code := runInit(t, "--agent", "antigravity"); code != 0 {
		t.Fatalf("init = %d:\n%s", code, out)
	}
	first := readFile(t, path)
	if !strings.Contains(string(first), `"recallmem"`) {
		t.Fatalf("no recallmem group:\n%s", first)
	}
	if _, code := runInit(t, "--agent", "antigravity"); code != 0 {
		t.Fatal("second init failed")
	}
	if !bytes.Equal(first, readFile(t, path)) {
		t.Fatal("second init changed the hooks file")
	}
}

// An agent name that is not known is refused before anything is written.
func TestInitRejectsUnknownAgent(t *testing.T) {
	initEnv(t)
	if _, code := runInit(t, "--agent", "nope"); code != 2 {
		t.Fatalf("unknown agent exit = %d, want 2", code)
	}
}

// init --agent omp and --agent pi use the extension installer; a second init adds nothing.
func TestInitOmpAndPiInstallExtensions(t *testing.T) {
	_, home := initEnv(t)
	cfg := writeOmpConfig(t, home, ompConfig)
	if out, code := runInit(t, "--agent", "omp", "--agent", "pi"); code != 0 {
		t.Fatalf("init = %d:\n%s", code, out)
	}
	if !strings.Contains(string(readFile(t, cfg)), "recallmem") {
		t.Fatal("omp config not updated by init")
	}
	if _, err := os.Stat(filepath.Join(home, ".pi", "agent", "extensions", "recallmem.ts")); err != nil {
		t.Fatalf("pi extension missing: %v", err)
	}
	before := readFile(t, cfg)
	if _, code := runInit(t, "--agent", "omp", "--agent", "pi"); code != 0 {
		t.Fatal("second init failed")
	}
	if !bytes.Equal(before, readFile(t, cfg)) {
		t.Fatal("second init changed omp config")
	}
}
