package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// runRecorded runs one summary in mode "end" or "checkpoint". A real failure is
// written to the session state file (error, time and mode) so `recallmem retry` can
// run the session again. A skipped session is not a failure and is not recorded.
// summarize-run, the Antigravity sweep and retry all go through here.
func runRecorded(ctx context.Context, cfg Config, eng *engram, statePath, mode, agent string, h hookInput, transcript string, logw io.Writer) error {
	var err error
	if mode == "checkpoint" {
		err = runCheckpointSummary(ctx, cfg, eng, statePath, agent, h, transcript, logw)
	} else {
		err = runSummary(ctx, cfg, eng, statePath, agent, h, transcript, logw)
	}
	var skipped errSkip
	if err == nil || errors.As(err, &skipped) {
		return err
	}
	rerr := updateSession(sessionsDirFrom(statePath), h.SessionID, func(s *sessionState) {
		s.Session, s.Agent, s.CWD = h.SessionID, agent, h.CWD
		if transcript != "" {
			s.Transcript = transcript
		}
		s.Mode = mode
		s.LastError = err.Error()
		s.ErrorAt = now().UTC().Format(time.RFC3339)
	})
	if rerr != nil {
		fmt.Fprintf(logw, "recallmem: session %s: failure not recorded: %v\n", h.SessionID, rerr)
	}
	return err
}

// waitingSessions lists the sessions whose last attempt failed and that are not in
// done.json, oldest failure first.
func waitingSessions(statePath string) ([]sessionState, error) {
	done, err := loadState(statePath)
	if err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(sessionsDirFrom(statePath), "*.json"))
	if err != nil {
		return nil, err
	}
	var out []sessionState
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var st sessionState
		if json.Unmarshal(data, &st) != nil || st.Session == "" || st.LastError == "" {
			continue
		}
		if _, ok := done[st.Session]; ok {
			continue
		}
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ErrorAt != out[j].ErrorAt {
			return out[i].ErrorAt < out[j].ErrorAt
		}
		return out[i].Session < out[j].Session
	})
	return out, nil
}

// cmdRetry runs again each session whose last attempt failed, one at a time, in the
// mode that failed. --dry-run lists them and sends no summary request.
func cmdRetry(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("retry", flag.ContinueOnError)
	fs.SetOutput(stderr)
	project := fs.String("project", "", "only sessions of this engram project")
	dry := fs.Bool("dry-run", false, "list the sessions that would be retried and make no LLM call")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem retry:", err)
		return 1
	}
	warnConfig(cfg, stderr)
	statePath, err := statePath()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem retry:", err)
		return 1
	}
	waiting, err := waitingSessions(statePath)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem retry:", err)
		return 1
	}
	eng := newEngram(10 * time.Second)
	type item struct {
		st      sessionState
		project string
	}
	var todo []item
	for _, st := range waiting {
		p, _ := eng.projectFor(st.CWD) // engram may be down; the project then shows as unknown
		if *project != "" && p != *project {
			continue
		}
		todo = append(todo, item{st, p})
	}
	if len(todo) == 0 {
		fmt.Fprintln(stdout, "no sessions waiting for retry")
		return 0
	}
	if *dry {
		for _, it := range todo {
			fmt.Fprintf(stdout, "would retry session %s: project %s, agent %s, %s mode, failed %s: %s\n",
				it.st.Session, nameOr(it.project), it.st.Agent, modeOf(it.st), it.st.ErrorAt, it.st.LastError)
		}
		fmt.Fprintf(stdout, "%d sessions would be retried (dry run, no LLM call)\n", len(todo))
		return 0
	}
	failed := 0
	for i, it := range todo {
		fmt.Fprintf(stdout, "[%d/%d] session %s (project %s, %s mode): ", i+1, len(todo), it.st.Session, nameOr(it.project), modeOf(it.st))
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		h := hookInput{SessionID: it.st.Session, CWD: it.st.CWD, TranscriptPath: it.st.Transcript}
		err := runRecorded(ctx, cfg, eng, statePath, modeOf(it.st), it.st.Agent, h, it.st.Transcript, stderr)
		cancel()
		var skipped errSkip
		switch {
		case errors.As(err, &skipped):
			fmt.Fprintln(stdout, "skipped: "+skipped.reason)
		case err != nil:
			failed++
			fmt.Fprintln(stdout, "failed: "+err.Error())
		default:
			fmt.Fprintln(stdout, "ok")
		}
	}
	fmt.Fprintf(stdout, "retry: %d sessions, %d failed\n", len(todo), failed)
	if failed > 0 {
		return 1
	}
	return 0
}

// modeOf is the mode a retry runs in: the mode of the failed attempt, "end" when unset.
func modeOf(st sessionState) string {
	if st.Mode == "checkpoint" {
		return "checkpoint"
	}
	return "end"
}

func nameOr(p string) string {
	if p == "" {
		return "unknown"
	}
	return p
}
