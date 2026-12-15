package summarize

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/transcripts"
)

func TestPrepareTurnsInheritedConsent(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("RECALLMEM_STATE", filepath.Join(tmp, "state", "done.json"))
	child := filepath.Join(tmp, "hq", "mckinsey")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{BaseURL: "https://example.com/v1", RemoteProjects: []string{"hq"}, Redact: true}
	turns := []transcripts.Turn{{Role: "user", Text: "hello"}}

	if _, err := prepareTurns(cfg, "mckinsey", child, "s1", turns, 0, io.Discard); err != nil {
		t.Fatalf("subfolder of an allowed folder must pass: %v", err)
	}
	if _, err := prepareTurns(cfg, "mckinsey", "", "s1", turns, 0, io.Discard); err == nil {
		t.Fatal("without a cwd only an exact match passes")
	}
	if err := state.UpdateProject("mckinsey", func(r *state.ProjectRecord) { r.Decision = state.DecisionDenied }); err != nil {
		t.Fatal(err)
	}
	_, err := prepareTurns(cfg, "mckinsey", child, "s1", turns, 0, io.Discard)
	var skip errSkip
	if !errors.As(err, &skip) {
		t.Fatalf("an explicitly denied child must stay blocked, got %v", err)
	}
}
