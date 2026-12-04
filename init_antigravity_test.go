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

// init accepts the omp and pi agents too once their installers exist; antigravity is checked here.
func TestInitRejectsUnknownAgent(t *testing.T) {
	initEnv(t)
	if _, code := runInit(t, "--agent", "nope"); code != 2 {
		t.Fatalf("unknown agent exit = %d, want 2", code)
	}
}
