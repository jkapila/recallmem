package summarize

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/jkapila/recallmem/internal/agents"
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
)

// runRecorded runs one summary in mode "end" or "checkpoint". A real failure is
// written to the session state file (error, time and mode) so `recallmem retry` can
// run the session again. A skipped session is not a failure and is not recorded.
// summarize-run, the Antigravity sweep and retry all go through here.
func runRecorded(ctx context.Context, cfg config.Config, eng store.Store, statePath, mode, agent string, h agents.HookInput, transcript string, logw io.Writer) error {
	var err error
	if mode == "checkpoint" {
		err = RunCheckpointSummary(ctx, cfg, eng, statePath, agent, h, transcript, logw)
	} else {
		err = RunSummary(ctx, cfg, eng, statePath, agent, h, transcript, logw)
	}
	var skipped errSkip
	if err == nil {
		if st, lerr := LoadSession(SessionsDirFrom(statePath), h.SessionID); lerr == nil && st.WaitingAllow != "" {
			_ = updateSession(SessionsDirFrom(statePath), h.SessionID, func(s *SessionState) { s.WaitingAllow = "" })
		}
		return nil
	}
	if errors.As(err, &skipped) {
		if skipped.waitProject == "" {
			return err
		}
		// Keep the session until its project is allowed. No conversation text is stored.
		if rerr := updateSession(SessionsDirFrom(statePath), h.SessionID, func(s *SessionState) {
			s.Session, s.Agent, s.CWD = h.SessionID, agent, h.CWD
			if transcript != "" {
				s.Transcript = transcript
			}
			s.Mode = mode
			s.WaitingAllow = skipped.waitProject
		}); rerr != nil {
			fmt.Fprintf(logw, "recallmem: session %s: waiting state not recorded: %v\n", h.SessionID, rerr)
		}
		return err
	}
	rerr := updateSession(SessionsDirFrom(statePath), h.SessionID, func(s *SessionState) {
		s.Session, s.Agent, s.CWD = h.SessionID, agent, h.CWD
		if transcript != "" {
			s.Transcript = transcript
		}
		s.Mode = mode
		s.LastError = err.Error()
		s.ErrorAt = state.Now().UTC().Format(time.RFC3339)
	})
	if rerr != nil {
		fmt.Fprintf(logw, "recallmem: session %s: failure not recorded: %v\n", h.SessionID, rerr)
	}
	return err
}

// StartRetry starts `recallmem retry` detached; tests replace it.
var StartRetry = state.StartDetached

// CountWaitingAllow is the number of unfinished sessions waiting for project to be allowed.
func CountWaitingAllow(statePath, project string) int {
	n := 0
	ws, _ := WaitingSessions(statePath)
	for _, st := range ws {
		if st.WaitingAllow == project {
			n++
		}
	}
	return n
}

// WaitingSessions lists the sessions whose last attempt failed or that wait for their
// project to be allowed, and that are not in done.json, oldest failure first.
func WaitingSessions(statePath string) ([]SessionState, error) {
	done, err := state.LoadState(statePath)
	if err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(SessionsDirFrom(statePath), "*.json"))
	if err != nil {
		return nil, err
	}
	var out []SessionState
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var st SessionState
		if json.Unmarshal(data, &st) != nil || st.Session == "" || (st.LastError == "" && st.WaitingAllow == "") {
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

// CmdRetry runs again each session whose last attempt failed, one at a time, in the
// mode that failed. --dry-run lists them and sends no summary request.
func CmdRetry(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("retry", flag.ContinueOnError)
	fs.SetOutput(stderr)
	project := fs.String("project", "", "only sessions of this engram project")
	dry := fs.Bool("dry-run", false, "list the sessions that would be retried and make no LLM call")
	clear := fs.Bool("clear", false, "drop failed sessions from the retry queue for good (marks them done)")
	withWaiting := fs.Bool("waiting", false, "with --clear: include sessions waiting for allow")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem retry:", err)
		return 1
	}
	config.WarnConfig(cfg, stderr)
	statePath, err := state.StatePath()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem retry:", err)
		return 1
	}
	waiting, err := WaitingSessions(statePath)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem retry:", err)
		return 1
	}
	eng := store.NewEngram(10 * time.Second)
	type item struct {
		st      SessionState
		project string
	}
	var todo []item
	var stillWaiting []SessionState
	for _, st := range waiting {
		p, _ := sessionProject(eng, st.Project, st.CWD) // engram may be down; the project then shows as unknown
		if *project != "" && p != *project {
			continue
		}
		if *clear {
			if st.LastError != "" || *withWaiting {
				todo = append(todo, item{st, p})
			}
			continue
		}
		if st.LastError == "" && !cfg.IsLocal() && !slices.Contains(cfg.RemoteProjects, p) {
			stillWaiting = append(stillWaiting, st) // not allowed yet: stays waiting, never sent
			continue
		}
		todo = append(todo, item{st, p})
	}
	if *clear {
		for _, it := range todo {
			if *dry {
				fmt.Fprintf(stdout, "would clear session %s: project %s, %s\n", it.st.Session, nameOr(it.project), nameOr(it.st.LastError))
			} else if err := state.MarkDone(statePath, it.st.Session); err != nil {
				fmt.Fprintln(stderr, "recallmem retry:", err)
				return 1
			}
		}
		if *dry {
			fmt.Fprintf(stdout, "%d sessions would be cleared (dry run, nothing written)\n", len(todo))
		} else {
			fmt.Fprintf(stdout, "cleared %d sessions\n", len(todo))
		}
		return 0
	}
	if *dry {
		for _, st := range stillWaiting {
			fmt.Fprintf(stdout, "waiting for allow: session %s, project %s\n", st.Session, nameOr(st.WaitingAllow))
		}
	}
	if len(todo) == 0 {
		fmt.Fprintln(stdout, "no sessions waiting for retry")
		return 0
	}
	if *dry {
		for _, it := range todo {
			fmt.Fprintf(stdout, "would retry session %s: project %s, agent %s, %s mode, failed %s: %s\n",
				it.st.Session, nameOr(it.project), it.st.Agent, modeOf(it.st), it.st.ErrorAt, nameOr(it.st.LastError))
		}
		fmt.Fprintf(stdout, "%d sessions would be retried (dry run, no LLM call)\n", len(todo))
		return 0
	}
	failed := 0
	for i, it := range todo {
		fmt.Fprintf(stdout, "[%d/%d] session %s (project %s, %s mode): ", i+1, len(todo), it.st.Session, nameOr(it.project), modeOf(it.st))
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		h := agents.HookInput{SessionID: it.st.Session, CWD: it.st.CWD, TranscriptPath: it.st.Transcript}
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
func modeOf(st SessionState) string {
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
