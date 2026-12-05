package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/summarize"
)

// `allow` and `deny` answer the first-session question for a project. allow lists the
// project in privacy.remote_projects with a text edit that keeps comments and other lines.
// deny records the answer in projects.json only; it never removes a listed project.

// projectArg reads the project name and --dry-run from the arguments, in either order.
func projectArg(args []string) (string, bool, error) {
	var project string
	dry := false
	for _, a := range args {
		switch {
		case a == "--dry-run":
			dry = true
		case strings.HasPrefix(a, "-"):
			return "", false, fmt.Errorf("unknown flag %s; %s", a, config.UsageProjectCmd)
		case project != "":
			return "", false, fmt.Errorf("one project at a time; %s", config.UsageProjectCmd)
		default:
			project = a
		}
	}
	if err := config.ValidProjectName(project); err != nil {
		return "", false, err
	}
	return project, dry, nil
}

// addedLines returns the lines of after that are not in before, for a dry run to show.
func addedLines(before, after string) []string {
	old := strings.Split(before, "\n")
	var out []string
	for _, l := range strings.Split(after, "\n") {
		if l != "" && !slices.Contains(old, l) {
			out = append(out, l)
		}
	}
	return out
}

// previewAllow prints the lines an allow would add, and writes nothing.
func previewAllow(project, path string, stdout, stderr io.Writer) int {
	src, _, err := config.ReadOptional(path)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem allow:", err)
		return 1
	}
	out, changed, err := config.EditRemoteProjects(src, project)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem allow:", err)
		return 1
	}
	if !changed {
		fmt.Fprintf(stdout, "%s is already in privacy.remote_projects in %s; nothing to change\n", project, path)
		return 0
	}
	for _, l := range addedLines(src, out) {
		fmt.Fprintln(stdout, "+ "+l)
	}
	fmt.Fprintf(stdout, "dry run: would add %s to privacy.remote_projects in %s (backup %s.bak); nothing written\n", project, path, path)
	return 0
}

// cmdAllow lists a project in privacy.remote_projects and marks it allowed in projects.json.
func cmdAllow(args []string, stdout, stderr io.Writer) int {
	project, dry, err := projectArg(args)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem allow:", err)
		return 2
	}
	path, err := config.ConfigPath()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem allow:", err)
		return 1
	}
	if dry {
		return previewAllow(project, path, stdout, stderr)
	}
	changed, err := config.AllowInConfig(project)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem allow:", err)
		return 1
	}
	if changed {
		fmt.Fprintf(stdout, "added %s to privacy.remote_projects in %s (backup %s.bak)\n", project, path, path)
	} else {
		fmt.Fprintf(stdout, "%s is already in privacy.remote_projects in %s\n", project, path)
	}
	if err := state.UpdateProject(project, func(r *state.ProjectRecord) { r.Decision = state.DecisionAllowed }); err != nil {
		fmt.Fprintln(stderr, "recallmem allow: record the decision:", err)
		return 1
	}
	if sp, err := state.StatePath(); err == nil {
		if n := summarize.CountWaitingAllow(sp, project); n > 0 {
			logPath, _ := state.SummarizeLogPath()
			if err := summarize.StartRetry([]string{"retry", "--project", project}, logPath); err != nil {
				fmt.Fprintf(stdout, "%d waiting sessions of %s; could not start the summary (run recallmem retry): %v\n", n, project, err)
			} else {
				fmt.Fprintf(stdout, "%d waiting sessions of %s will be summarized in the background\n", n, project)
			}
		}
	}
	return 0
}

// cmdDeny records that the user refused a project. RecallMem will not ask again, and a
// denied project gets no first-session block or starter brief. The config is not changed.
func cmdDeny(args []string, stdout, stderr io.Writer) int {
	project, dry, err := projectArg(args)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem deny:", err)
		return 2
	}
	path, err := state.ProjectsPath()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem deny:", err)
		return 1
	}
	m, err := state.LoadProjects(path)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem deny:", err)
		return 1
	}
	if m[project].Decision == state.DecisionDenied {
		fmt.Fprintf(stdout, "%s is already denied in %s\n", project, path)
		return 0
	}
	if dry {
		fmt.Fprintf(stdout, "dry run: would record %s as denied in %s; nothing written\n", project, path)
		return 0
	}
	if err := state.UpdateProject(project, func(r *state.ProjectRecord) { r.Decision = state.DecisionDenied }); err != nil {
		fmt.Fprintln(stderr, "recallmem deny:", err)
		return 1
	}
	fmt.Fprintf(stdout, "denied %s: recorded in %s; RecallMem will not ask again\n", project, path)
	if cfg, err := config.LoadConfig(); err == nil && slices.Contains(cfg.RemoteProjects, project) {
		fmt.Fprintf(stdout, "note: %s is still in privacy.remote_projects; remove it there to stop its summaries\n", project)
	}
	return 0
}
