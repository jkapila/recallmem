package main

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
	"unicode/utf8"
)

// defaultEngramURL is where engram 3.7.x serves its HTTP API by default.
const defaultEngramURL = "http://localhost:7437"

// engramContextBytes is the cap for the context injected at session start.
const engramContextBytes = 6000

type engram struct {
	base string
	http *http.Client
}

func newEngram(timeout time.Duration) *engram {
	base := os.Getenv("ENGRAM_URL")
	if base == "" {
		base = defaultEngramURL
	}
	return &engram{base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: timeout}}
}

// projectFor asks engram which project a working directory belongs to, using
// engram's own rules (.engram/config.json, git remote, git root, folder name).
func (e *engram) projectFor(cwd string) (string, error) {
	var out struct {
		Project       string `json:"project"`
		ProjectSource string `json:"project_source"`
	}
	if err := e.getJSON("/project/current", url.Values{"cwd": {cwd}}, &out); err != nil {
		return "", err
	}
	if out.Project == "" {
		return "", fmt.Errorf("engram did not resolve a project (source %q)", out.ProjectSource)
	}
	return out.Project, nil
}

// contextFor returns engram's compact context for a project, capped to engramContextBytes.
func (e *engram) contextFor(project string) (string, error) {
	var out struct {
		Context string `json:"context"`
	}
	q := url.Values{
		"project":   {project},
		"compact":   {"1"},
		"pinned":    {"20"},
		"max_bytes": {fmt.Sprint(engramContextBytes)},
	}
	if err := e.getJSON("/context", q, &out); err != nil {
		return "", err
	}
	return truncateBytes(out.Context, engramContextBytes), nil
}

// saveSummary registers the session with engram, then upserts its summary
// under a topic key, so a retry replaces the same memory and never duplicates it.
func (e *engram) saveSummary(sessionID, project, cwd, content string) error {
	if err := e.postJSON("/sessions", map[string]any{
		"id":             sessionID,
		"project":        project,
		"directory":      cwd,
		"ownership_mode": "project_owned",
		"resume":         true,
	}); err != nil {
		return fmt.Errorf("register session: %w", err)
	}
	short := sessionID
	if len(short) > 8 {
		short = short[:8]
	}
	if err := e.postJSON("/observations", map[string]any{
		"session_id": sessionID,
		"type":       "session_summary",
		"title":      "Session summary " + short,
		"content":    content,
		"project":    project,
		"topic_key":  "recallmem/session/" + sessionID,
	}); err != nil {
		return fmt.Errorf("save summary: %w", err)
	}
	return nil
}

func (e *engram) getJSON(path string, q url.Values, out any) error {
	resp, err := e.http.Get(e.base + path + "?" + q.Encode())
	if err != nil {
		return fmt.Errorf("engram %s: %w", path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("engram %s: HTTP %d: %s", path, resp.StatusCode, truncate(string(data), 200))
	}
	return json.Unmarshal(data, out)
}

func (e *engram) postJSON(path string, body any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	resp, err := e.http.Post(e.base+path, "application/json", bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("engram %s: %w", path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("engram %s: HTTP %d: %s", path, resp.StatusCode, truncate(string(data), 200))
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// truncateBytes cuts s to at most n bytes without splitting a UTF-8 character.
func truncateBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
