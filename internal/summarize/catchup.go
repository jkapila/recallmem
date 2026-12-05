package summarize

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/jkapila/recallmem/internal/agents"
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
)

// A session that ends without its end event (terminal closed, process killed, crash)
// keeps its checkpoint summaries but never gets the final summary. At session start,
// inject starts a detached catch-up pass that runs the end summary for such sessions.

// CatchUpQuiet is how long a transcript must be unchanged before the pass takes the
// session: a live session keeps writing, so a recent change means it may still be running.
const CatchUpQuiet = 30 * time.Minute

// CatchUpEvery is the least time between two passes, for all agents and folders together.
const CatchUpEvery = 10 * time.Minute

// catchUpMax limits the sessions of one pass, oldest first, so one start never floods the LLM.
const catchUpMax = 5

// StartCatchUp starts the pass detached. A variable so tests can see the call.
var StartCatchUp = state.StartDetached

// CatchUpState is catchup.json: when the last pass began and how many sessions all passes took.
type CatchUpState struct {
	Last   string `json:"last"`
	Caught int    `json:"caught"`
}

// CatchUpPath is the file that holds CatchUpState, beside done.json.
func CatchUpPath(statePath string) string {
	return filepath.Join(filepath.Dir(statePath), "catchup.json")
}

// LoadCatchUp reads catchup.json. A missing file is empty.
func LoadCatchUp(path string) (CatchUpState, error) {
	var c CatchUpState
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(data, &c)
}

func (c CatchUpState) save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// recent reports whether a pass began less than CatchUpEvery ago.
func (c CatchUpState) recent() bool {
	t, err := time.Parse(time.RFC3339Nano, c.Last)
	return err == nil && state.Now().Sub(t) < CatchUpEvery
}

// LaunchCatchUp starts `recallmem catchup` and returns at once. current is the session
// that is starting now; the pass leaves it alone. Within CatchUpEvery of the last pass it starts nothing.
func LaunchCatchUp(current string, stderr io.Writer) {
	sp, err := state.StatePath()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem inject: catch-up:", err)
		return
	}
	if c, err := LoadCatchUp(CatchUpPath(sp)); err == nil && c.recent() {
		return
	}
	logPath, err := state.SummarizeLogPath()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem inject: catch-up:", err)
		return
	}
	if err := StartCatchUp([]string{"catchup", "--session", current}, logPath); err != nil {
		fmt.Fprintln(stderr, "recallmem inject: catch-up:", err)
	}
}

// catchUpSessions lists the sessions the pass takes, oldest transcript first: not done,
// no recorded failure (retry's) and not waiting for allow (allow's), not current, and a
// transcript that exists and was last written at least CatchUpQuiet ago. Antigravity
// sessions are the sweep's.
func catchUpSessions(statePath, current string) ([]SessionState, error) {
	done, err := state.LoadState(statePath)
	if err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(SessionsDirFrom(statePath), "*.json"))
	if err != nil {
		return nil, err
	}
	type item struct {
		st SessionState
		at time.Time
	}
	var items []item
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var st SessionState
		if json.Unmarshal(data, &st) != nil || st.Session == "" || st.Session == current ||
			st.Agent == "" || st.Agent == agents.AgentAntigravity || st.Transcript == "" ||
			st.LastError != "" || st.WaitingAllow != "" {
			continue
		}
		if _, ok := done[st.Session]; ok {
			continue
		}
		fi, err := os.Stat(st.Transcript)
		if err != nil || state.Now().Sub(fi.ModTime()) < CatchUpQuiet {
			continue
		}
		items = append(items, item{st, fi.ModTime()})
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].at.Equal(items[j].at) {
			return items[i].at.Before(items[j].at)
		}
		return items[i].st.Session < items[j].st.Session
	})
	var out []SessionState
	for _, it := range items {
		out = append(out, it.st)
	}
	return out, nil
}

// CatchUpRun summarizes up to catchUpMax stale sessions in mode "end", through
// runRecorded: a failure is recorded for retry, an unlisted project becomes
// waiting_allow, a missing transcript is marked done. It does nothing within CatchUpEvery of the last pass.
func CatchUpRun(ctx context.Context, cfg config.Config, eng store.Store, statePath, current string, logw io.Writer) error {
	path := CatchUpPath(statePath)
	c, err := LoadCatchUp(path)
	if err != nil {
		return err
	}
	if c.recent() {
		return nil
	}
	c.Last = state.Now().UTC().Format(time.RFC3339Nano)
	if err := c.save(path); err != nil { // claimed before the work, so a slow pass is not started twice
		return err
	}
	list, err := catchUpSessions(statePath, current)
	if err != nil {
		return err
	}
	if len(list) > catchUpMax {
		list = list[:catchUpMax]
	}
	for _, st := range list {
		fmt.Fprintf(logw, "recallmem: catch-up: session %s (%s) ended without its end event; summarizing\n", st.Session, st.Agent)
		h := agents.HookInput{SessionID: st.Session, CWD: st.CWD, TranscriptPath: st.Transcript}
		if err := runRecorded(ctx, cfg, eng, statePath, "end", st.Agent, h, st.Transcript, logw); err != nil {
			fmt.Fprintf(logw, "recallmem: catch-up: session %s: %v\n", st.Session, err)
		}
		c.Caught++
		if err := c.save(path); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return nil
}

// CmdCatchUp is the detached run that inject starts. A second run is left out by a lock.
func CmdCatchUp(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("catchup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	session := fs.String("session", "", "the session that is starting; it is left alone")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem catchup:", err)
		return 1
	}
	config.WarnKeyPerms(cfg, stderr)
	config.WarnConfig(cfg, stderr)
	sp, err := state.StatePath()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem catchup:", err)
		return 1
	}
	release, ok, err := AcquireLock(LockPath(SessionsDirFrom(sp), "catchup"), 0)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem catchup:", err)
		return 1
	}
	if !ok {
		fmt.Fprintln(stderr, "recallmem: catch-up skipped: another pass holds the lock")
		return 0
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	if err := CatchUpRun(ctx, cfg, store.NewEngram(10*time.Second), sp, *session, stderr); err != nil {
		fmt.Fprintln(stderr, "recallmem catchup:", err)
		return 1
	}
	return 0
}
