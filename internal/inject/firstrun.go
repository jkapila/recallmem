package inject

import (
	"fmt"
	"io"
	"net/url"
	"slices"

	"github.com/jkapila/recallmem/internal/brief"
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/state"
)

// First session in a project. When engram has no memory for a project, inject says
// so instead of printing nothing. A remote endpoint asks the user once (the agent
// relays the question), and an allowed project gets a starter brief from its docs.

const (
	FirstRunBytes = 600 // the first-session block stays under this size
)

// firstRunMode says what buildInject may do besides render text.
type firstRunMode int

const (
	firstRunOff     firstRunMode = iota // the config did not load: say nothing new
	firstRunPreview                     // show: the same text, with no state, config or job changes
	firstRunAct                         // inject hook: records the ask and may start the starter brief
)

// endpointHost is the host of base_url, for the agent to name in its question.
func endpointHost(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "the remote endpoint"
	}
	return u.Host
}

// The four first-session texts. Each is one block under the RecallMem heading.

func FirstRunLocal(project string) string {
	return fmt.Sprintf("## RecallMem\nNo memory for project %s yet. This session will be summarized locally when it ends.\n", project)
}

func FirstRunAllowed(project, host string) string {
	return fmt.Sprintf("## RecallMem\nNo memory for project %s yet. This session will be summarized when it ends, and the summary goes to %s with redaction.\n", project, host)
}

func FirstRunAuto(project, host string) string {
	return fmt.Sprintf("## RecallMem\nNo memory for project %s yet. RecallMem allowed it automatically (privacy.auto_allow_new), so summaries go to %s with redaction. To undo: `recallmem deny %s`, and remove %s from privacy.remote_projects in config.toml.\n", project, host, project, project)
}

func FirstRunAsk(project, host string) string {
	return fmt.Sprintf("## RecallMem\nNo memory for project %s yet. Ask the user once, in plain words: allow RecallMem to send redacted summaries of this project's sessions to %s? If yes, the user runs `recallmem allow %s`; if no, `recallmem deny %s`. Until then, sessions in this project are not summarized.\n", project, host, project, project)
}

// firstRunText returns the first-session block for a project with no memory, or ""
// when nothing new should be said (the project is denied). In firstRunAct mode it
// records the ask. Errors come only from reading or writing the state file.
func firstRunText(project, cwd string, cfg config.Config, mode firstRunMode, logw io.Writer) (string, error) {
	path, err := state.ProjectsPath()
	if err != nil {
		return "", err
	}
	m, err := state.LoadProjects(path)
	if err != nil {
		return "", err
	}
	if m[project].Decision == state.DecisionDenied {
		return "", nil
	}
	host := endpointHost(cfg.BaseURL)
	var text string
	switch {
	case cfg.IsLocal():
		text = FirstRunLocal(project)
	case slices.Contains(cfg.RemoteProjects, project):
		text = FirstRunAllowed(project, host)
	case cfg.AutoAllowNew && autoAllow(project, mode, logw):
		text = FirstRunAuto(project, host)
	default:
		text = FirstRunAsk(project, host)
		if mode == firstRunAct {
			if err := state.UpdateProject(project, func(r *state.ProjectRecord) { r.Asked = state.Now().Format(state.DateLayout) }); err != nil {
				fmt.Fprintf(logw, "recallmem inject: record the ask for %s: %v\n", project, err)
			}
		}
		return text, nil
	}
	if mode == firstRunAct {
		brief.LaunchStarter(project, cwd, m[project], logw)
	}
	return text, nil
}

// autoAllow lists a new project under privacy.auto_allow_new. A preview only says so. If the
// config edit fails, the caller asks the user instead.
func autoAllow(project string, mode firstRunMode, logw io.Writer) bool {
	if mode == firstRunPreview {
		return true
	}
	if _, err := config.AllowInConfig(project); err != nil {
		fmt.Fprintf(logw, "recallmem inject: privacy.auto_allow_new could not list %s: %v; asking instead\n", project, err)
		return false
	}
	return true
}
