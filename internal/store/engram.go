// Package store is the memory backend. engram is the only one today.
package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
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
	// It returns the effective id engram acknowledged (a "<id>:resume:N" continuation when the root already ended)
	// and owned, true when RecallMem created that session: only an owned session may be ended.
	RegisterSession(sessionID, project, cwd string) (eff string, owned bool, err error)
	// EndSession ends a session RecallMem owns, so it never stays active and breaks omitted-session writes.
	EndSession(sessionID string) error
	// SaveSummary registers the session and upserts its summary.
	SaveSummary(sessionID, project, cwd, content string) error
	// SaveBrief upserts the project brief under a session that is already registered.
	SaveBrief(sessionID, project, content string) error
	// SaveMemory upserts the project memory file under a session that is already registered.
	SaveMemory(sessionID, project, content string) error
}

var _ Store = (*Engram)(nil)

// Observation types and the fetch limit every backend and reader shares.
const (
	RecentFetchLimit   = 200 // observations read to find the last summary
	SessionSummaryType = "session_summary"
	BriefType          = "project_brief"
	MemoryType         = "project_facts"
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
	project, _, err := e.engramProject(cwd)
	return project, err
}

// SourceLocal is the project source when engram was unreachable and the name came from local rules.
const SourceLocal = "local"

// ProjectInfo is ProjectFor plus the source of the name. When engram cannot be reached at all
// (a sandboxed agent) the name is resolved locally and the source is SourceLocal.
func (e *Engram) ProjectInfo(cwd string) (string, string, error) {
	p, src, err := e.engramProject(cwd)
	var ue *url.Error
	if err != nil && errors.As(err, &ue) {
		if p := LocalProject(cwd); p != "" {
			return p, SourceLocal, nil
		}
	}
	return p, src, err
}

// LocalProject names cwd's project without engram: the .engram/config.json walk-up, else the
// git root's folder name, else cwd's folder name, lowercased as engram names them.
func LocalProject(cwd string) string {
	if p := configProject(cwd); p != "" {
		return p
	}
	d, err := filepath.Abs(cwd)
	if cwd == "" || err != nil {
		return ""
	}
	root := d
	for dir := d; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			root = dir
			break
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	return strings.ToLower(filepath.Base(root))
}

// engramProject is projectFor plus the source engram reports for the name (for example "config" or "git_root").
func (e *Engram) engramProject(cwd string) (string, string, error) {
	if p := configProject(cwd); p != "" {
		return p, "config", nil // engram does not walk up from a subfolder
	}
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
// engram answers an active id and a new id alike, so a GET first tells whether the id existed.
func (e *Engram) RegisterSession(sessionID, project, cwd string) (string, bool, error) {
	var probe struct{}
	perr := e.GetJSON("/sessions/"+url.PathEscape(sessionID), nil, &probe)
	missing := perr != nil && strings.Contains(perr.Error(), "HTTP 404") // any other failure: assume someone else owns it
	var out struct {
		ID string `json:"id"`
	}
	if err := e.postJSONOut("/sessions", map[string]any{
		"id":             sessionID,
		"project":        project,
		"directory":      cwd,
		"ownership_mode": "project_owned",
		"resume":         true,
	}, &out); err != nil {
		return "", false, fmt.Errorf("register session: %w", err)
	}
	if out.ID == "" || out.ID == sessionID {
		return sessionID, missing, nil
	}
	return out.ID, true, nil
}

// EndSession ends a session in engram.
func (e *Engram) EndSession(sessionID string) error {
	return e.postJSON("/sessions/"+url.PathEscape(sessionID)+"/end", map[string]any{})
}

// SaveSummary registers the session with engram, then upserts its summary
// under a topic key, so a retry replaces the same memory and never duplicates it.
func (e *Engram) SaveSummary(sessionID, project, cwd, content string) error {
	eff, owned, err := e.RegisterSession(sessionID, project, cwd)
	if err != nil {
		return err
	}
	if owned {
		defer e.EndSession(eff) // best effort; the agent's own live session (e.g. the Claude engram plugin's) is never ended
	}
	short := sessionID
	if len(short) > 8 {
		short = short[:8]
	}
	if err := e.postJSON("/observations", map[string]any{
		"session_id": eff,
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

// SaveMemory upserts the project memory file; engram keeps one row per project and topic key.
func (e *Engram) SaveMemory(sessionID, project, content string) error {
	return e.postJSON("/observations", map[string]any{
		"session_id": sessionID,
		"type":       MemoryType,
		"title":      "Project memory: " + project,
		"content":    content,
		"project":    project,
		"topic_key":  "recallmem/memory/" + project,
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

func (e *Engram) postJSON(path string, body any) error { return e.postJSONOut(path, body, nil) }

func (e *Engram) postJSONOut(path string, body any, out any) error {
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
	if out != nil {
		_ = json.Unmarshal(data, out)
	}
	return nil
}

// configProject walks up from cwd to the first .engram/config.json that names a project,
// stopping at the first git repo root so a config above a repo never overrides engram's git naming.
func configProject(cwd string) string {
	if cwd == "" {
		return ""
	}
	d, err := filepath.Abs(cwd)
	if err != nil {
		return ""
	}
	for {
		if b, err := os.ReadFile(filepath.Join(d, ".engram", "config.json")); err == nil {
			var c struct {
				Name string `json:"project_name"`
			}
			if json.Unmarshal(b, &c) == nil && c.Name != "" {
				return c.Name
			}
		}
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return ""
		}
		parent := filepath.Dir(d)
		if parent == d {
			return ""
		}
		d = parent
	}
}
