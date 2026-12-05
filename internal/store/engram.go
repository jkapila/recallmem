// Package store is the memory backend. engram is the only one today.
package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jkapila/recallmem/internal/textcut"
)

// defaultEngramURL is where engram 3.7.x serves its HTTP API by default.
const defaultEngramURL = "http://localhost:7437"

// Store is the memory backend. engram is the only one today.
type Store interface {
	// ProjectFor names the project a working directory belongs to.
	ProjectFor(cwd string) (string, error)
	// ProjectInfo is ProjectFor plus the source of the name.
	ProjectInfo(cwd string) (string, string, error)
	// RecentObservations returns the project's newest observations of every type, newest first.
	RecentObservations(project string, limit int) ([]Observation, error)
	// RegisterSession records a session before anything is saved under it.
	RegisterSession(sessionID, project, cwd string) error
	// SaveSummary registers the session and upserts its summary.
	SaveSummary(sessionID, project, cwd, content string) error
	// SaveBrief upserts the project brief under a session that is already registered.
	SaveBrief(sessionID, project, content string) error
}

var _ Store = (*Engram)(nil)

// Observation types and the fetch limit every backend and reader shares.
const (
	RecentFetchLimit   = 200 // observations read to find the last summary
	SessionSummaryType = "session_summary"
	BriefType          = "project_brief"
)

type Engram struct {
	Base string
	http *http.Client
}

func NewEngram(timeout time.Duration) *Engram {
	base := os.Getenv("ENGRAM_URL")
	if base == "" {
		base = defaultEngramURL
	}
	return &Engram{Base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: timeout}}
}

// ProjectFor asks engram which project a working directory belongs to, using
// engram's own rules (.engram/config.json, git remote, git root, folder name).
func (e *Engram) ProjectFor(cwd string) (string, error) {
	project, _, err := e.ProjectInfo(cwd)
	return project, err
}

// ProjectInfo is projectFor plus the source engram reports for the name (for example "config" or "git_root").
func (e *Engram) ProjectInfo(cwd string) (string, string, error) {
	var out struct {
		Project       string `json:"project"`
		ProjectSource string `json:"project_source"`
	}
	if err := e.GetJSON("/project/current", url.Values{"cwd": {cwd}}, &out); err != nil {
		return "", "", err
	}
	if out.Project == "" {
		return "", "", fmt.Errorf("engram did not resolve a project (source %q)", out.ProjectSource)
	}
	return out.Project, out.ProjectSource, nil
}

// Observation is one row of engram's /observations/recent response.
type Observation struct {
	Type      string `json:"type"`
	SessionID string `json:"session_id"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// RecentObservations returns the project's newest observations of every type,
// newest first. engram ignores the type filter on /observations, so callers
// filter by type here.
func (e *Engram) RecentObservations(project string, limit int) ([]Observation, error) {
	var out []Observation
	q := url.Values{"project": {project}, "limit": {fmt.Sprint(limit)}}
	if err := e.GetJSON("/observations/recent", q, &out); err != nil {
		// engram answers 404 (listing available_projects) for a project with no rows yet:
		// that is a new project, not a failure, and inject must still print the first-run block.
		if strings.Contains(err.Error(), "HTTP 404") && strings.Contains(err.Error(), "available_projects") {
			return nil, nil
		}
		return nil, err
	}
	return out, nil
}

// RegisterSession tells engram about a session before anything is saved under it.
// resume lets a session that already ended be registered again without a conflict.
func (e *Engram) RegisterSession(sessionID, project, cwd string) error {
	if err := e.postJSON("/sessions", map[string]any{
		"id":             sessionID,
		"project":        project,
		"directory":      cwd,
		"ownership_mode": "project_owned",
		"resume":         true,
	}); err != nil {
		return fmt.Errorf("register session: %w", err)
	}
	return nil
}

// SaveSummary registers the session with engram, then upserts its summary
// under a topic key, so a retry replaces the same memory and never duplicates it.
func (e *Engram) SaveSummary(sessionID, project, cwd, content string) error {
	if err := e.RegisterSession(sessionID, project, cwd); err != nil {
		return err
	}
	short := sessionID
	if len(short) > 8 {
		short = short[:8]
	}
	if err := e.postJSON("/observations", map[string]any{
		"session_id": sessionID,
		"type":       SessionSummaryType,
		"title":      "Session summary " + short,
		"content":    content,
		"project":    project,
		"topic_key":  "recallmem/session/" + sessionID,
	}); err != nil {
		return fmt.Errorf("save summary: %w", err)
	}
	return nil
}

// SaveBrief upserts the project brief; engram keeps one row per project and topic key.
func (e *Engram) SaveBrief(sessionID, project, content string) error {
	return e.postJSON("/observations", map[string]any{
		"session_id": sessionID,
		"type":       BriefType,
		"title":      "Project brief: " + project,
		"content":    content,
		"project":    project,
		"topic_key":  "recallmem/project/" + project,
	})
}

func (e *Engram) GetJSON(path string, q url.Values, out any) error {
	resp, err := e.http.Get(e.Base + path + "?" + q.Encode())
	if err != nil {
		return fmt.Errorf("engram %s: %w", path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("engram %s: HTTP %d: %s", path, resp.StatusCode, textcut.Truncate(string(data), 200))
	}
	return json.Unmarshal(data, out)
}

func (e *Engram) postJSON(path string, body any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	resp, err := e.http.Post(e.Base+path, "application/json", bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("engram %s: %w", path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("engram %s: HTTP %d: %s", path, resp.StatusCode, textcut.Truncate(string(data), 200))
	}
	return nil
}
