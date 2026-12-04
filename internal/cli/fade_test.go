package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/jkapila/recallmem/internal/brief"
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/inject"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
)

// fixedNow moves the package clock to 2026-12-04 for one test.
func fixedNow(t *testing.T) time.Time {
	t.Helper()
	today := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	old := state.Now
	state.Now = func() time.Time { return today }
	t.Cleanup(func() { state.Now = old })
	return today
}

func TestFadeRecentMemoryExcludesOldRows(t *testing.T) {
	fixedNow(t)
	obs := []store.Observation{
		{Type: "decision", Title: "Fresh one", CreatedAt: "2026-12-01 10:00:00"},
		{Type: "decision", Title: "Too old", CreatedAt: "2026-09-01 10:00:00"},
		{Type: "decision", Title: "No date"},
	}
	out, _ := inject.RenderInject(obs, config.DefaultConfig())
	if !strings.Contains(out, "Fresh one") || !strings.Contains(out, "No date") {
		t.Fatalf("fresh rows missing:\n%s", out)
	}
	if strings.Contains(out, "Too old") {
		t.Fatalf("row older than fade.recent_max_age_days is still listed:\n%s", out)
	}
}

func TestFadeBriefDropsOldBulletsExceptKeepSections(t *testing.T) {
	today := fixedNow(t)
	text := "## Overall goal\nShip retry. (seen 2026-01-01)\n" +
		"## Current state\n- fresh state (seen 2026-12-01)\n- stale state (seen 2026-01-01)\n  continuation of stale\n- kept without marker\n" +
		"## Decisions\n- old decision (seen 2026-01-01) because reasons\n" +
		"## Open ideas\n- old idea (seen 2026-01-01)\n"
	got := brief.ApplyFade(text, config.DefaultConfig(), today)
	for _, gone := range []string{"stale state", "continuation of stale", "old idea"} {
		if strings.Contains(got, gone) {
			t.Errorf("%q should be dropped:\n%s", gone, got)
		}
	}
	for _, kept := range []string{"fresh state (seen 2026-12-01)", "old decision (seen 2026-01-01)", "Ship retry. (seen 2026-01-01)"} {
		if !strings.Contains(got, kept) {
			t.Errorf("%q should be kept:\n%s", kept, got)
		}
	}
}

func TestFadeBulletWithoutMarkerGetsToday(t *testing.T) {
	today := fixedNow(t)
	got := brief.ApplyFade("## Current state\n- new bullet\n", config.DefaultConfig(), today)
	if !strings.Contains(got, "- new bullet (seen 2026-12-04)") {
		t.Fatalf("marker not added: %q", got)
	}
}

func TestFadeKeepsRefreshedMarkers(t *testing.T) {
	today := fixedNow(t)
	in := "## Current state\n- mentioned again (seen 2026-12-04)\n"
	if got := brief.ApplyFade(in, config.DefaultConfig(), today); got != in {
		t.Fatalf("refreshed bullet changed: %q", got)
	}
}

func TestFadeDaysAreWholeDays(t *testing.T) {
	today := fixedNow(t)
	// 45 days before 2026-12-04 is 2026-10-20: kept. 46 days is dropped.
	in := "## Current state\n- edge kept (seen 2026-10-20)\n- edge dropped (seen 2026-10-19)\n"
	got := brief.ApplyFade(in, config.DefaultConfig(), today)
	if !strings.Contains(got, "edge kept") || strings.Contains(got, "edge dropped") {
		t.Fatalf("boundary wrong:\n%s", got)
	}
}

func TestFadeMarkersStrippedInInject(t *testing.T) {
	fixedNow(t)
	obs := []store.Observation{{Type: store.BriefType, Content: "## Overall goal\nShip retry. (seen 2026-12-01)\n## Decisions\n- use fakes (seen 2026-12-01)\n"}}
	out, _ := inject.RenderInject(obs, config.DefaultConfig())
	if strings.Contains(out, "(seen") {
		t.Fatalf("inject shows markers:\n%s", out)
	}
	if !strings.Contains(out, "- use fakes\n") {
		t.Fatalf("bullet text lost:\n%s", out)
	}
}

func TestFadeBriefPromptAsksForMarkers(t *testing.T) {
	fixedNow(t)
	p := brief.BriefPrompt(config.DefaultConfig(), "demo")
	if !strings.Contains(p, "(seen 2026-12-04)") || strings.Contains(p, "{TODAY}") {
		t.Fatalf("prompt lacks today's marker: %s", p)
	}
}
