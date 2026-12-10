package memory

import (
	"strings"

	"github.com/jkapila/recallmem/internal/transcripts"
)

// Markers returns the items the agent or user wrote as whole lines of the form
// "remember: [kind] key: value #tag" ("remember: [handoff] text"). Lines inside code
// fences, quotes (">") and inline code are skipped. The last item for a key wins.
// Call it on turns that HidePrivate has already cleaned.
func Markers(turns []transcripts.Turn, date string) []Item {
	var out []Item
	at := map[string]int{}
	for _, t := range turns {
		fenced := false
		for _, l := range strings.Split(t.Text, "\n") {
			l = strings.TrimSpace(l)
			if strings.HasPrefix(l, "```") || strings.HasPrefix(l, "~~~") {
				fenced = !fenced
				continue
			}
			if fenced || len(l) < 9 || !strings.EqualFold(l[:9], "remember:") {
				continue // also skips lines starting with > or a backtick
			}
			it, ok := ParseItem("- " + strings.TrimSpace(l[9:]))
			if !ok {
				continue
			}
			it.Since = date
			if it.Key != "" {
				k := class(it.Kind) + "|" + NormKey(it.Key)
				if i, dup := at[k]; dup {
					out[i] = it
					continue
				}
				at[k] = len(out)
			}
			out = append(out, it)
		}
	}
	return out
}
