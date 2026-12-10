package summarize

import (
	"fmt"
	"io"
	"os"
	"strings"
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

// knownKeys lists up to 40 project fact/decision keys (1000 bytes) so the model can reuse them.
// User items are never listed: they must not reach the LLM.
func knownKeys(project string) string {
	path, err := memory.File(project) // never user.md, whatever the item kind
	if err != nil {
		return ""
	}
	data, _ := os.ReadFile(path)
	var items []memory.Item
	for _, l := range strings.Split(string(data), "\n") {
		if it, ok := memory.ParseItem(l); ok {
			items = append(items, it)
		}
	}
	var keys []string
	n := 0
	for _, it := range items {
		if (it.Kind != "fact" && it.Kind != "decision") || it.Key == "" || n+len(it.Key)+2 > 1000 || len(keys) >= 40 {
			continue
		}
		keys = append(keys, it.Key)
		n += len(it.Key) + 2
	}
	return strings.Join(keys, ", ")
}

// saveFacts moves the "## Facts" section of a summary reply into the project memory file and
// returns the summary without it. Failures are logged; the summary is never failed by them.
func saveFacts(eng store.Store, project, cwd, sessionID, summary string, at time.Time, logw io.Writer) string {
	lines := strings.Split(summary, "\n")
	var keep []string
	var items []memory.Item
	in := false
	for _, l := range lines {
		if strings.HasPrefix(l, "## ") {
			in = l == "## Facts"
			if in {
				continue
			}
		}
		if !in {
			keep = append(keep, l)
		} else if it, ok := memory.ParseItem(l); ok && it.Key != "" && (it.Kind == "fact" || it.Kind == "decision") {
			it.Since = at.Format("2006-01-02")
			items = append(items, it)
		}
	}
	out := strings.TrimSpace(strings.Join(keep, "\n"))
	if len(items) == 0 {
		return out
	}
	res, err := memory.Update(project, items)
	if err != nil {
		fmt.Fprintf(logw, "recallmem: session %s: facts not saved: %v\n", sessionID, err)
		return out
	}
	fmt.Fprintf(logw, "recallmem: session %s: facts: saved %d, replaced %d\n", sessionID, len(res.Added), len(res.Replaced))
	if len(res.Added)+len(res.Replaced) > 0 {
		if err := memory.Sync(eng, project, cwd); err != nil {
			fmt.Fprintf(logw, "recallmem: session %s: memory sync to engram failed: %v\n", sessionID, err)
		}
	}
	return out
}
