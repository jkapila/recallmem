package brief

import (
	"strings"
	"testing"
	"time"

	"github.com/jkapila/recallmem/internal/config"
)

func TestKeepSeen(t *testing.T) {
	today := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	old := "## Decisions\n- Use Postgres. (seen 2026-11-01)\n- Old reworded (seen 2026-11-02)\n- Older one (seen 2026-10-01)"
	next := "## Decisions\n- use  postgres (seen 2026-12-10)\n- Reworded now (seen 2026-12-10)\n- Brand new\n- Older one (seen 2026-09-01)\n  continuation"
	got := keepSeen(old, next, today)
	for _, w := range []string{
		"- use  postgres (seen 2026-11-01)", // unchanged keeps old date
		"- Reworded now (seen 2026-12-10)",  // reworded gets today
		"- Brand new (seen 2026-12-10)",     // no marker gets today
		"- Older one (seen 2026-09-01)",     // new date older than old stays older
		"\n  continuation",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in:\n%s", w, got)
		}
	}
	faded := ApplyFade(keepSeen("", "## Decisions\n- fresh", today), config.Config{}, today)
	if !strings.Contains(faded, "- fresh (seen 2026-12-10)") {
		t.Errorf("fresh bullet changed: %s", faded)
	}
}
