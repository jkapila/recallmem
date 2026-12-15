package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jkapila/recallmem/internal/agents"
	"github.com/jkapila/recallmem/internal/color"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/summarize"
	"github.com/jkapila/recallmem/internal/transcripts"
)

// cmdSessions lists the agent sessions on this machine for a folder (or every folder with
// --all) and whether RecallMem has handled each. It reads metadata only, never message
// text, sends nothing and writes no state.
func cmdSessions(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sessions", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cwd := fs.String("cwd", "", "folder to list (default: current directory)")
	all := fs.Bool("all", false, "one row per folder, with counts per agent")
	limit := fs.Int("limit", 10, "newest sessions to list")
	if fs.Parse(args) != nil {
		return 2
	}
	if *cwd == "" {
		*cwd, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(*cwd); err == nil {
		*cwd = abs
	}
	found := transcripts.ListAll()
	ag, agErr := summarize.AntigravitySessions()
	for _, s := range ag {
		folders := s.Folders
		if len(folders) == 0 {
			folders = []string{""}
		}
		for _, f := range folders {
			found = append(found, transcripts.Found{Agent: agents.AgentAntigravity, ID: s.ID, CWD: f, Mod: s.Mod, Size: s.Size})
		}
	}
	on := color.Enabled(stdout)
	if *all {
		printAllFolders(stdout, found, agErr)
		return 0
	}
	folder := filepath.Clean(*cwd)
	printFolderSessions(stdout, on, folder, found, agErr, *limit)
	return 0
}

func humanSize(n int64) string {
	switch {
	case n <= 0:
		return "-"
	case n < 1<<20:
		return fmt.Sprintf("%dK", (n+1023)/1024)
	}
	return fmt.Sprintf("%.1fM", float64(n)/(1<<20))
}

// engramView is what engram's newest session summaries say, for one project.
type engramView struct {
	saved  map[string]bool // session ids with a summary, ":resume:N" removed
	err    string          // why engram could not be asked; "" when it could
	oldest time.Time       // the oldest row returned, when the 200-row limit was reached
	capped bool
}

// loadEngramView asks engram (GET only) which sessions of the folder's project have a summary.
func loadEngramView(folder string) engramView {
	v := engramView{saved: map[string]bool{}}
	eng := store.NewEngram(3 * time.Second)
	project, source, err := eng.ProjectInfo(folder)
	if err == nil && source == store.SourceLocal {
		err = errors.New("engram unreachable")
	}
	var obs []store.Observation
	if err == nil {
		obs, err = eng.RecentObservations(project, store.RecentFetchLimit)
	}
	if err != nil {
		v.err = err.Error()
		return v
	}
	for _, o := range obs {
		if o.Type == store.SessionSummaryType {
			id, _, _ := strings.Cut(o.SessionID, ":resume:")
			v.saved[id] = true
		}
	}
	if v.capped = len(obs) >= store.RecentFetchLimit; v.capped {
		v.oldest = time.Time{}
		for _, layout := range []string{time.RFC3339Nano, time.DateTime} {
			if at, err := time.Parse(layout, strings.TrimSpace(obs[len(obs)-1].CreatedAt)); err == nil {
				v.oldest = at
				break
			}
		}
	}
	return v
}

// blind reports whether engram cannot say anything about a session last changed at mod:
// it was unreachable, or the session is older than the newest rows it returned.
func (v engramView) blind(mod time.Time) bool {
	return v.err != "" || (v.capped && (v.oldest.IsZero() || mod.Before(v.oldest)))
}

// memoryState says what is known about a session. Engram's summary rows decide "saved".
// done.json alone cannot tell a saved session from one skipped as too short, without a
// transcript, or cleared with `retry --clear`, so a session only there is "processed".
// With no record, "not seen" holds only if engram could have shown the session.
func memoryState(id string, mod time.Time, done map[string]string, queue map[string]summarize.SessionState, dir string, eng engramView) string {
	st, _ := summarize.LoadSession(dir, id)
	if q, ok := queue[id]; ok {
		st = q
	}
	_, isDone := done[id]
	switch {
	case eng.saved[id], isDone && st.Summary != "":
		return "saved"
	case st.WaitingAllow != "" && !isDone:
		return "waiting for allow"
	case st.LastError != "" && !isDone:
		return "failed (recallmem retry)"
	case st.Summary != "" && !isDone:
		return "checkpointed"
	case eng.blind(mod):
		return "unknown"
	case isDone:
		return "processed"
	}
	return "not seen"
}

func printFolderSessions(w io.Writer, on bool, folder string, found []transcripts.Found, agErr error, limit int) {
	root := transcripts.GitRoot(folder)
	type row struct {
		transcripts.Found
		kind string
	}
	var rows []row
	subagents := map[string]int{}
	seen := map[string]bool{}
	for _, f := range found {
		if k := transcripts.MatchKind(f.CWD, folder, root); k != "" && !seen[f.Agent+f.ID] {
			seen[f.Agent+f.ID] = true
			if f.Subagent {
				subagents[f.Agent]++
				continue
			}
			rows = append(rows, row{f, k})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Mod.After(rows[j].Mod) })

	eng := loadEngramView(folder)
	sp, spErr := state.StatePath()
	done, doneErr := state.LoadState(sp)
	queue := map[string]summarize.SessionState{}
	if spErr == nil {
		ws, _ := summarize.WaitingSessions(sp)
		for _, s := range ws {
			queue[s.Session] = s
		}
	}
	stateOK := spErr == nil && doneErr == nil
	dir := summarize.SessionsDirFrom(sp)

	dim := func(s string) string { return color.Paint(on, color.Dim, s) }
	fmt.Fprintf(w, "%s %s\n", color.Paint(on, color.Bold, "Sessions in"), folder)
	if root != "" && root != folder {
		fmt.Fprintf(w, "  %s\n", dim("git root "+root))
	}
	hasClaude := false
	for _, a := range agents.AgentNames {
		counts := map[string]int{}
		n := 0
		for _, r := range rows {
			if r.Agent == a {
				counts[r.kind]++
				n++
			}
		}
		hasClaude = hasClaude || (a == agents.AgentClaude && n > 0)
		var parts []string
		for _, k := range []string{"exact", "variant", "sub", "parent"} {
			if counts[k] > 0 {
				parts = append(parts, fmt.Sprintf("%s %d", k, counts[k]))
			}
		}
		line := fmt.Sprintf("%-12s %4d", a, n)
		if len(parts) > 0 {
			line += "  " + dim("("+strings.Join(parts, ", ")+")")
		}
		if subagents[a] > 0 {
			line += " " + dim(fmt.Sprintf("+%d subagent", subagents[a]))
		}
		if a == agents.AgentAntigravity && agErr != nil {
			line = fmt.Sprintf("%-12s %s", a, color.Paint(on, color.Yellow, "could not be read: "+agErr.Error()))
		}
		fmt.Fprintf(w, "  %s\n", line)
	}
	if len(rows) > 0 {
		fmt.Fprintln(w, "\nNewest")
	}
	anyUnknown := false
	defer func() {
		switch {
		case eng.err != "":
			fmt.Fprintln(w, "\nEngram could not be asked ("+eng.err+"), so saved sessions show as unknown.")
		case anyUnknown && eng.capped:
			fmt.Fprintln(w, "\nunknown: older than the newest", store.RecentFetchLimit, "rows engram returns, so it cannot be told whether they were saved.")
		}
	}()
	for i, r := range rows {
		if i == limit {
			fmt.Fprintf(w, "  +%d more (--limit %d)\n", len(rows)-limit, len(rows))
			break
		}
		memory := "unknown"
		if stateOK {
			memory = memoryState(r.ID, r.Mod, done, queue, dir, eng)
		}
		anyUnknown = anyUnknown || memory == "unknown"
		code := map[string]string{"saved": color.Green, "waiting for allow": color.Yellow, "not seen": color.Dim, "unknown": color.Yellow}[memory]
		if strings.HasPrefix(memory, "failed") {
			code = color.Red
		}
		line := fmt.Sprintf("  %-12s %s  %5s  %-36s  ", r.Agent, r.Mod.Local().Format("2006-01-02 15:04"), humanSize(r.Size), r.ID)
		if r.kind == "exact" {
			line += color.Paint(on, code, memory)
		} else { // pad before colouring so the folder column lines up
			line += color.Paint(on, code, fmt.Sprintf("%-24s", memory)) + "  " + dim(r.kind+": "+r.CWD)
		}
		fmt.Fprintln(w, line)
	}
	if !stateOK {
		fmt.Fprintln(w, "  memory state could not be read; run recallmem doctor --full")
	}
	if !hasClaude {
		fmt.Fprintln(w, "\nNo Claude sessions here. Sessions are filed under the folder the agent was started in, so check neighbouring folders, or run recallmem sessions --all.")
	}
}

func printAllFolders(w io.Writer, found []transcripts.Found, agErr error) {
	counts := map[string]map[string]int{} // normalized folder -> agent -> n
	names := map[string]map[string]int{}  // normalized folder -> spelling -> n
	seen := map[string]bool{}
	for _, f := range found {
		if f.CWD == "" || f.Subagent {
			continue
		}
		k := transcripts.NormPath(f.CWD)
		if seen[f.Agent+f.ID+k] {
			continue
		}
		seen[f.Agent+f.ID+k] = true
		if counts[k] == nil {
			counts[k], names[k] = map[string]int{}, map[string]int{}
		}
		counts[k][f.Agent]++
		names[k][f.CWD]++
	}
	total := func(k string) (n int) {
		for _, c := range counts[k] {
			n += c
		}
		return
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if total(keys[i]) != total(keys[j]) {
			return total(keys[i]) > total(keys[j])
		}
		return keys[i] < keys[j]
	})
	fmt.Fprintf(w, "%-60s", "folder")
	for _, a := range agents.AgentNames {
		fmt.Fprintf(w, " %*s", len(a), a)
	}
	fmt.Fprintln(w)
	for _, k := range keys {
		best := ""
		for n := range names[k] {
			if best == "" || names[k][n] > names[k][best] || (names[k][n] == names[k][best] && n < best) {
				best = n
			}
		}
		if len(best) > 60 {
			best = "…" + best[len(best)-59:]
		}
		fmt.Fprintf(w, "%-60s", best)
		for _, a := range agents.AgentNames {
			c := fmt.Sprint(counts[k][a])
			if a == agents.AgentAntigravity && agErr != nil {
				c = "?"
			}
			fmt.Fprintf(w, " %*s", len(a), c)
		}
		if len(names[k]) > 1 {
			fmt.Fprintf(w, "  [%d spellings]", len(names[k]))
		}
		fmt.Fprintln(w)
	}
	if agErr != nil {
		fmt.Fprintln(w, "antigravity could not be read:", agErr)
	}
}
