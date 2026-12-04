package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestSummarySections(t *testing.T) {
	tests := []struct {
		name               string
		content            string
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
			goal, next := summarySections(tt.content)
			if goal != tt.wantGoal || next != tt.wantNext {
				t.Fatalf("goal=%q next=%q, want goal=%q next=%q", goal, next, tt.wantGoal, tt.wantNext)
			}
		})
	}
}

func TestSummarySectionsTrimmedToBudget(t *testing.T) {
	long := strings.Repeat("é", 1000) // 2000 bytes, so the cut must not split a rune
	goal, next := summarySections("## Goal\n" + long + "\n## Next steps\n" + long + "\n")
	for name, text := range map[string]string{"goal": goal, "next": next} {
		if len(text) > sectionBytes {
			t.Errorf("%s section is %d bytes, want at most %d", name, len(text), sectionBytes)
		}
		if strings.ContainsRune(text, '�') || !strings.HasPrefix(long, strings.TrimSuffix(text, " (trimmed)")) {
			t.Errorf("%s section was cut inside a character", name)
		}
	}
}

func TestMemoryLine(t *testing.T) {
	tests := []struct {
		name string
		obs  observation
		want string
	}{
		{"plain", observation{Type: "decision", Title: "Use SQLite", CreatedAt: "2026-12-04 07:00:09"}, "- [decision] Use SQLite (2026-12-04)"},
		{"newlines flattened", observation{Type: "bugfix", Title: "Fix\n  crash\r\nnow", CreatedAt: "2026-11-18T17:54:55Z"}, "- [bugfix] Fix crash now (2026-11-18)"},
		{"short date kept out", observation{Type: "config", Title: "x", CreatedAt: "2026"}, "- [config] x"},
		{"empty type", observation{Title: "t", CreatedAt: "2026-01-02 00:00:00"}, "- [] t (2026-01-02)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := memoryLine(tt.obs); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRenderInjectRecentMemoryCount(t *testing.T) {
	var obs []observation
	for i := 0; i < 20; i++ {
		obs = append(obs, observation{Type: "discovery", Title: fmt.Sprintf("item %02d", i), CreatedAt: "2026-12-04 00:00:00"})
	}
	out, _ := renderInject(obs, defaultConfig())
	if strings.Contains(out, "## Last session") {
		t.Fatalf("no summary, so no Last session section: %q", out)
	}
	if n := strings.Count(out, "\n- [discovery]"); n != defaultConfig().Inject.RecentTitles {
		t.Fatalf("listed %d titles, want %d", n, defaultConfig().Inject.RecentTitles)
	}
	if !strings.Contains(out, "- [discovery] item 00 (2026-12-04)\n") || strings.Contains(out, "item 15") {
		t.Fatalf("want the first 15 rows, newest first: %q", out)
	}
}

func TestRenderInjectLastSessionIsFirstSummary(t *testing.T) {
	obs := []observation{
		{Type: "decision", Title: "d", CreatedAt: "2026-12-04 08:00:00"},
		{Type: "session_summary", Title: "old", CreatedAt: "2026-12-03 08:00:00", Content: "## Goal\nOld goal\n"},
		{Type: "session_summary", Title: "older", CreatedAt: "2026-12-02 08:00:00", Content: "## Goal\nOlder goal\n"},
	}
	out, _ := renderInject(obs, defaultConfig())
	if !strings.Contains(out, "### Goal\nOld goal\n") || strings.Contains(out, "Older goal") {
		t.Fatalf("Last session should use the newest summary only: %q", out)
	}
	if !strings.HasPrefix(out, "## Last session\n") {
		t.Fatalf("Last session must come first: %q", out)
	}
}

func TestRenderInjectCap(t *testing.T) {
	long := strings.Repeat("word ", 300) // about 1500 bytes
	obs := []observation{{Type: "session_summary", Title: "s", CreatedAt: "2026-12-04 00:00:00",
		Content: "## Goal\n" + long + "\n## Next steps\n" + long}}
	for i := 0; i < defaultConfig().Inject.RecentTitles; i++ {
		obs = append(obs, observation{Type: "decision", Title: strings.Repeat("t", 380), CreatedAt: "2026-12-04 00:00:00"})
	}
	out, _ := renderInject(obs, defaultConfig())
	if len(out) > defaultConfig().Inject.MaxBytes {
		t.Fatalf("output is %d bytes, cap is %d", len(out), defaultConfig().Inject.MaxBytes)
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
	var obs []observation
	for i := 0; i < defaultConfig().Inject.RecentTitles; i++ {
		obs = append(obs, observation{Type: "decision", Title: fmt.Sprintf("title %02d %s", i, strings.Repeat("t", 380)), CreatedAt: "2026-12-04 00:00:00"})
	}
	out, dropped := renderInject(obs, defaultConfig())
	if len(out) > defaultConfig().Inject.MaxBytes {
		t.Fatalf("output is %d bytes, cap is %d", len(out), defaultConfig().Inject.MaxBytes)
	}
	if dropped == 0 || strings.Count(out, "- [decision]") != defaultConfig().Inject.RecentTitles-dropped {
		t.Fatalf("dropped=%d, kept lines=%d", dropped, strings.Count(out, "- [decision]"))
	}
	if !strings.HasSuffix(out, "\n(trimmed)\n") {
		t.Fatalf("cut has no marker at the end: %q", out[len(out)-40:])
	}
}

func TestRenderInjectNothingCutHasNoMarker(t *testing.T) {
	out, dropped := renderInject(observationsFor(demoRows()), defaultConfig())
	if dropped != 0 || out != demoInject || strings.Contains(out, "trimmed") {
		t.Fatalf("out=%q dropped=%d", out, dropped)
	}
}

// observationsFor converts engram rows (as the fake serves them) to observations.
func observationsFor(rows []map[string]any) []observation {
	var out []observation
	for _, r := range rows {
		o := observation{Type: r["type"].(string), Title: r["title"].(string)}
		o.Content, _ = r["content"].(string)
		o.CreatedAt, _ = r["created_at"].(string)
		out = append(out, o)
	}
	return out
}
