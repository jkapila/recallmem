package textcut

import (
	"strings"
	"testing"
)

func TestHeadTailKeepsBothEnds(t *testing.T) {
	s := "START" + strings.Repeat("x", 1000) + "END"
	got := HeadTail(s, 100)
	if len(got) > 100 || !strings.HasPrefix(got, "START") || !strings.HasSuffix(got, "END") {
		t.Fatalf("HeadTail = %q (%d bytes)", got, len(got))
	}
	if HeadTail("short", 100) != "short" || len(HeadTail(s, 10)) > 10 {
		t.Fatal("short input or tiny limit mishandled")
	}
}
