package brief

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/textcut"
	"github.com/jkapila/recallmem/internal/transcripts"
)

// The starter brief gives a new, allowed project a first brief built from its own docs,
// so the first summary has something to merge into. inject starts `starter-run` detached,
// once per project, and the run saves the brief the same way a summary does.

// StarterBytes caps the doc text sent to the brief model, across all files.
const StarterBytes = 8000

// starterDocNames are read in this order, from the git root.
var starterDocNames = []string{"README.md", "AGENTS.md", "CLAUDE.md"}

// StartStarter starts starter-run detached. A variable so tests can stub the launch.
var StartStarter = state.StartDetached

// GitRootOr walks up from cwd to the folder that holds .git (a folder or, for a worktree,
// a file). Without one it returns cwd. It does not run git.
func GitRootOr(cwd string) string {
	if cwd == "" {
		return ""
	}
	dir := filepath.Clean(cwd)
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return cwd
		}
		dir = parent
	}
}

// StarterDocs lists the doc files that exist in root, in starterDocNames order.
func StarterDocs(root string) []string {
	if root == "" {
		return nil
	}
	var out []string
	for _, name := range starterDocNames {
		if fi, err := os.Stat(filepath.Join(root, name)); err == nil && fi.Mode().IsRegular() {
			out = append(out, name)
		}
	}
	return out
}

// StarterInput reads the docs in root into one text of at most StarterBytes, cut at a
// line. <private> spans are removed from each file first, as they are from transcripts.
// It returns the text and the names of the files read.
func StarterInput(root string) (string, []string, error) {
	return starterDocsText(root, StarterBytes)
}

func starterDocsText(root string, limit int) (string, []string, error) {
	var b strings.Builder
	var used []string
	for _, name := range StarterDocs(root) {
		if b.Len() >= limit {
			break
		}
		f, err := os.Open(filepath.Join(root, name))
		if err != nil {
			return "", nil, err
		}
		data, err := io.ReadAll(io.LimitReader(f, int64(limit)))
		f.Close()
		if err != nil {
			return "", nil, err
		}
		text := strings.TrimSpace(transcripts.PrivateRe.ReplaceAllString(string(data), ""))
		if text == "" {
			continue
		}
		b.WriteString("### " + name + "\n" + text + "\n\n")
		used = append(used, name)
	}
	s := b.String()
	if len(s) > limit {
		s = textcut.TruncateBytes(s, limit)
		if i := strings.LastIndex(s, "\n"); i > 0 {
			s = s[:i]
		}
	}
	return strings.TrimSpace(s), used, nil
}

// starterWrapBytes leaves room for the labels around the starter input.
const starterWrapBytes = 400

// starterHistory renders past sessions of cwd, newest first, into at most budget bytes.
// Each session is cut (start and end kept) to half the budget, so one long session cannot
// take it all; a session that no longer fits is dropped, oldest first. <private> spans
// are removed before anything is counted. The log line has names and counts only.
func starterHistory(cwd string, count, budget int, logw io.Writer) (string, map[string]int) {
	sessions := transcripts.SessionsFor(cwd, count)
	var b strings.Builder
	perAgent := map[string]int{}
	private, cut, dropped := 0, 0, 0
	for _, s := range sessions {
		f, err := os.Open(s.Path)
		if err != nil {
			continue
		}
		turns, err := transcripts.ParseTranscript(s.Agent, f)
		f.Close()
		if err != nil {
			continue
		}
		turns, n := transcripts.HidePrivate(turns)
		private += n
		text := strings.TrimSpace(transcripts.RenderTurns(turns))
		if text == "" {
			continue
		}
		head := "--- past session (" + s.Agent + ", " + s.Mod.UTC().Format("2006-01-02") + ") ---\n"
		room := budget - b.Len() - len(head) - 1
		if room < 500 {
			dropped++
			continue
		}
		if limit := min(room, budget/2); len(text) > limit {
			text = textcut.HeadTail(text, limit)
			cut++
		}
		b.WriteString(head + text + "\n")
		perAgent[s.Agent]++
	}
	line := fmt.Sprintf("recallmem: starter history: %d of %d sessions used (%s), %d bytes; cut %d, dropped %d, private spans removed %d\n",
		starterHistoryCount(perAgent), len(sessions), formatStarterAgents(perAgent), b.Len(), cut, dropped, private)
	writeStarterLogLine(logw, line)
	return b.String(), perAgent
}

func writeStarterLogLine(logw io.Writer, line string) {
	fmt.Fprint(logw, line)
	logPath, err := state.SummarizeLogPath()
	if err != nil {
		fmt.Fprintf(logw, "recallmem: starter: summarize log path: %v\n", err)
		return
	}
	if f, ok := logw.(*os.File); ok {
		logInfo, logErr := os.Stat(logPath)
		fileInfo, fileErr := f.Stat()
		if logErr == nil && fileErr == nil && os.SameFile(logInfo, fileInfo) {
			return
		}
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		fmt.Fprintf(logw, "recallmem: starter: append summarize log: %v\n", err)
		return
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintf(logw, "recallmem: starter: append summarize log: %v\n", err)
		return
	}
	defer f.Close()
	if _, err := io.WriteString(f, line); err != nil {
		fmt.Fprintf(logw, "recallmem: starter: append summarize log: %v\n", err)
	}
}

func formatStarterAgents(counts map[string]int) string {
	agents := make([]string, 0, len(counts))
	for agent := range counts {
		agents = append(agents, agent)
	}
	slices.Sort(agents)
	parts := make([]string, 0, len(agents))
	for _, agent := range agents {
		parts = append(parts, fmt.Sprintf("%s %d", agent, counts[agent]))
	}
	return strings.Join(parts, ", ")
}

func starterHistoryCount(counts map[string]int) int {
	n := 0
	for _, count := range counts {
		n += count
	}
	return n
}

// LaunchStarter starts starter-run for an allowed project when starterDue says so. The
// attempt time is recorded after the launch, so the next session waits for the hour.
func LaunchStarter(project, cwd string, rec state.ProjectRecord, logw io.Writer) {
	if !state.StarterDue(rec, state.Now()) || len(StarterDocs(GitRootOr(cwd))) == 0 {
		return
	}
	logPath, err := state.SummarizeLogPath()
	if err != nil {
		fmt.Fprintln(logw, "recallmem inject: starter brief:", err)
		return
	}
	if err := StartStarter([]string{"starter-run", "--project", project, "--cwd", cwd}, logPath); err != nil {
		fmt.Fprintln(logw, "recallmem inject: starter brief:", err)
		return
	}
	if err := state.UpdateProject(project, func(r *state.ProjectRecord) { r.StarterLast = state.Now().UTC().Format(time.RFC3339) }); err != nil {
		fmt.Fprintln(logw, "recallmem inject: record the starter attempt:", err)
	}
}

// RunStarter builds the starter brief for project from the docs at the git root of cwd.
// It runs the same privacy policy as the brief: a remote endpoint needs the project in
// privacy.remote_projects, and writeBrief redacts the text (failing closed on an unterminated PEM key).
func RunStarter(ctx context.Context, cfg config.Config, eng store.Store, project, cwd string, logw io.Writer) error {
	if !cfg.IsLocal() && !slices.Contains(cfg.RemoteProjects, project) {
		fmt.Fprintf(logw, "recallmem: starter brief for %s skipped: remote base_url and project is not in privacy.remote_projects\n", project)
		return nil
	}
	oldBrief, err := currentBrief(eng, project)
	if err != nil {
		oldBrief, err = ReadLocalBrief(project)
		if err != nil {
			return fmt.Errorf("starter brief for %s: read current brief: %w", project, err)
		}
	}
	if oldBrief == "" {
		oldBrief = "(none)"
	}
	// The starter's byte cap is separate from the LLM token cap; docs come first,
	// at most StarterBytes and half the budget, and history gets the rest.
	inputCap := cfg.StarterMaxInputBytes
	if inputCap <= 0 {
		inputCap = config.DefaultConfig().StarterMaxInputBytes
	}
	total := max(min(inputCap, cfg.MaxInputTokens*4)-len(BriefPrompt(cfg, project))-starterWrapBytes, 2000)
	text, files, err := starterDocsText(GitRootOr(cwd), min(StarterBytes, total/2))
	if err != nil {
		return fmt.Errorf("starter brief for %s: %w", project, err)
	}
	var hist string
	var agentCounts map[string]int
	if cfg.StarterHistory > 0 {
		hist, agentCounts = starterHistory(cwd, cfg.StarterHistory, total-len(text), logw)
	}
	fmt.Fprintf(logw, "recallmem: starter input for %s: docs %d bytes (%s), history %d bytes, budget %d\n", project, len(text), strings.Join(files, ", "), len(hist), total)
	if text == "" && hist == "" {
		return fmt.Errorf("no doc or session text in %s", cwd)
	}
	input := "CURRENT BRIEF:\n" + oldBrief + "\n\nPROJECT DOCUMENTS (from the repository; there are no session summaries yet):\n" + text
	if hist != "" {
		input += "\n\nPAST SESSIONS OF THIS FOLDER, newest first (raw user and assistant text from earlier agent sessions):\n" + hist
	}
	brief, err := writeBrief(ctx, cfg, eng, project, cwd, input, logw)
	if err != nil {
		return fmt.Errorf("starter brief for %s: %w", project, err)
	}
	if err := state.UpdateProject(project, func(r *state.ProjectRecord) { r.Starter = state.Now().UTC().Format(time.RFC3339) }); err != nil {
		fmt.Fprintln(logw, "recallmem: starter brief for", project, "saved but not recorded:", err)
	}
	savedFrom := strings.Join(files, ", ")
	if count := starterHistoryCount(agentCounts); count > 0 {
		savedFrom += fmt.Sprintf(" + history: %d sessions (%s)", count, formatStarterAgents(agentCounts))
	}
	line := fmt.Sprintf("recallmem: starter brief for %s saved from %s (%d bytes)\n", project, savedFrom, len(brief))
	writeStarterLogLine(logw, line)
	return nil
}

// ResolveProject names the engram project of cwd (default: the current folder), as inject does.
func ResolveProject(eng store.Store, cwd string) (string, error) {
	if cwd == "" || cwd == "." {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		cwd = wd
	}
	p, err := eng.ProjectFor(cwd)
	if err != nil || p == "" {
		return "", fmt.Errorf("cannot tell the engram project of %s (is engram running? pass --project)", cwd)
	}
	return p, nil
}

// CmdStarterRun is the detached run that inject starts for a new project.
func CmdStarterRun(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("starter-run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	project := fs.String("project", "", "engram project to brief")
	cwd := fs.String("cwd", "", "working directory; its git root holds the docs")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	eng := store.NewEngram(10 * time.Second)
	if *project == "" || *project == "." {
		p, err := ResolveProject(eng, *cwd)
		if err != nil {
			fmt.Fprintln(stderr, "recallmem starter-run:", err)
			return 2
		}
		*project = p
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem starter-run:", err)
		return 1
	}
	config.WarnKeyPerms(cfg, stderr)
	config.WarnConfig(cfg, stderr)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := RunStarter(ctx, cfg, eng, *project, *cwd, stderr); err != nil {
		fmt.Fprintln(stderr, "recallmem starter-run:", err)
		// Recorded, so a later session retries it (see starterDue).
		if rerr := state.UpdateProject(*project, func(r *state.ProjectRecord) {
			r.StarterTries++
			r.StarterLast = state.Now().UTC().Format(time.RFC3339)
		}); rerr != nil {
			fmt.Fprintln(stderr, "recallmem starter-run: record the failure:", rerr)
		}
		return 1
	}
	return 0
}
