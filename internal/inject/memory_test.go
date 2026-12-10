package inject

import (
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/memory"
	"github.com/jkapila/recallmem/internal/store"
)

func memCfg() config.Config {
	return config.Config{Inject: config.InjectConfig{MaxBytes: 6000, BriefBytes: 1500, MemoryBytes: 2500, RecentTitles: 15}}
}

var (
	sumObs = store.Observation{Type: store.SessionSummaryType, CreatedAt: "2026-12-05", Content: "Ended: 2026-12-05T10:00:00Z\n## Goal\nShip.\n"}
	briefO = store.Observation{Type: store.BriefType, Content: "## Overall goal\nBrief text.\n"}
)

func TestMemoryFirstAndSurvivesTinyBudget(t *testing.T) {
	cfg := memCfg()
	cfg.Inject.MaxBytes = 10
	mem := []memory.Item{{Kind: "fact", Key: "db", Value: "postgres"}, {Kind: "user", Key: "tone", Value: "blunt"}}
	out, _ := renderInjectMem([]store.Observation{briefO, sumObs, {Type: "manual", Title: "x", CreatedAt: "2026-12-09"}}, cfg, "", "demo", mem)
	if !strings.HasPrefix(out, "## Memory\nSave: end a reply") || strings.Index(out, "[user] tone") > strings.Index(out, "[fact] db") ||
		strings.Index(out, "## Memory") > strings.Index(out, "## Project brief") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestMemoryOverCeilingListsHiddenKeys(t *testing.T) {
	cfg := memCfg()
	cfg.Inject.MemoryBytes = 60
	mem := []memory.Item{{Kind: "fact", Key: "one", Value: "aaaaaaaaaaaaaaaaaaaa"}, {Kind: "fact", Key: "two", Value: "bbbbbbbbbbbbbbbbbbbb"}, {Kind: "fact", Key: "three", Value: "c"}}
	out, _ := renderInjectMem(nil, cfg, "", "demo", mem)
	if !strings.Contains(out, "[fact] one:") || strings.Contains(out, "bbbb") || !strings.Contains(out, "(not shown: two, three; see ") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestNewerHandoffShowsFirst(t *testing.T) {
	newer := []memory.Item{{Kind: "handoff", Value: "resume with B4", Since: "2026-12-09"}}
	out, _ := renderInjectMem([]store.Observation{sumObs}, memCfg(), "", "demo", newer)
	if !strings.Contains(out, "## Last session\n### Handoff (saved by agent, 2026-12-09)\nresume with B4\n\n### Goal") {
		t.Fatalf("out:\n%s", out)
	}
	same := []memory.Item{{Kind: "handoff", Value: "same day", Since: "2026-12-05"}}
	if out, _ := renderInjectMem([]store.Observation{sumObs}, memCfg(), "", "demo", same); !strings.Contains(out, "same day") {
		t.Fatalf("same-day handoff hidden:\n%s", out)
	}
	older := []memory.Item{{Kind: "handoff", Value: "stale", Since: "2026-12-04"}}
	if out, _ := renderInjectMem([]store.Observation{sumObs}, memCfg(), "", "demo", older); strings.Contains(out, "stale") || strings.Contains(out, "## Memory") {
		t.Fatalf("old handoff shown:\n%s", out)
	}
}

func TestNoMemoryUnchanged(t *testing.T) {
	obs := []store.Observation{briefO, sumObs, {Type: store.MemoryType, Title: "file", CreatedAt: "2026-12-09"}}
	a, _ := renderInjectWith(obs, memCfg(), "")
	b, _ := renderInjectMem(obs, memCfg(), "", "demo", nil)
	if a != b || strings.Contains(a, "## Memory") || strings.Contains(a, "file") {
		t.Fatalf("a:\n%s\nb:\n%s", a, b)
	}
}
