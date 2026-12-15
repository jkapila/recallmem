package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/jkapila/recallmem/internal/config"
)

// Decisions recorded for a project, and the date format of an ask.
const (
	DecisionAllowed = "allowed"
	DecisionDenied  = "denied"
	DateLayout      = "2006-01-02"
)

// ProjectRecord is one project's entry in projects.json, in the state folder.
type ProjectRecord struct {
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

// StarterDue reports whether a starter brief should be (re)started at time at.
func StarterDue(rec ProjectRecord, at time.Time) bool {
	if rec.Starter != "" || rec.StarterTries >= starterMaxTries {
		return false
	}
	last, err := time.Parse(time.RFC3339, rec.StarterLast)
	return err != nil || at.Sub(last) >= starterRetryEvery
}

// projectStates maps a project name to its record.
type projectStates map[string]ProjectRecord

// ProjectsPath is projects.json, beside the done state file.
func ProjectsPath() (string, error) {
	sp, err := StatePath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(sp), "projects.json"), nil
}

// LoadProjects reads projects.json. A missing file is empty.
func LoadProjects(path string) (projectStates, error) {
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

// UpdateProject loads projects.json, changes one project's record and saves it atomically.
// shortcut: no file lock, so two writers at the same moment can lose one update; the record is small and a repeat is harmless.
func UpdateProject(project string, change func(*ProjectRecord)) error {
	path, err := ProjectsPath()
	if err != nil {
		return err
	}
	m, err := LoadProjects(path)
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
	return config.WriteFileAtomic(path, append(data, '\n'), 0o600)
}

// RemoteAllowed is config.Allowed, except that an explicit deny blocks an allowance
// inherited from a parent folder. A project listed in remote_projects stays allowed.
func RemoteAllowed(cfg config.Config, project, cwd string) bool {
	if !config.Allowed(cfg, project, cwd) {
		return false
	}
	if config.Allowed(cfg, project, "") {
		return true
	}
	path, err := ProjectsPath()
	if err != nil {
		return false
	}
	m, err := LoadProjects(path)
	return err == nil && m[project].Decision != DecisionDenied
}
