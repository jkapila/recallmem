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
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/summarize"
	"github.com/jkapila/recallmem/internal/textcut"
)

const (
	SectionBytes = 1200        // cap for each of the Handoff, Goal and Next steps texts (not configurable)
	trimmedMark  = "(trimmed)" // shown where a section was cut
)

// CmdInject prints the session-start context for the hook's project to stdout.
// It also writes exactly that text to the agent's last-inject file. If engram is
// down or has nothing, it prints nothing and exits 0.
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
	out, _, err := buildInject(store.NewEngram(3*time.Second), h.CWD, cfg, mode, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem inject:", err)
	}
	if err := writeLastInject(*agent, out); err != nil {
		fmt.Fprintln(stderr, "recallmem inject: last-inject file:", err)
	}
	if *agent == agents.AgentAntigravity {
		// Antigravity has no SessionEnd, so the session-start sweep summarizes what finished.
		fmt.Fprint(stdout, injectJSON(out))
		summarize.LaunchSweep(h.CWD, stderr)
		summarize.LaunchCatchUp(h.SessionID, stderr)
		return 0
	}
	fmt.Fprint(stdout, out)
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
	out, dropped, err := buildInject(store.NewEngram(3*time.Second), *cwd, cfg, firstRunPreview, stderr)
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
// text. It also returns how many recent titles were cut to fit the budget. A project
// with no observations and no local brief is new: it gets the first-session block.
func buildInject(eng store.Store, cwd string, cfg config.Config, mode firstRunMode, logw io.Writer) (string, int, error) {
	project, err := eng.ProjectFor(cwd)
	if err != nil {
		return "", 0, err
	}
	obs, err := eng.RecentObservations(project, store.RecentFetchLimit)
	if err != nil {
		return "", 0, err
	}
	// Engram may have lost the brief (it reads only its newest rows); the local copy fills in.
	if brief.NewestBrief(obs) == "" {
		local, lerr := brief.ReadLocalBrief(project)
		if len(obs) == 0 && local == "" && lerr == nil && mode != firstRunOff {
			text, err := firstRunText(project, cwd, cfg, mode, logw)
			return text, 0, err
		}
		if local != "" {
			obs = append([]store.Observation{{Type: store.BriefType, Content: local}}, obs...)
		}
	}
	out, dropped := renderInjectWith(obs, cfg, RepoNowLine(cwd))
	return out, dropped, nil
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
	var head []string // each block ends with ""
	if b := brief.NewestBrief(obs); b != "" {
		head = append(head, "## Project brief", cutBrief(demoteHeadings(brief.StripSeen(b)), cfg.Inject.BriefBytes), "")
	}
	if repo != "" {
		head = append(head, strings.TrimSuffix(repo, "\n"), "")
	}
	if o, ok := latestSessionSummary(obs); ok {
		handoff, goal, next := SummarySections(o.Content)
		if handoff != "" || goal != "" || next != "" {
			head = append(head, "## Last session")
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
		if o.Type == store.SessionSummaryType || o.Type == store.BriefType || !brief.FreshEnough(o, cfg, state.Now()) {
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
		at, ok := summaryEndedAt(o.Content)
		if !ok {
			at, ok = observationTime(o.CreatedAt)
		}
		if ok && (!haveTime || at.After(latestAt)) {
			latest, latestAt, haveTime = o, at, true
		}
	}
	return latest, haveSummary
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

// cutBrief fits a brief to n bytes for injection. It cuts at a bullet boundary and
// ends with "(trimmed)" on its own line.
func cutBrief(s string, n int) string {
	if len(s) <= n {
		return s
	}
	mark := "\n" + trimmedMark
	t := textcut.TruncateBytes(s, max(n-len(mark), 0))
	if i := strings.LastIndex(t, "\n"); i > 0 {
		t = t[:i]
	}
	return t + mark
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

// ResumeLine returns the text following "Resume with:" in a Handoff section.
func ResumeLine(handoff string) string {
	for _, line := range strings.Split(handoff, "\n") {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "Resume with:"); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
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

// writeLastInject records exactly what inject printed, so a human can check it.
func writeLastInject(agent, text string) error {
	path, err := config.UserDir("XDG_STATE_HOME", filepath.Join(".local", "state"), "recallmem", "last-inject-"+agent+".md")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0o600)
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
