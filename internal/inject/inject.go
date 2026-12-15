// Package inject builds the session-start context.
package inject

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jkapila/recallmem/internal/agents"
	"github.com/jkapila/recallmem/internal/brief"
	"github.com/jkapila/recallmem/internal/color"
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/memory"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/summarize"
	"github.com/jkapila/recallmem/internal/textcut"
)

const (
	SectionBytes = 1200        // cap for each of the Handoff, Goal and Next steps texts (not configurable)
	trimmedMark  = "(trimmed)" // shown where a section was cut

	claudeContextRunes = 9500 // Claude Code caps hook strings at 10,000 characters
	claudeNoticeRunes  = 700  // Claude Code notice shown to the user
	claudeResumeRunes  = 160  // cap on each Handoff line in that notice
	claudeGoalRunes    = 120  // cap on the Goal line in that notice
)

// CmdInject prints the session-start context for the hook's project to stdout: Claude
// Code hook JSON for claude, Antigravity's injectSteps JSON for antigravity, plain text
// otherwise. It also writes exactly the context text to the agent's last-inject file. If
// engram is down or has nothing, it prints nothing and exits 0.
func CmdInject(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("inject", flag.ContinueOnError)
	fs.SetOutput(stderr)
	agent := fs.String("agent", "", "claude or codex")
	if fs.Parse(args) != nil {
		return 0
	}
	if err := agents.ValidAgent(*agent); err != nil {
		fmt.Fprintln(stderr, "recallmem inject:", err)
		return 0
	}
	h, err := agents.ReadHook(stdin)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem inject:", err)
		return 0
	}
	cfg, mode := injectConfig(stderr, "recallmem inject")
	out, notice, _, project, err := buildInject(store.NewEngram(3*time.Second), h.CWD, cfg, mode, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem inject:", err)
	}
	if err := writeLastInject(*agent, project, out); err != nil {
		fmt.Fprintln(stderr, "recallmem inject: last-inject file:", err)
	}
	switch *agent {
	case agents.AgentAntigravity:
		// Antigravity has no SessionEnd, so the session-start sweep summarizes what finished.
		fmt.Fprint(stdout, injectJSON(out))
		summarize.LaunchSweep(h.CWD, stderr)
	case agents.AgentClaude:
		// Claude Code shows systemMessage to the user and puts additionalContext in the
		// model's context. Empty output prints nothing, and a failed marshal no partial JSON.
		if reply, jerr := claudeHookJSON(notice, out); jerr != nil {
			fmt.Fprintln(stderr, "recallmem inject:", jerr)
		} else {
			fmt.Fprint(stdout, reply)
		}
	default:
		fmt.Fprint(stdout, out)
	}
	summarize.LaunchCatchUp(h.SessionID, stderr) // sessions that ended without their end event
	return 0
}

// CmdShow prints what inject would print for a directory, for a human to check.
// It does not write the last-inject file.
func CmdShow(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cwd := fs.String("cwd", "", "directory to show (default: current directory)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *cwd == "" {
		wd, err := os.Getwd()
		if err != nil {
			fmt.Fprintln(stderr, "recallmem show:", err)
			return 1
		}
		*cwd = wd
	}
	cfg := LoadConfigOrDefault(stderr, "recallmem show")
	out, _, dropped, _, err := buildInject(store.NewEngram(3*time.Second), *cwd, cfg, firstRunPreview, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem show:", err)
		return 1
	}
	if out == "" {
		fmt.Fprintln(stderr, "recallmem show: nothing to inject for", *cwd)
	}
	fmt.Fprint(stdout, out)
	// Budget line last, so a person can see what was cut. Tokens are estimated at 4 bytes each.
	drop := "none"
	if dropped > 0 {
		drop = fmt.Sprintf("%d recent titles", dropped)
	}
	fmt.Fprintf(stderr, "~%d tokens (%d bytes) injected; dropped: %s\n", len(out)/4, len(out), drop)
	return 0
}

// buildInject asks engram for the project of cwd and renders the session-start
// text. It also returns Claude's one-line notice for that text and how many recent
// titles were cut to fit the budget. A project with no observations and no local
// brief is new: it gets the first-session block.
func buildInject(eng store.Store, cwd string, cfg config.Config, mode firstRunMode, logw io.Writer) (string, string, int, string, error) {
	project, source, err := eng.ProjectInfo(cwd)
	if err != nil {
		return "", "", 0, project, err
	}
	warn, unsaved := UnsavedLine(project)
	var obs []store.Observation
	offline := source == store.SourceLocal
	localBrief := false
	if offline {
		obs = localLastSession(project)
	} else if obs, err = eng.RecentObservations(project, store.RecentFetchLimit); err != nil {
		return "", "", 0, project, err
	}
	// Engram may have lost the brief (it reads only its newest rows); the local copy fills in.
	if brief.NewestBrief(obs) == "" {
		local, lerr := brief.ReadLocalBrief(project)
		if !offline && len(obs) == 0 && local == "" && lerr == nil && mode != firstRunOff {
			text, err := firstRunText(project, cwd, cfg, mode, logw)
			text = withLine(text, warn)
			return text, claudeNotice(nil, text, unsaved), 0, project, err
		}
		if local != "" {
			localBrief = true
			obs = append([]store.Observation{{Type: store.BriefType, Content: local}}, obs...)
		}
	}
	mem, merr := memory.Current(project)
	if merr != nil {
		fmt.Fprintf(logw, "recallmem: inject: memory not read: %v\n", merr)
	}
	out, dropped := renderInjectMem(obs, cfg, RepoNowLine(cwd), project, mem)
	if offline && out != "" {
		line := OfflineLine
		if len(obs) == 0 && len(mem) == 0 && !localBrief {
			line = OfflineNoCopiesLine
		}
		out = line + "\n\n" + out
	}
	out = withLine(out, warn)
	return out, claudeNotice(obs, out, unsaved), dropped, project, nil
}

// withLine adds line as a last block of text. An empty line leaves text as it is.
func withLine(text, line string) string {
	if line == "" {
		return text
	}
	if text == "" {
		return line + "\n"
	}
	return strings.TrimSuffix(text, "\n") + "\n\n" + line + "\n"
}

// UnsavedCounts counts the unfinished sessions of project that wait for consent or
// whose last attempt failed. An empty project counts every session.
func UnsavedCounts(ws []summarize.SessionState, project string) (waiting, failed int) {
	for _, st := range ws {
		// Only local fields: inject must not ask engram once per session file.
		if project != "" && st.Project != project && st.WaitingAllow != project {
			continue
		}
		if st.WaitingAllow != "" {
			waiting++
		} else {
			failed++
		}
	}
	return waiting, failed
}

// UnsavedLine is the one-line warning about sessions of project that were not saved,
// and how many there are. Nothing to report gives "" and 0.
func UnsavedLine(project string) (string, int) {
	sp, err := state.StatePath()
	if err != nil {
		return "", 0
	}
	ws, _ := summarize.WaitingSessions(sp)
	waiting, failed := UnsavedCounts(ws, project)
	if waiting+failed == 0 {
		return "", 0
	}
	var why []string
	if waiting > 0 {
		why = append(why, fmt.Sprintf("%d waiting for consent: run recallmem allow %s", waiting, project))
	}
	if failed > 0 {
		why = append(why, fmt.Sprintf("%d failed: run recallmem retry", failed))
	}
	return fmt.Sprintf("RecallMem: %d sessions not saved (%s)", waiting+failed, strings.Join(why, "; ")), waiting + failed
}

// LatestSummaryAge is how long ago the newest session summary in obs ended, as "2h ago".
func LatestSummaryAge(obs []store.Observation) (string, bool) {
	o, ok := latestSessionSummary(obs)
	if !ok {
		return "", false
	}
	at, ok := summaryEnded(o)
	if !ok {
		return "", false
	}
	return ago(state.Now().Sub(at)), true
}

// injectConfig loads the config for the inject hook. A broken config is reported and
// the defaults are used, but the first-session block is off, since its wording depends on the config.
func injectConfig(stderr io.Writer, who string) (config.Config, firstRunMode) {
	cfg, err := config.LoadConfig()
	if err != nil {
		fmt.Fprintln(stderr, who+": config:", err, "(using defaults)")
		return config.DefaultConfig(), firstRunOff
	}
	config.WarnConfig(cfg, stderr)
	return cfg, firstRunAct
}

// LoadConfigOrDefault loads the config for a hook or a human command. A broken
// config is reported to stderr and the defaults are used, so inject still runs.
func LoadConfigOrDefault(stderr io.Writer, who string) config.Config {
	cfg, err := config.LoadConfig()
	if err != nil {
		fmt.Fprintln(stderr, who+": config:", err, "(using defaults)")
		return config.DefaultConfig()
	}
	config.WarnConfig(cfg, stderr)
	return cfg
}

// RenderInject builds "Project brief" first, then "Last session" from the session
// summary with the latest Ended time (or observation time), then "Recent memory" from
// the newest observation titles other than summaries and the brief. Over budget, recent
// titles are cut first and "(trimmed)" marks the cut.
func RenderInject(obs []store.Observation, cfg config.Config) (string, int) {
	return renderInjectWith(obs, cfg, "")
}

// renderInjectWith is renderInject with the "Repo now" block (from repoNowLine) placed
// after the project brief. An empty repo leaves the output as renderInject's.
func renderInjectWith(obs []store.Observation, cfg config.Config, repo string) (string, int) {
	return renderInjectMem(obs, cfg, repo, "", nil)
}

// renderInjectMem is renderInjectWith plus the saved memory items of the project: a Memory
// block first (cut only by inject.memory_bytes) and a newer saved handoff in Last session.
func renderInjectMem(obs []store.Observation, cfg config.Config, repo, project string, mem []memory.Item) (string, int) {
	var head []string // each block ends with ""
	head = append(head, memoryBlock(project, mem, cfg.Inject.MemoryBytes)...)
	if b := brief.NewestBrief(obs); b != "" {
		head = append(head, "## Project brief", cutBrief(demoteHeadings(brief.StripSeen(b)), cfg.Inject.BriefBytes), "")
	}
	if repo != "" {
		head = append(head, strings.TrimSuffix(repo, "\n"), "")
	}
	o, haveSummary := latestSessionSummary(obs)
	var handoff, goal, next string
	if haveSummary {
		handoff, goal, next = SummarySections(o.Content)
	}
	saved := newerHandoff(mem, o, haveSummary)
	if saved != nil || handoff != "" || goal != "" || next != "" {
		{
			head = append(head, "## Last session")
			if saved != nil {
				head = append(head, "### Handoff (saved by agent, "+saved.Since+")", saved.Value, "")
			}
			if handoff != "" {
				head = append(head, "### Handoff", handoff, "")
			}
			if goal != "" {
				head = append(head, "### Goal", goal, "")
			}
			if next != "" {
				head = append(head, "### Next steps", next, "")
			}
		}
	}
	var recent []string
	for _, o := range obs {
		if len(recent) == cfg.Inject.RecentTitles {
			break
		}
		// Summary titles are generic ("Session summary: <project>"); the newest one is shown above.
		// The brief is shown above too.
		if o.Type == store.SessionSummaryType || o.Type == store.BriefType || o.Type == store.MemoryType || !brief.FreshEnough(o, cfg, state.Now()) {
			continue
		}
		recent = append(recent, MemoryLine(o))
	}
	if len(recent) == 0 {
		for len(head) > 0 && head[len(head)-1] == "" {
			head = head[:len(head)-1]
		}
		return joinBlocks(head), 0
	}
	// The head is capped on its own (under 4 KB), so only Recent memory is cut.
	text := joinBlocks(head) + "## Recent memory\n"
	full := text
	for _, r := range recent {
		full += r + "\n"
	}
	if len(full) <= cfg.Inject.MaxBytes {
		return full, 0
	}
	kept, n := text, 0
	for n < len(recent) && len(kept)+len(recent[n])+1+len(trimmedMark)+1 <= cfg.Inject.MaxBytes {
		kept += recent[n] + "\n"
		n++
	}
	return kept + trimmedMark + "\n", len(recent) - n
}

func latestSessionSummary(obs []store.Observation) (store.Observation, bool) {
	var latest store.Observation
	var latestAt time.Time
	haveSummary, haveTime := false, false
	for _, o := range obs {
		if o.Type != store.SessionSummaryType {
			continue
		}
		if !haveSummary {
			latest, haveSummary = o, true
		}
		if at, ok := summaryEnded(o); ok && (!haveTime || at.After(latestAt)) {
			latest, latestAt, haveTime = o, at, true
		}
	}
	return latest, haveSummary
}

// summaryEnded is when the session ended: the summary's "Ended:" line, or its
// creation time when that line is missing.
func summaryEnded(o store.Observation) (time.Time, bool) {
	if at, ok := summaryEndedAt(o.Content); ok {
		return at, true
	}
	return observationTime(o.CreatedAt)
}

func summaryEndedAt(content string) (time.Time, bool) {
	line, _, _ := strings.Cut(content, "\n")
	const prefix = "Ended: "
	if !strings.HasPrefix(line, prefix) {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, strings.TrimPrefix(line, prefix))
	return at, err == nil
}

func observationTime(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	for _, layout := range []string{time.RFC3339Nano, time.DateTime, "2006-01-02"} {
		at, err := time.Parse(layout, value)
		if err == nil {
			return at, true
		}
	}
	return time.Time{}, false
}

// joinBlocks joins lines with newlines and ends with one newline. A "" line
// makes a blank line between blocks.
func joinBlocks(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// cutText cuts s to n bytes and adds " (trimmed)" at the cut. It never splits a character.
func cutText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return textcut.TruncateBytes(s, n-len(" "+trimmedMark)) + " " + trimmedMark
}

// demoteHeadings turns each "## X" line of a brief into "### X", so the brief sits
// under the "## Project brief" heading. Last session needs no change: its headings are
// already "###" and summarySections never keeps a "#" line as text.
func demoteHeadings(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "## ") {
			lines[i] = "#" + l
		}
	}
	return strings.Join(lines, "\n")
}

// briefItem is one bullet (with its continuation lines) or one run of plain text.
type briefItem struct {
	text string
	kept bool
}

type briefSection struct {
	head  string // "### Name" line; "" for the text before the first heading
	name  string // lower-case name
	items []*briefItem
}

// briefRank orders the sections that are filled by budget; 0 means always kept whole.
func briefRank(name string) int {
	switch name {
	case "", "overall goal", "goal", "decisions", "decision":
		return 0
	case "current state":
		return 1
	case "pitfalls":
		return 2
	case "open ideas":
		return 3
	}
	return 4
}

func renderBrief(secs []*briefSection) string {
	var out []string
	for _, sec := range secs {
		var lines []string
		for _, it := range sec.items {
			if it.kept {
				lines = append(lines, it.text)
			}
		}
		if len(lines) == 0 {
			continue
		}
		if sec.head != "" {
			lines = append([]string{sec.head}, lines...)
		}
		out = append(out, strings.Join(lines, "\n"))
	}
	return strings.Join(out, "\n\n")
}

// cutBrief fits a brief to n bytes for injection, section by section. Overall goal and
// Decisions stay whole; the rest is filled with whole bullets (Current state, Pitfalls,
// Open ideas, other sections; top bullets first). Dropped bullets are listed in a final
// "(dropped: ...)" line. A brief within n comes back unchanged.
func cutBrief(s string, n int) string {
	if len(s) <= n {
		return s
	}
	secs := []*briefSection{{}}
	for _, line := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		cur := secs[len(secs)-1]
		switch {
		case strings.HasPrefix(line, "### "):
			secs = append(secs, &briefSection{head: line, name: strings.ToLower(strings.TrimSpace(line[4:]))})
		case strings.TrimSpace(line) == "":
		case strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") || len(cur.items) == 0:
			cur.items = append(cur.items, &briefItem{text: line})
		default:
			cur.items[len(cur.items)-1].text += "\n" + line
		}
	}
	if len(secs) == 1 { // no headings: nothing to prioritise, cut blindly
		mark := "\n" + trimmedMark
		t := textcut.TruncateBytes(s, max(n-len(mark), 0))
		if i := strings.LastIndex(t, "\n"); i > 0 {
			t = t[:i]
		}
		return t + mark
	}
	for _, sec := range secs {
		if briefRank(sec.name) == 0 {
			for _, it := range sec.items {
				it.kept = true
			}
		}
	}
	const dropCap = 300
	limit := n - dropCap - 2 // the tail joins with "\n\n"
	for rank := 1; rank <= 4; rank++ {
		for _, sec := range secs {
			if briefRank(sec.name) != rank {
				continue
			}
			for _, it := range sec.items {
				it.kept = true
				if len(renderBrief(secs)) > limit {
					it.kept = false
					break // keep a top-down prefix per section
				}
			}
		}
	}
	var dropped []string
	for _, sec := range secs {
		for _, it := range sec.items {
			if !it.kept {
				w := strings.Fields(strings.TrimLeft(it.text, "-* "))
				if len(w) > 5 {
					w = w[:5]
				}
				name := strings.TrimSpace(strings.TrimPrefix(sec.head, "### "))
				dropped = append(dropped, fmt.Sprintf("%s: %q", name, strings.Join(w, " ")+"…"))
			}
		}
	}
	out := renderBrief(secs)
	if len(dropped) == 0 {
		return out
	}
	const tail = "; full: recallmem brief)"
	line := "(dropped: "
	for i, d := range dropped {
		more := fmt.Sprintf(", +%d more", len(dropped)-i)
		sep := ", "
		if i == 0 {
			sep = ""
		}
		if len(line)+len(sep)+len(d)+len(more)+len(tail) > dropCap && i < len(dropped) {
			if i == 0 {
				line += fmt.Sprintf("+%d more", len(dropped))
			} else {
				line += more
			}
			break
		}
		line += sep + d
	}
	if out == "" {
		return line + tail
	}
	return out + "\n\n" + line + tail
}

// SummarySections returns the text of the "Handoff", "Goal" and "Next steps" headings
// (any casing), each trimmed to sectionBytes. A missing section is "".
func SummarySections(content string) (handoff, goal, next string) {
	var name string
	var body []string
	flush := func() {
		text := cutText(strings.TrimSpace(strings.Join(body, "\n")), SectionBytes)
		switch name {
		case "handoff":
			handoff = text
		case "goal":
			goal = text
		case "next steps":
			next = text
		}
		body = nil
	}
	for _, line := range strings.Split(content, "\n") {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "#") {
			flush()
			name = strings.ToLower(strings.TrimSpace(strings.TrimLeft(t, "#")))
			continue
		}
		body = append(body, line)
	}
	flush()
	return handoff, goal, next
}

// handoffLine returns the text following label in a Handoff section.
func handoffLine(handoff, label string) string {
	prefix := label + ":"
	for _, line := range strings.Split(handoff, "\n") {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), prefix); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// ResumeLine returns the text following "Resume with:" in a Handoff section.
func ResumeLine(handoff string) string {
	return handoffLine(handoff, "Resume with")
}

// claudeNotice builds the multi-line notice Claude Code shows to the user while the full
// text goes to the model's context. Missing parts are dropped; with no parts at all the
// notice reports how much memory was loaded. The complete notice is capped at 700 runes.
func claudeNotice(obs []store.Observation, out string, unsaved int) string {
	var parts []string
	if b := brief.NewestBrief(obs); b != "" {
		parts = append(parts, fmt.Sprintf("brief %.1f KB", float64(len(b))/1024))
	}
	var details []string
	colors := os.Getenv("NO_COLOR") == ""
	if o, ok := latestSessionSummary(obs); ok {
		part := "last session"
		if id := summaryShortID(o.Title); id != "" {
			part += " " + id
		}
		if at, ok := summaryEnded(o); ok {
			part += " (ended " + ago(state.Now().Sub(at)) + ")"
		}
		parts = append(parts, part)
		handoff, goal, _ := SummarySections(o.Content)
		formatLabel := func(text, code string) string {
			padding := strings.Repeat(" ", 13-len(text))
			return color.Paint(colors, code, text) + padding
		}
		for _, item := range []struct{ label, value, color string }{
			{"Resume", handoffLine(handoff, "Resume with"), color.Magenta},
			{"Check first", handoffLine(handoff, "Check first"), color.Yellow},
		} {
			if item.value != "" {
				details = append(details, "  "+formatLabel(item.label+":", item.color)+CutRunes(item.value, claudeResumeRunes))
			}
		}
		goal = strings.TrimSpace(strings.SplitN(goal, "\n", 2)[0])
		if goal != "" {
			details = append(details, "  "+formatLabel("Goal:", color.Green)+CutRunes(goal, claudeGoalRunes))
		}
	}
	if unsaved > 0 {
		parts = append(parts, fmt.Sprintf("not saved: %d", unsaved))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("RecallMem: %.1f KB of project memory loaded", float64(len(out))/1024)
	}
	header := "RecallMem · " + strings.Join(parts, " · ")
	header = color.Paint(colors, color.Bold, "RecallMem") + strings.TrimPrefix(header, "RecallMem")
	lines := []string{header}
	if len(details) > 0 {
		lines = append(lines, "")
		lines = append(lines, details...)
	}
	notice := strings.Join(lines, "\n")
	// The capped values plus fixed header fit within 700 runes; retain a safe plain cap.
	if len([]rune(notice)) > claudeNoticeRunes {
		return CutRunes(notice, claudeNoticeRunes)
	}
	return notice
}

// summaryShortID is the session id in a "Session summary 01a240e9" title, or ""
// for older titles ("Session summary: <project>") that name no session.
func summaryShortID(title string) string {
	rest, ok := strings.CutPrefix(title, "Session summary ")
	if !ok {
		return ""
	}
	rest = strings.TrimSpace(rest)
	if rest == "" || strings.ContainsAny(rest, " \t:") {
		return ""
	}
	return rest
}

// ago formats an age for the notice: "2h ago".
func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	default:
		return fmt.Sprintf("%dd ago", int(d/(24*time.Hour)))
	}
}

// MemoryLine formats one observation as "- [type] title (YYYY-MM-DD)".
// Newlines in the title are flattened so each memory stays on one line.
func MemoryLine(o store.Observation) string {
	line := fmt.Sprintf("- [%s] %s", o.Type, strings.Join(strings.Fields(o.Title), " "))
	if len(o.CreatedAt) >= 10 {
		line += " (" + o.CreatedAt[:10] + ")"
	}
	return line
}

// projectMark is the first line of the global last-inject file; status reads it back.
const projectMark = "<!-- recallmem project: "

// writeLastInject records the session-start text, so a human can check it. The global file
// starts with a project comment line; last-inject-<agent>-<project>.md holds the plain text.
func writeLastInject(agent, project, text string) error {
	path, err := config.UserDir("XDG_STATE_HOME", filepath.Join(".local", "state"), "recallmem", "last-inject-"+agent+".md")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	global := text
	if project != "" {
		global = projectMark + strings.ReplaceAll(project, "\n", " ") + " -->\n" + text
		per := filepath.Join(filepath.Dir(path), "last-inject-"+agent+"-"+memory.FileName(project))
		if err := config.WriteFileAtomic(per, []byte(text), 0o600); err != nil {
			return err
		}
	}
	return config.WriteFileAtomic(path, []byte(global), 0o600)
}

// LastInject describes the newest inject of agent for project: when, and for which project
// when that is not project. It returns ok false when the agent never injected.
func LastInject(agent, project string) (at time.Time, other string, unknown, ok bool) {
	path, err := config.UserDir("XDG_STATE_HOME", filepath.Join(".local", "state"), "recallmem", "last-inject-"+agent+".md")
	if err != nil {
		return
	}
	if project != "" {
		if fi, err := os.Stat(filepath.Join(filepath.Dir(path), "last-inject-"+agent+"-"+memory.FileName(project))); err == nil {
			return fi.ModTime(), "", false, true
		}
	}
	fi, err := os.Stat(path)
	if err != nil {
		return
	}
	at, ok = fi.ModTime(), true
	if project == "" {
		return
	}
	b, _ := os.ReadFile(path)
	first, _, _ := strings.Cut(string(b), "\n")
	if p, found := strings.CutPrefix(first, projectMark); found && strings.HasSuffix(p, " -->") {
		if p = strings.TrimSuffix(p, " -->"); p != project {
			other = p
		}
	} else {
		unknown = true
	}
	return
}

// injectJSON wraps the session-start text in Antigravity's SessionStart reply:
// {"injectSteps":[{"systemMessage":{"systemMessage":"<text>"}}]}. Empty text gives {}.
func injectJSON(text string) string {
	if text == "" {
		return "{}"
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(map[string]any{
		"injectSteps": []any{map[string]any{"systemMessage": map[string]any{"systemMessage": text}}},
	})
	if err != nil {
		return "{}"
	}
	return buf.String()
}

// claudeHookJSON wraps the session-start text in Claude Code's SessionStart reply:
// {"systemMessage":"<notice>","hookSpecificOutput":{"hookEventName":"SessionStart",
// "additionalContext":"<text>"}}. The context is cut to claudeContextRunes characters.
// Empty text gives "" and no reply. The reply is always built with encoding/json:
// Claude Code drops output that starts with "{" and does not parse.
func claudeHookJSON(notice, text string) (string, error) {
	if text == "" {
		return "", nil
	}
	type hookSpecificOutput struct {
		HookEventName     string `json:"hookEventName"`
		AdditionalContext string `json:"additionalContext"`
	}
	type reply struct {
		SystemMessage      string             `json:"systemMessage"`
		HookSpecificOutput hookSpecificOutput `json:"hookSpecificOutput"`
	}
	data, err := json.Marshal(reply{
		SystemMessage: notice,
		HookSpecificOutput: hookSpecificOutput{
			HookEventName:     "SessionStart",
			AdditionalContext: cutRunesMarked(text, claudeContextRunes),
		},
	})
	if err != nil {
		return "", err
	}
	return string(data) + "\n", nil
}

// cutRunesMarked cuts s to n characters, keeping the head, and marks the cut.
func cutRunesMarked(s string, n int) string {
	if r := []rune(s); len(r) <= n {
		return s
	}
	return CutRunes(s, n-len(trimmedMark)-1) + " " + trimmedMark
}

const memoryRule = `Save: end a reply with "remember: [fact|decision|user] key: value" when the user states one.`

// memoryBlock is the "## Memory" block: user items, then project items, as file lines,
// up to ceiling bytes of items. Keys that no longer fit are listed. No items, no block.
func memoryBlock(project string, items []memory.Item, ceiling int) []string {
	var user, rest []memory.Item
	for _, it := range items {
		switch it.Kind {
		case "handoff": // shown in Last session when newer than the summary
		case "user":
			user = append(user, it)
		default:
			rest = append(rest, it)
		}
	}
	items = append(user, rest...)
	if len(items) == 0 {
		return nil
	}
	out := []string{"## Memory", memoryRule}
	size, i := 0, 0
	for ; i < len(items); i++ {
		line := memory.Format(items[i])
		if size+len(line)+1 > ceiling {
			break
		}
		out = append(out, line)
		size += len(line) + 1
	}
	if i < len(items) {
		var hidden []string
		for _, it := range items[i:] {
			k := it.Key
			if k == "" {
				k = cutText(it.Value, 20)
			}
			hidden = append(hidden, k)
		}
		path, _ := memory.File(project)
		out = append(out, "(not shown: "+strings.Join(hidden, ", ")+"; see "+path+")")
	}
	return append(out, "")
}

// newerHandoff is the newest saved handoff item when no session summary exists or it
// was saved on or after the day the latest summary ended.
func newerHandoff(items []memory.Item, latest store.Observation, haveSummary bool) *memory.Item {
	var best *memory.Item
	for i := range items {
		if items[i].Kind == "handoff" && items[i].Since != "" && (best == nil || items[i].Since >= best.Since) {
			best = &items[i]
		}
	}
	if best == nil {
		return nil
	}
	if at, ok := summaryEnded(latest); haveSummary && ok && best.Since < at.UTC().Format("2006-01-02") {
		return nil
	}
	return best
}

// OfflineLine tops output built from local copies because engram could not be reached.
const OfflineLine = "(offline: engram unreachable; local copies)"

// OfflineNoCopiesLine is the offline line when no local copy could be read either; the
// shell may be sandboxed.
const OfflineNoCopiesLine = "(offline: engram unreachable; no local copies readable here)"

// localLastSession is the newest local session state of project that has a summary, as a
// session_summary observation. A state matches by its Project, or by its CWD resolving to project.
func localLastSession(project string) []store.Observation {
	dir, err := summarize.SessionsDir()
	if err != nil {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	var best summarize.SessionState
	for _, f := range files {
		data, err := os.ReadFile(f)
		var st summarize.SessionState
		if err != nil || json.Unmarshal(data, &st) != nil || strings.TrimSpace(st.Summary) == "" {
			continue
		}
		if st.Project != project && (st.Project != "" || store.LocalProject(st.CWD) != project) {
			continue
		}
		if best.Summary == "" || st.Checkpointed > best.Checkpointed { // RFC 3339 strings sort by time
			best = st
		}
	}
	if best.Summary == "" {
		return nil
	}
	return []store.Observation{{Type: store.SessionSummaryType, Content: best.Summary, CreatedAt: best.Checkpointed}}
}
