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

// StarterInput reads the docs in root into one text of at most starterBytes, cut at a
// line. <private> spans are removed from each file first, as they are from transcripts.
// It returns the text and the names of the files read.
func StarterInput(root string) (string, []string, error) {
	var b strings.Builder
	var used []string
	for _, name := range StarterDocs(root) {
		if b.Len() >= StarterBytes {
			break
		}
		f, err := os.Open(filepath.Join(root, name))
		if err != nil {
			return "", nil, err
		}
		data, err := io.ReadAll(io.LimitReader(f, StarterBytes))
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
	if len(s) > StarterBytes {
		s = textcut.TruncateBytes(s, StarterBytes)
		if i := strings.LastIndex(s, "\n"); i > 0 {
			s = s[:i]
		}
	}
	return strings.TrimSpace(s), used, nil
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
	text, files, err := StarterInput(GitRootOr(cwd))
	if err != nil {
		return fmt.Errorf("starter brief for %s: %w", project, err)
	}
	if text == "" {
		return fmt.Errorf("no doc text in %s", cwd)
	}
	input := "CURRENT BRIEF:\n(none)\n\nPROJECT DOCUMENTS (from the repository; there are no session summaries yet):\n" + text
	brief, err := writeBrief(ctx, cfg, eng, project, cwd, input, logw)
	if err != nil {
		return fmt.Errorf("starter brief for %s: %w", project, err)
	}
	if err := state.UpdateProject(project, func(r *state.ProjectRecord) { r.Starter = state.Now().UTC().Format(time.RFC3339) }); err != nil {
		fmt.Fprintln(logw, "recallmem: starter brief for", project, "saved but not recorded:", err)
	}
	fmt.Fprintf(logw, "recallmem: starter brief for %s saved from %s (%d bytes)\n", project, strings.Join(files, ", "), len(brief))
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
	if err := RunStarter(ctx, cfg, store.NewEngram(10*time.Second), *project, *cwd, stderr); err != nil {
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
