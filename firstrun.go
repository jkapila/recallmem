package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// First session in a project. When engram has no memory for a project, inject says
// so instead of printing nothing. A remote endpoint asks the user once (the agent
// relays the question), and an allowed project gets a starter brief from its docs.

const (
	firstRunBytes   = 600 // the first-session block stays under this size
	decisionAllowed = "allowed"
	decisionDenied  = "denied"
	dateLayout      = "2006-01-02"
)

// firstRunMode says what buildInject may do besides render text.
type firstRunMode int

const (
	firstRunOff     firstRunMode = iota // the config did not load: say nothing new
	firstRunPreview                     // show: the same text, with no state, config or job changes
	firstRunAct                         // inject hook: records the ask and may start the starter brief
)

// projectRecord is one project's entry in projects.json, in the state folder.
type projectRecord struct {
	Asked    string `json:"asked,omitempty"`    // date of the last ask, YYYY-MM-DD
	Decision string `json:"decision,omitempty"` // "allowed" or "denied", set by allow or deny
	Starter  string `json:"starter,omitempty"`  // RFC 3339 time the starter brief was saved
	// Failed starter attempts, and the time of the last attempt or failure. A failure is
	// retried by a later session, at most once an hour and starterMaxTries times in all.
	StarterTries int    `json:"starter_tries,omitempty"`
	StarterLast  string `json:"starter_last,omitempty"`
}

const (
	starterMaxTries   = 3
	starterRetryEvery = time.Hour
)

// starterDue reports whether a starter brief should be (re)started at time at.
func starterDue(rec projectRecord, at time.Time) bool {
	if rec.Starter != "" || rec.StarterTries >= starterMaxTries {
		return false
	}
	last, err := time.Parse(time.RFC3339, rec.StarterLast)
	return err != nil || at.Sub(last) >= starterRetryEvery
}

// projectStates maps a project name to its record.
type projectStates map[string]projectRecord

// projectsPath is projects.json, beside the done state file.
func projectsPath() (string, error) {
	sp, err := statePath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(sp), "projects.json"), nil
}

// loadProjects reads projects.json. A missing file is empty.
func loadProjects(path string) (projectStates, error) {
	m := projectStates{}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// updateProject loads projects.json, changes one project's record and saves it atomically.
// shortcut: no file lock, so two writers at the same moment can lose one update; the record is small and a repeat is harmless.
func updateProject(project string, change func(*projectRecord)) error {
	path, err := projectsPath()
	if err != nil {
		return err
	}
	m, err := loadProjects(path)
	if err != nil {
		return err
	}
	rec := m[project]
	change(&rec)
	m[project] = rec
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'), 0o600)
}

// endpointHost is the host of base_url, for the agent to name in its question.
func endpointHost(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "the remote endpoint"
	}
	return u.Host
}

// The four first-session texts. Each is one block under the RecallMem heading.

func firstRunLocal(project string) string {
	return fmt.Sprintf("## RecallMem\nNo memory for project %s yet. This session will be summarized locally when it ends.\n", project)
}

func firstRunAllowed(project, host string) string {
	return fmt.Sprintf("## RecallMem\nNo memory for project %s yet. This session will be summarized when it ends, and the summary goes to %s with redaction.\n", project, host)
}

func firstRunAuto(project, host string) string {
	return fmt.Sprintf("## RecallMem\nNo memory for project %s yet. RecallMem allowed it automatically (privacy.auto_allow_new), so summaries go to %s with redaction. To undo: `recallmem deny %s`, and remove %s from privacy.remote_projects in config.toml.\n", project, host, project, project)
}

func firstRunAsk(project, host string) string {
	return fmt.Sprintf("## RecallMem\nNo memory for project %s yet. Ask the user once, in plain words: allow RecallMem to send redacted summaries of this project's sessions to %s? If yes, the user runs `recallmem allow %s`; if no, `recallmem deny %s`. Until then, sessions in this project are not summarized.\n", project, host, project, project)
}

// firstRunText returns the first-session block for a project with no memory, or ""
// when nothing new should be said (the project is denied). In firstRunAct mode it
// records the ask. Errors come only from reading or writing the state file.
func firstRunText(project, cwd string, cfg Config, mode firstRunMode, logw io.Writer) (string, error) {
	path, err := projectsPath()
	if err != nil {
		return "", err
	}
	m, err := loadProjects(path)
	if err != nil {
		return "", err
	}
	if m[project].Decision == decisionDenied {
		return "", nil
	}
	host := endpointHost(cfg.BaseURL)
	var text string
	switch {
	case cfg.isLocal():
		text = firstRunLocal(project)
	case slices.Contains(cfg.RemoteProjects, project):
		text = firstRunAllowed(project, host)
	case cfg.AutoAllowNew && autoAllow(project, mode, logw):
		text = firstRunAuto(project, host)
	default:
		text = firstRunAsk(project, host)
		if mode == firstRunAct {
			if err := updateProject(project, func(r *projectRecord) { r.Asked = now().Format(dateLayout) }); err != nil {
				fmt.Fprintf(logw, "recallmem inject: record the ask for %s: %v\n", project, err)
			}
		}
		return text, nil
	}
	if mode == firstRunAct {
		launchStarter(project, cwd, m[project], logw)
	}
	return text, nil
}

// autoAllow lists a new project under privacy.auto_allow_new. A preview only says so. If the
// config edit fails, the caller asks the user instead.
func autoAllow(project string, mode firstRunMode, logw io.Writer) bool {
	if mode == firstRunPreview {
		return true
	}
	if _, err := allowInConfig(project); err != nil {
		fmt.Fprintf(logw, "recallmem inject: privacy.auto_allow_new could not list %s: %v; asking instead\n", project, err)
		return false
	}
	return true
}
