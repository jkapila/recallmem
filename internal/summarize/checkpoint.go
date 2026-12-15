package summarize

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jkapila/recallmem/internal/agents"
	"github.com/jkapila/recallmem/internal/brief"
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/transcripts"
)

// A checkpoint is a rolling summary written during a session, from the Stop hook.
// The fast path below runs on every turn: it reads only the transcript lines added
// since the last checkpoint and starts summarize-run detached when a threshold is
// reached. It never calls the LLM itself.

// SessionState is kept per session in <state>/recallmem/sessions/<id>.json.
type SessionState struct {
	Offset       int64  `json:"offset"`                 // transcript bytes already summarized (whole lines only)
	Checkpointed string `json:"checkpointed,omitempty"` // RFC 3339 time of the last checkpoint, or of the first sighting
	Summary      string `json:"summary,omitempty"`      // the session summary as last saved; the next one merges into it

	// The fast path (PostToolUse, Stop) scans from ScanOffset and keeps running counts
	// until a checkpoint succeeds. Offset is only for summaries.
	ScanOffset    int64  `json:"scan_offset,omitempty"`
	PendingTools  int    `json:"pending_tools,omitempty"`  // tool calls since the last successful checkpoint
	PendingTokens int    `json:"pending_tokens,omitempty"` // estimated new text since the last successful checkpoint
	LastScan      string `json:"last_scan,omitempty"`      // RFC 3339 time of the last scan; a scan under scanDebounce ago is skipped

	// What retry needs to run the session again, and why its last attempt failed.
	Session    string `json:"session,omitempty"`
	Agent      string `json:"agent,omitempty"`
	CWD        string `json:"cwd,omitempty"`
	Transcript string `json:"transcript,omitempty"`
	Mode       string `json:"mode,omitempty"` // "end" or "checkpoint": the mode of the failed attempt
	LastError  string `json:"last_error,omitempty"`
	// WaitingAllow is the engram project whose session was skipped only because it is not in
	// privacy.remote_projects. Retry summarizes the session once the project is allowed.
	WaitingAllow string `json:"waiting_allow,omitempty"`
	ErrorAt      string `json:"error_at,omitempty"`
	Project      string `json:"project,omitempty"` // the engram project the session was first saved under; engram rejects a later save under another (409)
}

// lockStale is how old a lock file may be before it is ignored (a crashed run).
const lockStale = 10 * time.Minute

// scanDebounce is the least time between two fast-path scans of one session. A hook
// that fires within it returns before it reads the transcript.
const scanDebounce = 15 * time.Second

// StartCheckpoint starts summarize-run for a checkpoint. A variable so tests can see the call.
var StartCheckpoint = state.StartDetached

// SessionsDirFrom returns the sessions folder that sits beside the done state file.
func SessionsDirFrom(statePath string) string {
	return filepath.Join(filepath.Dir(statePath), "sessions")
}

func SessionsDir() (string, error) {
	sp, err := state.StatePath()
	if err != nil {
		return "", err
	}
	return SessionsDirFrom(sp), nil
}

// sessionFileName keeps a session id to one file name.
func sessionFileName(id string) string {
	return strings.NewReplacer("/", "_", `\`, "_", ":", "_", "..", "_").Replace(id)
}

func LoadSession(dir, id string) (SessionState, error) {
	var st SessionState
	data, err := os.ReadFile(filepath.Join(dir, sessionFileName(id)+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	// Decoder, not Unmarshal: it ignores trailing bytes left by a racing writer.
	return st, json.NewDecoder(bytes.NewReader(data)).Decode(&st)
}

// SaveSession writes the state through a temp file, so a crash never leaves half a file.
func SaveSession(dir, id string, st SessionState) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, sessionFileName(id)+".json")
	f, err := os.CreateTemp(dir, sessionFileName(id)+".*.tmp") // unique name: concurrent hooks no longer share one temp file
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(f.Name())
		return werr
	}
	return os.Rename(f.Name(), path)
}

func LockPath(dir, id string) string {
	return filepath.Join(dir, sessionFileName(id)+".lock")
}

// lockFresh reports whether a lock file exists and is not stale.
func lockFresh(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && state.Now().Sub(fi.ModTime()) < lockStale
}

// AcquireLock creates the lock file exclusively. A stale lock is taken over. If the
// lock is held, it polls for up to wait, then returns ok=false.
func AcquireLock(path string, wait time.Duration) (release func(), ok bool, err error) {
	deadline := time.Now().Add(wait)
	for {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, false, err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintf(f, "%d\n", os.Getpid())
			f.Close()
			return func() { os.Remove(path) }, true, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, false, err
		}
		if fi, serr := os.Stat(path); serr == nil && state.Now().Sub(fi.ModTime()) >= lockStale {
			if rerr := os.Remove(path); rerr != nil {
				return nil, false, rerr
			}
			continue
		}
		if time.Now().After(deadline) {
			return nil, false, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// readSince returns the transcript bytes from offset. Unless final is set, only
// complete lines are returned, so a line still being written is left for next time.
// consumed is how many bytes the returned data covers.
func readSince(path string, offset int64, final bool) ([]byte, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, fmt.Errorf("transcript: %w", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if offset > fi.Size() {
		return nil, 0, fmt.Errorf("transcript is %d bytes, shorter than the checkpoint offset %d", fi.Size(), offset)
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, 0, err
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, 0, err
	}
	if final {
		return data, int64(len(data)), nil
	}
	i := bytes.LastIndexByte(data, '\n')
	if i < 0 {
		return nil, 0, nil
	}
	data = data[:i+1]
	return data, int64(len(data)), nil
}

// fitOffset returns offset, or 0 when the transcript is now shorter than it. Antigravity
// can rewrite transcript.jsonl smaller, so a saved offset may point past the end. The
// file is then read from the start, and the log says so.
func fitOffset(path string, offset int64, id string, logw io.Writer) (int64, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, fmt.Errorf("transcript: %w", err)
	}
	if offset > fi.Size() {
		fmt.Fprintf(logw, "recallmem: session %s: transcript shrank, re-reading from start (saved offset %d, file %d bytes)\n", id, offset, fi.Size())
		return 0, nil
	}
	return offset, nil
}

// countTools counts the tool calls in transcript lines: Claude's tool_use blocks in
// assistant messages, and Codex's function_call and custom_tool_call items.
func countTools(agent string, data []byte) int {
	n := 0
	_ = transcripts.EachLine(bytes.NewReader(data), func(line []byte) {
		switch agent {
		case agents.AgentClaude:
			var m struct {
				Type    string `json:"type"`
				Message struct {
					Content json.RawMessage `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(line, &m) != nil || m.Type != "assistant" {
				return
			}
			var blocks []struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(m.Message.Content, &blocks) != nil {
				return
			}
			for _, b := range blocks {
				if b.Type == "tool_use" {
					n++
				}
			}
		case agents.AgentCodex:
			var m transcripts.CodexLine
			if json.Unmarshal(line, &m) == nil && m.Type == "response_item" &&
				(m.Payload.Type == "function_call" || m.Payload.Type == "custom_tool_call") {
				n++
			}
		}
	})
	return n
}

// estimateTokens is the size of the turns' text at 4 characters per token.
func estimateTokens(turns []transcripts.Turn) int {
	n := 0
	for _, t := range turns {
		n += utf8.RuneCountInString(t.Text)
	}
	return n / 4
}

// ended reports whether the session is in done.json and no hook has scanned it since.
// Catch-up marks a session done after CatchUpQuiet without writes, but the user can come
// back to it; a scan after the done time reopens it for checkpoints and the end summary.
// Seconds are compared, as done.json keeps no more; a missing time counts as ended.
func ended(done map[string]string, id string, st SessionState) bool {
	at, ok := done[id]
	if !ok {
		return false
	}
	d, err := time.Parse(time.RFC3339, at)
	scan, serr := time.Parse(time.RFC3339Nano, st.LastScan)
	return err != nil || serr != nil || !scan.Truncate(time.Second).After(d)
}

// checkpointDue reports whether a threshold is reached. The time is compared
// with the last checkpoint, so a state with no time must be given one first.
func checkpointDue(st SessionState, cfg config.CheckpointConfig, at time.Time) bool {
	if st.PendingTools >= cfg.EveryTools {
		return true
	}
	last, err := time.Parse(time.RFC3339, st.Checkpointed)
	return err == nil && at.Sub(last) >= time.Duration(cfg.EveryMinutes)*time.Minute
}

// CmdCheckpoint is the PostToolUse, Stop and PreCompact hook. It returns at once: it either does nothing or
// starts summarize-run --mode checkpoint detached.
func CmdCheckpoint(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("checkpoint", flag.ContinueOnError)
	fs.SetOutput(stderr)
	agent := fs.String("agent", "", "claude, codex or antigravity")
	if fs.Parse(args) != nil {
		return 0
	}
	if *agent == agents.AgentAntigravity {
		// Antigravity expects a JSON object back from every hook, so the reply is {} whatever happens.
		defer fmt.Fprint(stdout, "{}")
	}
	if err := agents.ValidAgent(*agent); err != nil {
		fmt.Fprintln(stderr, "recallmem checkpoint:", err)
		return 0 // hooks must never fail the session
	}
	h, err := agents.ReadHook(stdin)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem checkpoint:", err)
		return 0
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem checkpoint:", err)
		return 0
	}
	if !cfg.Checkpoint.Enabled {
		return 0
	}
	if err := CheckpointIfDueTo(cfg, *agent, h, stderr); err != nil {
		fmt.Fprintln(stderr, "recallmem checkpoint:", err)
	}
	return 0
}

// CheckpointIfDue is the fast path, run on every PostToolUse and Stop hook. It returns
// before it reads the transcript when the last scan was under scanDebounce ago.
// Otherwise it reads only the bytes after ScanOffset, adds them to the pending counters,
// and starts summarize-run detached when a threshold is reached. No LLM call, no engram call.
func CheckpointIfDue(cfg config.Config, agent string, h agents.HookInput) error {
	return CheckpointIfDueTo(cfg, agent, h, os.Stderr)
}

// CheckpointIfDueTo is checkpointIfDue with a log writer for the shrink notice.
func CheckpointIfDueTo(cfg config.Config, agent string, h agents.HookInput, logw io.Writer) error {
	dir, err := SessionsDir()
	if err != nil {
		return err
	}
	st, err := LoadSession(dir, h.SessionID)
	if err != nil {
		return err
	}
	at := state.Now()
	// PreCompact fires once before the context is compacted, so it is never debounced or held by a threshold.
	compact := h.HookEventName == "PreCompact"
	if last, err := time.Parse(time.RFC3339Nano, st.LastScan); err == nil && at.Sub(last) < scanDebounce && !compact {
		return nil
	}
	if lockFresh(LockPath(dir, h.SessionID)) {
		return nil // a checkpoint is already running for this session
	}
	transcript, err := transcripts.TranscriptPath(agent, h)
	if err != nil {
		return err
	}
	if st.Checkpointed == "" {
		// First sighting: the minutes clock starts here. Saved so it survives the process.
		st.Checkpointed = at.UTC().Format(time.RFC3339)
	}
	off, err := fitOffset(transcript, st.ScanOffset, h.SessionID, logw)
	if err != nil {
		return err
	}
	data, consumed, err := readSince(transcript, off, false)
	if err != nil {
		return err
	}
	turns, err := transcripts.ParseTranscript(agent, bytes.NewReader(data))
	if err != nil {
		return err
	}
	turns, _ = transcripts.HidePrivate(turns)
	st.ScanOffset = off + consumed
	st.PendingTools += countTools(agent, data)
	st.PendingTokens += estimateTokens(turns)
	st.LastScan = at.UTC().Format(time.RFC3339Nano)
	st.Session, st.Agent, st.CWD, st.Transcript = h.SessionID, agent, h.CWD, transcript
	if err := SaveSession(dir, h.SessionID, st); err != nil {
		return err
	}
	if !compact && (!checkpointDue(st, cfg.Checkpoint, at) || st.PendingTokens < cfg.Checkpoint.MinNewTokens) {
		return nil // keep counting; the next hook checks again
	}
	logPath, err := state.SummarizeLogPath()
	if err != nil {
		return err
	}
	run := []string{"summarize-run", "--mode", "checkpoint", "--agent", agent,
		"--session", h.SessionID, "--cwd", h.CWD, "--transcript", transcript}
	return StartCheckpoint(run, logPath)
}

// updateSession loads the session state, applies change and saves it. It reloads first,
// so fields another process wrote since this run began are kept.
func updateSession(dir, id string, change func(*SessionState)) error {
	st, err := LoadSession(dir, id)
	if err != nil {
		return err
	}
	change(&st)
	return SaveSession(dir, id, st)
}

// RunCheckpointSummary is summarize-run --mode checkpoint. It summarizes the
// transcript since the last checkpoint, merges it into the session summary, and
// saves the offset and time only after that succeeds.
func RunCheckpointSummary(ctx context.Context, cfg config.Config, eng store.Store, statePath, agent string, h agents.HookInput, transcript string, logw io.Writer) error {
	if !cfg.Checkpoint.Enabled {
		return nil
	}
	done, err := state.LoadState(statePath)
	if err != nil {
		return err
	}
	if transcript == "" {
		if transcript, err = transcripts.TranscriptPath(agent, h); err != nil {
			return err
		}
	}
	dir := SessionsDirFrom(statePath)
	release, ok, err := AcquireLock(LockPath(dir, h.SessionID), 0)
	if err != nil {
		return err
	}
	if !ok {
		fmt.Fprintf(logw, "recallmem: session %s checkpoint skipped: another run holds the lock\n", h.SessionID)
		return nil
	}
	defer release()

	st, err := LoadSession(dir, h.SessionID)
	if err != nil {
		return err
	}
	if ended(done, h.SessionID, st) {
		return nil // the session already ended; SessionEnd owns the rest
	}
	off, err := fitOffset(transcript, st.Offset, h.SessionID, logw)
	if err != nil {
		return err
	}
	data, consumed, err := readSince(transcript, off, false)
	if err != nil {
		return err
	}
	transcriptInfo, err := os.Stat(transcript)
	if err != nil {
		return err
	}
	turns, err := transcripts.ParseTranscript(agent, bytes.NewReader(data))
	if err != nil {
		return err
	}
	turns, private := transcripts.HidePrivate(turns)
	saveMarkers(eng, st.Project, h.CWD, h.SessionID, turns, transcriptInfo.ModTime(), logw)
	if len(turns) == 0 {
		// Nothing to say, so the offset moves on. This is not a failure.
		return updateSession(dir, h.SessionID, func(s *SessionState) {
			s.Offset = off + consumed
			s.Checkpointed = state.Now().UTC().Format(time.RFC3339)
			s.PendingTools, s.PendingTokens = 0, 0
		})
	}
	if n := estimateTokens(turns); n < MinSummaryTokens {
		// Too little to summarize yet. The offset stays, so the text is kept for the next checkpoint.
		fmt.Fprintf(logw, "recallmem: session %s: skipped, too short (%d tokens)\n", h.SessionID, n)
		return nil
	}
	project, err := sessionProject(eng, st.Project, h.CWD)
	if err != nil {
		return err
	}
	turns, err = prepareTurns(cfg, project, h.CWD, h.SessionID, turns, private, logw)
	if err != nil {
		return err
	}
	summary, err := mergeSummary(ctx, cfg, project, h.SessionID, st.Summary, turns, logw)
	if err != nil {
		return err
	}
	summary = saveFacts(eng, project, h.CWD, h.SessionID, summary, transcriptInfo.ModTime(), logw)
	summary = withEnded(summary, transcriptInfo.ModTime())
	if err := eng.SaveSummary(h.SessionID, project, h.CWD, summary); err != nil {
		return err
	}
	if err := brief.UpdateBrief(ctx, cfg, eng, project, h.CWD, summary, logw); err != nil {
		fmt.Fprintf(logw, "recallmem: session %s: project brief not updated: %v\n", h.SessionID, err)
	}
	fmt.Fprintf(logw, "recallmem: session %s checkpoint saved (%d bytes of transcript)\n", h.SessionID, consumed)
	return updateSession(dir, h.SessionID, func(s *SessionState) {
		s.Offset = off + consumed
		s.Summary = summary
		s.Checkpointed = state.Now().UTC().Format(time.RFC3339)
		s.PendingTools, s.PendingTokens = 0, 0
		s.LastError, s.ErrorAt = "", ""
		s.Project = project
	})
}

// sessionProject keeps a session on its first project, even after it cds into a folder that names another.
func sessionProject(eng store.Store, pinned, cwd string) (string, error) {
	if pinned != "" {
		return pinned, nil
	}
	return eng.ProjectFor(cwd)
}
