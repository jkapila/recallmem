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
	injectBytes        = 6000 // total cap, about 1.5k tokens
	sectionBytes       = 1200 // cap for each of the Goal and Next steps texts
	recentMemoryCount  = 15   // observation titles listed under "Recent memory"
	recentFetchLimit   = 200  // observations read from engram to find the last summary
	sessionSummaryType = "session_summary"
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
	out, err := buildInject(newEngram(3*time.Second), h.CWD)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem inject:", err)
	}
	if err := writeLastInject(*agent, out); err != nil {
		fmt.Fprintln(stderr, "recallmem inject: last-inject file:", err)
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
	out, err := buildInject(newEngram(3*time.Second), *cwd)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem show:", err)
		return 1
	}
	if out == "" {
		fmt.Fprintln(stderr, "recallmem show: nothing to inject for", *cwd)
		return 0
	}
	fmt.Fprint(stdout, out)
	return 0
}

// buildInject asks engram for the project of cwd and renders the session-start text.
func buildInject(eng *engram, cwd string) (string, error) {
	project, err := eng.projectFor(cwd)
	if err != nil {
		return "", err
	}
	obs, err := eng.recentObservations(project, recentFetchLimit)
	if err != nil {
		return "", err
	}
	return renderInject(obs), nil
}

// renderInject builds "Project brief" first, then "Last session" from the newest
// session summary, then "Recent memory" from the newest observation titles
// other than summaries and the brief. Over budget, recent titles go first.
func renderInject(obs []observation) string {
	var lines []string
	if b := newestBrief(obs); b != "" {
		lines = append(lines, "## Project brief", truncateBytes(b, briefBytes), "")
	}
	for _, o := range obs {
		if o.Type != sessionSummaryType {
			continue
		}
		goal, next := summarySections(o.Content)
		if goal != "" || next != "" {
			lines = append(lines, "## Last session")
			if goal != "" {
				lines = append(lines, "### Goal", goal, "")
			}
			if next != "" {
				lines = append(lines, "### Next steps", next, "")
			}
		}
		break
	}
	var recent []string
	for _, o := range obs {
		if len(recent) == recentMemoryCount {
			break
		}
		// Summary titles are generic ("Session summary: <project>"); the newest one is shown above.
		// The brief is shown above too.
		if o.Type == sessionSummaryType || o.Type == briefType {
			continue
		}
		recent = append(recent, memoryLine(o))
	}
	if len(recent) > 0 {
		lines = append(lines, "## Recent memory")
		lines = append(lines, recent...)
	}
	return capLines(lines, injectBytes)
}

// summarySections returns the text of the "Goal" and "Next steps" headings
// (any casing), each trimmed to sectionBytes. A missing section is "".
func summarySections(content string) (goal, next string) {
	var name string
	var body []string
	flush := func() {
		text := truncateBytes(strings.TrimSpace(strings.Join(body, "\n")), sectionBytes)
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

// capLines drops whole trailing lines until the text fits in limit bytes, then
// returns it with a final newline. It returns "" when there are no lines left.
func capLines(lines []string, limit int) string {
	size := func(ls []string) int {
		n := 0
		for _, l := range ls {
			n += len(l) + 1
		}
		return n
	}
	for len(lines) > 0 && size(lines) > limit {
		lines = lines[:len(lines)-1]
	}
	// A heading whose body was cut is dropped with it.
	for len(lines) > 0 && (lines[len(lines)-1] == "" || strings.HasPrefix(lines[len(lines)-1], "#")) {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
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
