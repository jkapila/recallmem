package inject

import (
	"fmt"
	"strings"
	"testing"
)

func fixtureBrief() string {
	var b strings.Builder
	sec := func(name, prefix string, n int) {
		b.WriteString("### " + name + "\n")
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&b, "- %s item number %d with some filler words to take up space in the brief text and then a good deal more filler words to reach the target fixture size\n", prefix, i)
		}
		b.WriteString("\n")
	}
	sec("Overall goal", "goal", 1)
	sec("Current state", "state", 8)
	sec("Decisions", "decision", 6)
	sec("Pitfalls", "pitfall", 8)
	sec("Open ideas", "idea", 12)
	sec("Extra", "extra", 6)
	return strings.TrimRight(b.String(), "\n")
}

func TestCutBriefShortUnchanged(t *testing.T) {
	s := "### Overall goal\n- a\n"
	if got := cutBrief(s, 1000); got != s {
		t.Fatalf("changed: %q", got)
	}
}

func TestCutBriefSections(t *testing.T) {
	s := fixtureBrief()
	if len(s) < 5500 {
		t.Fatalf("fixture too small: %d", len(s))
	}
	got := cutBrief(s, 2000)
	for i := 1; i <= 6; i++ {
		if !strings.Contains(got, fmt.Sprintf("decision item number %d ", i)) {
			t.Errorf("decision %d missing", i)
		}
	}
	if !strings.Contains(got, "state item number 1 ") {
		t.Error("current state not kept before open ideas")
	}
	if strings.Contains(got, "idea item number 1 ") && !strings.Contains(got, "pitfall item number 8 ") {
		t.Error("open ideas kept ahead of pitfalls")
	}
	i := strings.LastIndex(got, "(dropped: ")
	if i < 0 {
		t.Fatal("no dropped line")
	}
	line := got[i:]
	if len(line) > 300 {
		t.Errorf("dropped line %d bytes", len(line))
	}
	if !strings.HasSuffix(line, "; full: recallmem brief)") || !strings.Contains(line, "Current state:") || !strings.Contains(line, "more;") {
		t.Errorf("bad dropped line: %q", line)
	}
	if len(got) > 2000+300 { // goal+decisions fit, so total stays near budget
		t.Errorf("too long: %d", len(got))
	}
	// order preserved
	if strings.Index(got, "### Current state") > strings.Index(got, "### Decisions") {
		t.Error("section order changed")
	}
}

func TestCutBriefListsDroppedSections(t *testing.T) {
	pad := strings.Repeat("x ", 60)
	s := "### Overall goal\n- g\n\n### Current state\n- keep me\n- drop one two three four five six " + pad + "\n\n### Open ideas\n- idea alpha beta " + pad + "\n"
	got := cutBrief(s, len("### Overall goal\n- g\n\n### Current state\n- keep me")+305)
	for _, w := range []string{`Current state: "drop one two three four…"`, `Open ideas: "idea alpha beta x x…"`} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %s in %q", w, got)
		}
	}
}

func TestCutBriefNeverExceedsN(t *testing.T) {
	s := fixtureBrief()
	for n := 1700; n < len(s); n++ { // below that, the always-whole sections alone exceed n
		if got := cutBrief(s, n); len(got) > n || strings.HasPrefix(got, "\n") {
			t.Fatalf("n=%d len=%d prefix %q", n, len(got), got[:min(10, len(got))])
		}
	}
}
