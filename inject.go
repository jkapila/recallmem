package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	sectionBytes       = 1200 // cap for each of the Goal and Next steps texts (not configurable)
	recentFetchLimit   = 200  // observations read from engram to find the last summary
	sessionSummaryType = "session_summary"
	trimmedMark        = "(trimmed)" // shown where a section was cut
)

// cmdInject prints the session-start context for the hook's project to stdout.
// It also writes exactly that text to the agent's last-inject file. If engram is
// down or has nothing, it prints nothing and exits 0.
func cmdInject(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("inject", flag.ContinueOnError)
	fs.SetOutput(stderr)
	agent := fs.String("agent", "", "claude or codex")
	if fs.Parse(args) != nil {
		return 0
	}
	if err := validAgent(*agent); err != nil {
		fmt.Fprintln(stderr, "recallmem inject:", err)
		return 0
	}
	h, err := readHook(stdin)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem inject:", err)
		return 0
	}
	cfg, mode := injectConfig(stderr, "recallmem inject")
	out, _, err := buildInject(newEngram(3*time.Second), h.CWD, cfg, mode, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem inject:", err)
	}
	if err := writeLastInject(*agent, out); err != nil {
		fmt.Fprintln(stderr, "recallmem inject: last-inject file:", err)
	}
	if *agent == agentAntigravity {
		// Antigravity has no SessionEnd, so the session-start sweep summarizes what finished.
		fmt.Fprint(stdout, injectJSON(out))
		launchSweep(h.CWD, stderr)
		return 0
	}
	fmt.Fprint(stdout, out)
	return 0
}

// cmdShow prints what inject would print for a directory, for a human to check.
// It does not write the last-inject file.
func cmdShow(args []string, stdout, stderr io.Writer) int {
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
	cfg := loadConfigOrDefault(stderr, "recallmem show")
	out, dropped, err := buildInject(newEngram(3*time.Second), *cwd, cfg, firstRunPreview, stderr)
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
func buildInject(eng *engram, cwd string, cfg Config, mode firstRunMode, logw io.Writer) (string, int, error) {
	project, err := eng.projectFor(cwd)
	if err != nil {
		return "", 0, err
	}
	obs, err := eng.recentObservations(project, recentFetchLimit)
	if err != nil {
		return "", 0, err
	}
	// Engram may have lost the brief (it reads only its newest rows); the local copy fills in.
	if newestBrief(obs) == "" {
		local, lerr := readLocalBrief(project)
		if len(obs) == 0 && local == "" && lerr == nil && mode != firstRunOff {
			text, err := firstRunText(project, cwd, cfg, mode, logw)
			return text, 0, err
		}
		if local != "" {
			obs = append([]observation{{Type: briefType, Content: local}}, obs...)
		}
	}
	out, dropped := renderInjectWith(obs, cfg, repoNowLine(cwd))
	return out, dropped, nil
}

// injectConfig loads the config for the inject hook. A broken config is reported and
// the defaults are used, but the first-session block is off, since its wording depends on the config.
func injectConfig(stderr io.Writer, who string) (Config, firstRunMode) {
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintln(stderr, who+": config:", err, "(using defaults)")
		return defaultConfig(), firstRunOff
	}
	warnConfig(cfg, stderr)
	return cfg, firstRunAct
}

// loadConfigOrDefault loads the config for a hook or a human command. A broken
// config is reported to stderr and the defaults are used, so inject still runs.
func loadConfigOrDefault(stderr io.Writer, who string) Config {
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintln(stderr, who+": config:", err, "(using defaults)")
		return defaultConfig()
	}
	warnConfig(cfg, stderr)
	return cfg
}

// renderInject builds "Project brief" first, then "Last session" from the newest
// session summary, then "Recent memory" from the newest observation titles
// other than summaries and the brief. Over budget, recent titles are cut first
// and "(trimmed)" marks the cut. It returns the text and the number of titles cut.
func renderInject(obs []observation, cfg Config) (string, int) {
	return renderInjectWith(obs, cfg, "")
}

// renderInjectWith is renderInject with the "Repo now" block (from repoNowLine) placed
// after the project brief. An empty repo leaves the output as renderInject's.
func renderInjectWith(obs []observation, cfg Config, repo string) (string, int) {
	var head []string // each block ends with ""
	if b := newestBrief(obs); b != "" {
		head = append(head, "## Project brief", cutBrief(demoteHeadings(stripSeen(b)), cfg.Inject.BriefBytes), "")
	}
	if repo != "" {
		head = append(head, strings.TrimSuffix(repo, "\n"), "")
	}
	for _, o := range obs {
		if o.Type != sessionSummaryType {
			continue
		}
		goal, next := summarySections(o.Content)
		if goal != "" || next != "" {
			head = append(head, "## Last session")
			if goal != "" {
				head = append(head, "### Goal", goal, "")
			}
			if next != "" {
				head = append(head, "### Next steps", next, "")
			}
		}
		break
	}
	var recent []string
	for _, o := range obs {
		if len(recent) == cfg.Inject.RecentTitles {
			break
		}
		// Summary titles are generic ("Session summary: <project>"); the newest one is shown above.
		// The brief is shown above too.
		if o.Type == sessionSummaryType || o.Type == briefType || !freshEnough(o, cfg, now()) {
			continue
		}
		recent = append(recent, memoryLine(o))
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
	return truncateBytes(s, n-len(" "+trimmedMark)) + " " + trimmedMark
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
	t := truncateBytes(s, max(n-len(mark), 0))
	if i := strings.LastIndex(t, "\n"); i > 0 {
		t = t[:i]
	}
	return t + mark
}

// summarySections returns the text of the "Goal" and "Next steps" headings
// (any casing), each trimmed to sectionBytes. A missing section is "".
func summarySections(content string) (goal, next string) {
	var name string
	var body []string
	flush := func() {
		text := cutText(strings.TrimSpace(strings.Join(body, "\n")), sectionBytes)
		switch name {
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
	return goal, next
}

// memoryLine formats one observation as "- [type] title (YYYY-MM-DD)".
// Newlines in the title are flattened so each memory stays on one line.
func memoryLine(o observation) string {
	line := fmt.Sprintf("- [%s] %s", o.Type, strings.Join(strings.Fields(o.Title), " "))
	if len(o.CreatedAt) >= 10 {
		line += " (" + o.CreatedAt[:10] + ")"
	}
	return line
}

// writeLastInject records exactly what inject printed, so a human can check it.
func writeLastInject(agent, text string) error {
	path, err := userDir("XDG_STATE_HOME", filepath.Join(".local", "state"), "recallmem", "last-inject-"+agent+".md")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0o600)
}
