package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/inject"
	"github.com/jkapila/recallmem/internal/store"
)

func TestSummarySections(t *testing.T) {
	tests := []struct {
		name               string
		content            string
		wantHandoff        string
		wantGoal, wantNext string
	}{
		{
			name:     "lowercase next steps",
			content:  "## Goal\nShip retry.\n## Next steps\nWrite tests.\n",
			wantGoal: "Ship retry.",
			wantNext: "Write tests.",
		},
		{
			name:     "capitalised Next Steps",
			content:  "## Goal\nShip retry.\n## Next Steps\n- one\n- two\n",
			wantGoal: "Ship retry.",
			wantNext: "- one\n- two",
		},
		{
			name:     "other sections are not included",
			content:  "## Goal\nG\n## Instructions\nI\n## Next Steps\nN\n## Relevant Files\nF\n",
			wantGoal: "G",
			wantNext: "N",
		},
		{
			name:        "handoff section",
			content:     "## Handoff\nResume with: continue work\nCheck first: inspect changes\n## Goal\nShip retry.\n## Next steps\n- write tests\n",
			wantHandoff: "Resume with: continue work\nCheck first: inspect changes",
			wantGoal:    "Ship retry.",
			wantNext:    "- write tests",
		},
		{
			name:     "goal is last, next steps missing",
			content:  "## Instructions\nI\n## Goal\nOnly goal\nspans lines\n",
			wantGoal: "Only goal\nspans lines",
			wantNext: "",
		},
		{
			name:     "no sections at all",
			content:  "free text without headings",
			wantGoal: "",
			wantNext: "",
		},
		{
			name:     "fixed sections from the current prompt",
			content:  "## Goal\nShip retry.\n## Investigated\n- read x\n## Learned\n- [gotcha] y\n## Accomplished\n- done\n## Next steps\n- write tests\n## Relevant files\n- a.go\n",
			wantGoal: "Ship retry.",
			wantNext: "- write tests",
		},
		{
			name:     "empty section body",
			content:  "## Goal\n\n## Next steps\nDo the thing\n",
			wantGoal: "",
			wantNext: "Do the thing",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handoff, goal, next := inject.SummarySections(tt.content)
			if handoff != tt.wantHandoff || goal != tt.wantGoal || next != tt.wantNext {
				t.Fatalf("handoff=%q goal=%q next=%q, want handoff=%q goal=%q next=%q", handoff, goal, next, tt.wantHandoff, tt.wantGoal, tt.wantNext)
			}
		})
	}
}

func TestSummarySectionsTrimmedToBudget(t *testing.T) {
	long := strings.Repeat("é", 1000) // 2000 bytes, so the cut must not split a rune
	handoff, goal, next := inject.SummarySections("## Handoff\n" + long + "\n## Goal\n" + long + "\n## Next steps\n" + long + "\n")
	for name, text := range map[string]string{"handoff": handoff, "goal": goal, "next": next} {
		if len(text) > inject.SectionBytes {
			t.Errorf("%s section is %d bytes, want at most %d", name, len(text), inject.SectionBytes)
		}
		if strings.ContainsRune(text, '�') || !strings.HasPrefix(long, strings.TrimSuffix(text, " (trimmed)")) {
			t.Errorf("%s section was cut inside a character", name)
		}
	}
}

func TestResumeLine(t *testing.T) {
	if got := inject.ResumeLine("Check first: nothing\n  Resume with:  run the failing tests  \n"); got != "run the failing tests" {
		t.Fatalf("ResumeLine() = %q", got)
	}
	if got := inject.ResumeLine("Check first: nothing"); got != "" {
		t.Fatalf("ResumeLine() without a resume line = %q, want empty", got)
	}
}

func TestMemoryLine(t *testing.T) {
	tests := []struct {
		name string
		obs  store.Observation
		want string
	}{
		{"plain", store.Observation{Type: "decision", Title: "Use SQLite", CreatedAt: "2026-12-04 07:00:09"}, "- [decision] Use SQLite (2026-12-04)"},
		{"newlines flattened", store.Observation{Type: "bugfix", Title: "Fix\n  crash\r\nnow", CreatedAt: "2026-11-18T17:54:55Z"}, "- [bugfix] Fix crash now (2026-11-18)"},
		{"short date kept out", store.Observation{Type: "config", Title: "x", CreatedAt: "2026"}, "- [config] x"},
		{"empty type", store.Observation{Title: "t", CreatedAt: "2026-01-02 00:00:00"}, "- [] t (2026-01-02)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := inject.MemoryLine(tt.obs); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRenderInjectRecentMemoryCount(t *testing.T) {
	var obs []store.Observation
	for i := 0; i < 20; i++ {
		obs = append(obs, store.Observation{Type: "discovery", Title: fmt.Sprintf("item %02d", i), CreatedAt: "2026-12-04 00:00:00"})
	}
	out, _ := inject.RenderInject(obs, config.DefaultConfig())
	if strings.Contains(out, "## Last session") {
		t.Fatalf("no summary, so no Last session section: %q", out)
	}
	if n := strings.Count(out, "\n- [discovery]"); n != config.DefaultConfig().Inject.RecentTitles {
		t.Fatalf("listed %d titles, want %d", n, config.DefaultConfig().Inject.RecentTitles)
	}
	if !strings.Contains(out, "- [discovery] item 00 (2026-12-04)\n") || strings.Contains(out, "item 15") {
		t.Fatalf("want the first 15 rows, newest first: %q", out)
	}
}

func TestRenderInjectLastSessionIsFirstSummary(t *testing.T) {
	obs := []store.Observation{
		{Type: "decision", Title: "d", CreatedAt: "2026-12-04 08:00:00"},
		{Type: "session_summary", Title: "old", CreatedAt: "2026-12-03 08:00:00", Content: "## Handoff\nResume with: run tests\nCheck first: inspect the working tree\n## Goal\nOld goal\n## Next steps\nWrite tests\n"},
		{Type: "session_summary", Title: "older", CreatedAt: "2026-12-02 08:00:00", Content: "## Goal\nOlder goal\n"},
	}
	out, _ := inject.RenderInject(obs, config.DefaultConfig())
	if !strings.Contains(out, "### Handoff\nResume with: run tests\nCheck first: inspect the working tree\n\n### Goal\nOld goal\n\n### Next steps\nWrite tests\n") {
		t.Fatalf("Last session sections in unexpected order: %q", out)
	}
	if strings.Contains(out, "Older goal") {
		t.Fatalf("Last session should use the newest summary only: %q", out)
	}
	if !strings.HasPrefix(out, "## Last session\n") {
		t.Fatalf("Last session must come first: %q", out)
	}
}

func TestRenderInjectSummaryWithoutHandoff(t *testing.T) {
	obs := []store.Observation{{Type: store.SessionSummaryType, Title: "old", CreatedAt: "2026-12-03 08:00:00", Content: "## Goal\nOld goal\n## Next steps\nWrite tests\n"}}
	out, _ := inject.RenderInject(obs, config.DefaultConfig())
	want := "## Last session\n### Goal\nOld goal\n\n### Next steps\nWrite tests\n"
	if !strings.HasPrefix(out, want) || strings.Contains(out, "### Handoff") {
		t.Fatalf("summary without Handoff changed rendering: %q", out)
	}
}

func TestRenderInjectPicksLatestEndedSession(t *testing.T) {
	obs := []store.Observation{
		{Type: store.SessionSummaryType, Title: "written last", CreatedAt: "2026-12-05T12:00:00Z",
			Content: "Ended: 2026-12-01T12:00:00Z\n## Goal\nOlder session goal\n"},
		{Type: store.SessionSummaryType, Title: "written earlier", CreatedAt: "2026-12-04T12:00:00Z",
			Content: "Ended: 2026-12-03T12:00:00Z\n## Goal\nLatest session goal\n"},
	}
	out, _ := inject.RenderInject(obs, config.DefaultConfig())
	if !strings.Contains(out, "### Goal\nLatest session goal\n") || strings.Contains(out, "Older session goal") {
		t.Fatalf("Last session should use the latest Ended time: %q", out)
	}
	if strings.Contains(out, "Ended:") {
		t.Fatalf("Ended metadata leaked into the injected sections: %q", out)
	}
}

func TestRenderInjectCap(t *testing.T) {
	long := strings.Repeat("word ", 300) // about 1500 bytes
	obs := []store.Observation{{Type: "session_summary", Title: "s", CreatedAt: "2026-12-04 00:00:00",
		Content: "## Goal\n" + long + "\n## Next steps\n" + long}}
	for i := 0; i < config.DefaultConfig().Inject.RecentTitles; i++ {
		obs = append(obs, store.Observation{Type: "decision", Title: strings.Repeat("t", 380), CreatedAt: "2026-12-04 00:00:00"})
	}
	out, _ := inject.RenderInject(obs, config.DefaultConfig())
	if len(out) > config.DefaultConfig().Inject.MaxBytes {
		t.Fatalf("output is %d bytes, cap is %d", len(out), config.DefaultConfig().Inject.MaxBytes)
	}
	if !strings.HasSuffix(out, "\n") || strings.HasSuffix(out, "\n\n") {
		t.Fatalf("output must end with one newline: %q", out[len(out)-20:])
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	for _, l := range lines {
		if strings.HasPrefix(l, "- [decision] ") && !strings.HasSuffix(l, ")") && len(l) > 0 {
			// a title line that was cut mid-line would lack its date
			t.Fatalf("a line was cut mid-way: %q", l)
		}
	}
}

func TestRenderInjectTrimmedMarkerAtCut(t *testing.T) {
	var obs []store.Observation
	for i := 0; i < config.DefaultConfig().Inject.RecentTitles; i++ {
		obs = append(obs, store.Observation{Type: "decision", Title: fmt.Sprintf("title %02d %s", i, strings.Repeat("t", 380)), CreatedAt: "2026-12-04 00:00:00"})
	}
	out, dropped := inject.RenderInject(obs, config.DefaultConfig())
	if len(out) > config.DefaultConfig().Inject.MaxBytes {
		t.Fatalf("output is %d bytes, cap is %d", len(out), config.DefaultConfig().Inject.MaxBytes)
	}
	if dropped == 0 || strings.Count(out, "- [decision]") != config.DefaultConfig().Inject.RecentTitles-dropped {
		t.Fatalf("dropped=%d, kept lines=%d", dropped, strings.Count(out, "- [decision]"))
	}
	if !strings.HasSuffix(out, "\n(trimmed)\n") {
		t.Fatalf("cut has no marker at the end: %q", out[len(out)-40:])
	}
}

func TestRenderInjectNothingCutHasNoMarker(t *testing.T) {
	out, dropped := inject.RenderInject(observationsFor(demoRows()), config.DefaultConfig())
	if dropped != 0 || out != demoInject || strings.Contains(out, "trimmed") {
		t.Fatalf("out=%q dropped=%d", out, dropped)
	}
}

// observationsFor converts engram rows (as the fake serves them) to observations.
func observationsFor(rows []map[string]any) []store.Observation {
	var out []store.Observation
	for _, r := range rows {
		o := store.Observation{Type: r["type"].(string), Title: r["title"].(string)}
		o.Content, _ = r["content"].(string)
		o.CreatedAt, _ = r["created_at"].(string)
		out = append(out, o)
	}
	return out
}
