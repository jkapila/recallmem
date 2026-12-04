package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Antigravity has no SessionEnd hook, so inject starts a detached sweep at session start.
// The sweep summarizes the folder's finished Antigravity conversations. A conversation
// counts as finished when it was last modified at least sweepQuiet ago.

// sweepQuiet is how long a conversation must be idle before the sweep summarizes it.
const sweepQuiet = 10 * time.Minute

// startSweep starts the sweep detached. A variable so tests can see the call.
var startSweep = startDetached

// agConversation is one row of Antigravity's conversation_summaries table. Only the
// columns the sweep needs are read; the title and preview are never selected.
type agConversation struct {
	ID           string `json:"conversation_id"`
	LastModified string `json:"last_modified_time"`
	Workspaces   string `json:"workspace_uris"`
	Parent       string `json:"parent_conversation_id"`
}

// launchSweep starts `recallmem sweep` for a folder and returns at once.
func launchSweep(cwd string, stderr io.Writer) {
	if cwd == "" {
		return
	}
	logPath, err := summarizeLogPath()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem inject: sweep:", err)
		return
	}
	if err := startSweep([]string{"sweep", "--agent", agentAntigravity, "--cwd", cwd}, logPath); err != nil {
		fmt.Fprintln(stderr, "recallmem inject: sweep:", err)
	}
}

// listAGConversations reads the conversation list with the sqlite3 CLI, opened read-only.
// A database with no rows gives nil.
func listAGConversations(dbPath string) ([]agConversation, error) {
	bin, err := exec.LookPath("sqlite3")
	if err != nil {
		return nil, fmt.Errorf("sqlite3 is needed to read Antigravity's conversation list: %w", err)
	}
	const query = "select conversation_id, last_modified_time, workspace_uris, parent_conversation_id from conversation_summaries"
	cmd := exec.Command(bin, "-readonly", "-json", dbPath, query)
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("sqlite3 %s: %w: %s", dbPath, err, strings.TrimSpace(errBuf.String()))
	}
	if len(bytes.TrimSpace(out)) == 0 {
		return nil, nil
	}
	var rows []agConversation
	if err := json.Unmarshal(out, &rows); err != nil {
		return nil, fmt.Errorf("sqlite3 output: %w", err)
	}
	return rows, nil
}

// agTimeLayout matches Antigravity's timestamps, such as "2026-12-03 18:15:53.249430248+00:00".
const agTimeLayout = "2006-01-02 15:04:05.999999999-07:00"

// agWorkspaceMatch reports whether a conversation's workspace_uris (a JSON array of
// file:// URIs) includes dir.
func agWorkspaceMatch(uris, dir string) bool {
	var list []string
	if json.Unmarshal([]byte(uris), &list) != nil {
		return false
	}
	want := filepath.Clean(dir)
	for _, u := range list {
		pu, err := url.Parse(u)
		if err != nil || pu.Scheme != "file" {
			continue
		}
		if filepath.Clean(pu.Path) == want {
			return true
		}
	}
	return false
}

// loadWatermarks reads the per-folder sweep cut-offs. A missing file is empty.
func loadWatermarks(path string) (map[string]string, error) {
	m := map[string]string{}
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

// saveWatermarks writes the cut-offs through a temp file, so a crash never leaves half a file.
func saveWatermarks(path string, m map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// sweepRun summarizes the finished Antigravity conversations of dir. A conversation is
// taken when watermark < last_modified <= now-sweepQuiet, so one modified just before
// a sweep is picked up by the next one. The watermark moves to the cut-off only after the list was read.
// A conversation whose attempt fails is recorded for retry and not tried again by sweeps.
func sweepRun(ctx context.Context, cfg Config, eng *engram, statePath, dir string, logw io.Writer) error {
	root, err := antigravityDir()
	if err != nil {
		return err
	}
	dbPath := filepath.Join(root, "conversation_summaries.db")
	if _, err := os.Stat(dbPath); errors.Is(err, fs.ErrNotExist) {
		return nil // Antigravity has no conversations on this machine
	}
	convs, err := listAGConversations(dbPath)
	if err != nil {
		return err
	}
	wmPath := filepath.Join(filepath.Dir(statePath), "sweep.json")
	marks, err := loadWatermarks(wmPath)
	if err != nil {
		return err
	}
	var since time.Time
	if s, ok := marks[dir]; ok {
		since, _ = time.Parse(time.RFC3339Nano, s)
	}
	cutoff := now().UTC().Add(-sweepQuiet)
	for _, c := range convs {
		if c.Parent != "" || !agWorkspaceMatch(c.Workspaces, dir) {
			continue // a sub-agent's conversation is not a session of its own
		}
		lmt, err := time.Parse(agTimeLayout, c.LastModified)
		if err != nil || !lmt.After(since) || lmt.After(cutoff) {
			continue
		}
		transcript, err := antigravityTranscript(c.ID)
		if err != nil {
			return err
		}
		if _, err := os.Stat(transcript); err != nil {
			fmt.Fprintf(logw, "recallmem: sweep: session %s has no transcript file, skipped\n", c.ID)
			continue
		}
		h := hookInput{SessionID: c.ID, CWD: dir, TranscriptPath: transcript}
		if err := runRecorded(ctx, cfg, eng, statePath, "end", agentAntigravity, h, transcript, logw); err != nil {
			fmt.Fprintf(logw, "recallmem: sweep: session %s: %v\n", c.ID, err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	marks[dir] = cutoff.Format(time.RFC3339Nano)
	return saveWatermarks(wmPath, marks)
}

// cmdSweep is the detached run that inject starts. It runs for one folder and writes to
// summarize.log. A second sweep for the same folder is left out by a lock.
func cmdSweep(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("sweep", flag.ContinueOnError)
	fs.SetOutput(stderr)
	agent := fs.String("agent", "", "antigravity")
	cwd := fs.String("cwd", "", "project directory whose conversations to sweep")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *agent != agentAntigravity {
		fmt.Fprintf(stderr, "recallmem sweep: only --agent %s has a sweep, got %q\n", agentAntigravity, *agent)
		return 2
	}
	if *cwd == "" {
		fmt.Fprintln(stderr, "recallmem sweep: --cwd is required")
		return 2
	}
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem sweep:", err)
		return 1
	}
	warnKeyPerms(cfg, stderr)
	warnConfig(cfg, stderr)
	sp, err := statePath()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem sweep:", err)
		return 1
	}
	release, ok, err := acquireLock(lockPath(sessionsDirFrom(sp), "sweep-"+*cwd), 0)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem sweep:", err)
		return 1
	}
	if !ok {
		fmt.Fprintf(stderr, "recallmem: sweep for %s skipped: another sweep holds the lock\n", *cwd)
		return 0
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	if err := sweepRun(ctx, cfg, newEngram(10*time.Second), sp, *cwd, stderr); err != nil {
		fmt.Fprintln(stderr, "recallmem sweep:", err)
		return 1
	}
	return 0
}
