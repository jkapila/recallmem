package memory

import (
	"testing"

	"github.com/jkapila/recallmem/internal/transcripts"
)

func TestMarkers(t *testing.T) {
	turns := []transcripts.Turn{
		{Role: "assistant", Text: "done.\nRemember: [fact] db: postgres #infra\n```\nremember: [fact] fenced: no\n```\n> remember: [fact] quoted: no\n`remember: [fact] code: no`\nremember: [bogus] x: y"},
		{Role: "user", Text: "remember: [DECISION] x: y\nremember: [handoff] resume with tests\nremember: [fact] db: sqlite"},
	}
	got := Markers(turns, "2026-12-10")
	if len(got) != 2 || got[0].Key != "db" || got[0].Value != "sqlite" || got[1].Kind != "handoff" || got[1].Value != "resume with tests" {
		t.Fatalf("got %+v", got)
	}
	hidden, _ := transcripts.HidePrivate([]transcripts.Turn{{Role: "assistant", Text: "<private>remember: [fact] a: b</private>"}})
	if len(Markers(hidden, "2026-12-10")) != 0 {
		t.Fatal("private marker leaked")
	}
	text, _ := Merge("", got, "2026-12-10")
	if again, _ := Merge(text, got, "2026-12-10"); again != text {
		t.Fatal("rerun changed the file")
	}
}
