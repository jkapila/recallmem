package summarize

import (
	"fmt"
	"io"
	"time"

	"github.com/jkapila/recallmem/internal/memory"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/transcripts"
)

// saveMarkers writes "remember:" lines of turns (already cleaned by HidePrivate) to the
// memory file. It is local only, runs before the privacy gate, and never fails the summary.
func saveMarkers(eng store.Store, pinned, cwd, sessionID string, turns []transcripts.Turn, at time.Time, logw io.Writer) {
	items := memory.Markers(turns, at.Format("2006-01-02"))
	if len(items) == 0 {
		return
	}
	project, err := sessionProject(eng, pinned, cwd)
	if err != nil {
		fmt.Fprintf(logw, "recallmem: session %s: memory not saved: %v\n", sessionID, err)
		return
	}
	res, err := memory.Update(project, items)
	if err != nil {
		fmt.Fprintf(logw, "recallmem: session %s: memory not saved: %v\n", sessionID, err)
		return
	}
	fmt.Fprintf(logw, "recallmem: session %s: memory: saved %d, replaced %d\n", sessionID, len(res.Added), len(res.Replaced))
	if len(res.Added)+len(res.Replaced) > 0 {
		if err := memory.Sync(eng, project, cwd); err != nil {
			fmt.Fprintf(logw, "recallmem: session %s: memory sync to engram failed: %v\n", sessionID, err)
		}
	}
}
