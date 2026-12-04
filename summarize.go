package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"
)

const summaryPrompt = `You write a short handoff note about a coding-agent session for the next agent that works on the same project.
Use exactly these markdown headings, in this order, and nothing else: ## Goal, ## Investigated, ## Learned, ## Accomplished, ## Next steps, ## Relevant files.
No title line, no word or byte counts.

Sections:

## Goal
One sentence: what was being built or fixed.

## Investigated
Bullet list of what was looked at or tried, and what it showed.

## Learned
Bullet list of facts about the code or the project that a future agent must know.

## Accomplished
Bullet list of what was completed, with the key details.

## Next steps
Bullet list of what remains.

## Relevant files
Bullet list of file paths mentioned in the session.

Tag a notable item by putting one of these at the start of its bullet: [decision], [gotcha], [bugfix] or [discovery].
Use a tag only when the item fits it, and only for items that matter later. Write "None" for a section with nothing to say.

Keep the whole note under 300 words. Do not invent facts that are not in the transcript.
`

// minSummaryTokens is the least new conversation text (estimated tokens) worth a
// summary. A variable so tests can set it to 0.
var minSummaryTokens = 200

// errSkip means the session is left unsummarized on purpose. It is not marked
// done, so it can be summarized later.
type errSkip struct{ reason string }

func (e errSkip) Error() string { return e.reason }

// runSummary summarizes one session and saves it to engram. Any failure leaves
// the session unmarked, so a later run can try again. logw gets one line per
// session: the redaction counts, and the reason for a skip.
func runSummary(ctx context.Context, cfg Config, eng *engram, statePath string, agent string, h hookInput, transcript string, logw io.Writer) error {
	done, err := loadState(statePath)
	if err != nil {
		return err
	}
	if _, ok := done[h.SessionID]; ok {
		return nil
	}
	if transcript == "" {
		if transcript, err = transcriptPath(agent, h); err != nil {
			return err
		}
	}
	// Checkpoints may have summarized the start of the session. Then only the rest is read,
	// and it is merged into the saved session summary.
	dir := sessionsDirFrom(statePath)
	release, ok, err := acquireLock(lockPath(dir, h.SessionID), 5*time.Minute)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("session %s: a checkpoint is still running; try again later", h.SessionID)
	}
	defer release()
	st, err := loadSession(dir, h.SessionID)
	if err != nil {
		return err
	}
	var prev string
	var offset int64
	if st.Summary != "" && st.Offset > 0 {
		prev, offset = st.Summary, st.Offset
		fmt.Fprintf(logw, "recallmem: session %s: merging the transcript after the last checkpoint\n", h.SessionID)
	}
	data, _, err := readSince(transcript, offset, true)
	if err != nil {
		return err
	}
	turns, err := parseTranscript(agent, bytes.NewReader(data))
	if err != nil {
		return err
	}
	turns, private := hidePrivate(turns)
	if n := estimateTokens(turns); len(turns) == 0 || n < minSummaryTokens {
		fmt.Fprintf(logw, "recallmem: session %s: skipped, too short (%d tokens)\n", h.SessionID, n)
		return markDone(statePath, h.SessionID) // nothing worth a summary; do not retry
	}
	project, err := eng.projectFor(h.CWD)
	if err != nil {
		return err
	}
	turns, err = prepareTurns(cfg, project, h.SessionID, turns, private, logw)
	if err != nil {
		return err
	}
	summary, err := mergeSummary(ctx, cfg, h.SessionID, prev, turns, logw)
	if err != nil {
		return err
	}
	if err := eng.saveSummary(h.SessionID, project, h.CWD, summary); err != nil {
		return err
	}
	// The summary is kept even if the brief fails; the session is still done.
	if err := updateBrief(ctx, cfg, eng, project, h.CWD, summary, logw); err != nil {
		fmt.Fprintf(logw, "recallmem: session %s: project brief not updated: %v\n", h.SessionID, err)
	}
	return markDone(statePath, h.SessionID)
}

// prepareTurns applies the privacy policy to the turns before any LLM call: the
// project allow-list for a remote endpoint, then redaction. It returns a errSkip
// when the session must not be sent.
func prepareTurns(cfg Config, project, sessionID string, turns []Turn, private int, logw io.Writer) ([]Turn, error) {
	remote := !cfg.isLocal()
	if remote && !slices.Contains(cfg.RemoteProjects, project) {
		return nil, skip(logw, sessionID, "remote base_url and project "+project+" is not in privacy.remote_projects")
	}
	if !cfg.Redact && !remote {
		fmt.Fprintf(logw, "recallmem: session %s private=%d redaction off (local base_url)\n", sessionID, private)
		return turns, nil
	}
	var hits []string
	for i := range turns {
		var found []string
		turns[i].Text, found = redact(turns[i].Text)
		hits = append(hits, found...)
	}
	fmt.Fprintf(logw, "recallmem: session %s private=%d redacted: %s\n", sessionID, private, hitSummary(hits))
	// Fail closed only for an unterminated PEM key: masking may have cut it short. Other hits are already masked.
	for _, rule := range hits {
		if remote && rule == "pem-partial" {
			return nil, skip(logw, sessionID, "remote base_url and redaction unsure ("+rule+" found)")
		}
	}
	return turns, nil
}

// mergeSummary writes the session summary for turns. With no previous summary it is
// a fresh summary of the transcript. With one, the model gets the previous summary and
// only the new turns, and returns the full updated summary in the same sections.
func mergeSummary(ctx context.Context, cfg Config, sessionID, prev string, turns []Turn, logw io.Writer) (string, error) {
	system := summaryPrompt
	if prev != "" {
		system += mergePrompt
	}
	// The transcript budget has to leave room for the prompt and the previous summary inside llm.max_input_tokens.
	overhead := len(system) / 4
	if prev != "" {
		overhead += len(prev) / 4
	}
	before := renderTurns(turns)
	turns = trimTail(turns, cfg.MaxInputTokens-overhead)
	if renderTurns(turns) != before {
		fmt.Fprintf(logw, "recallmem: session %s transcript trimmed to the newest turns\n", sessionID)
	}
	user := renderTurns(turns)
	if prev != "" {
		user = "CURRENT SUMMARY:\n" + prev + "\n\nNEW TRANSCRIPT:\n" + user
	}
	return sectionReply(ctx, cfg, summarySet, system, user, cfg.MaxOutputTokens, logw)
}

// mergePrompt is added to summaryPrompt when a previous summary is merged in.
const mergePrompt = `

You are updating an existing summary of this same session. The user message holds CURRENT SUMMARY, the summary so far, and NEW TRANSCRIPT, what happened since. Reply with the full updated summary in the same headings. Keep what is still true, add what is new, and do not repeat an item.
`

func skip(logw io.Writer, session, reason string) error {
	fmt.Fprintf(logw, "recallmem: session %s skipped: %s\n", session, reason)
	return errSkip{reason}
}

// startDetached re-runs this binary in a new session and returns without waiting.
// Its output goes to logPath. RECALLMEM_INNER is not set here: summarize-run must run.
func startDetached(args []string, logPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return err
	}
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close() // the child keeps its own copy of the descriptor
	cmd := exec.Command(exe, args...)
	cmd.Stdout = logf
	cmd.Stderr = logf
	cmd.SysProcAttr = detachAttr()
	return cmd.Start()
}

func cmdSummarize(args []string, stdin io.Reader, stderr io.Writer) int {
	fs := flag.NewFlagSet("summarize", flag.ContinueOnError)
	fs.SetOutput(stderr)
	agent := fs.String("agent", "", "claude or codex")
	if fs.Parse(args) != nil {
		return 0
	}
	if err := validAgent(*agent); err != nil {
		fmt.Fprintln(stderr, "recallmem summarize:", err)
		return 0 // hooks must never fail the session
	}
	h, err := readHook(stdin)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem summarize:", err)
		return 0
	}
	logPath, err := userDir("XDG_STATE_HOME", filepath.Join(".local", "state"), "recallmem", "summarize.log")
	if err != nil {
		fmt.Fprintln(stderr, "recallmem summarize:", err)
		return 0
	}
	run := []string{"summarize-run", "--agent", *agent, "--session", h.SessionID, "--cwd", h.CWD, "--transcript", h.TranscriptPath}
	if err := startDetached(run, logPath); err != nil {
		fmt.Fprintln(stderr, "recallmem summarize:", err)
	}
	return 0
}

func cmdSummarizeRun(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("summarize-run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	agent := fs.String("agent", "", "claude or codex")
	session := fs.String("session", "", "session id")
	cwd := fs.String("cwd", "", "working directory")
	transcript := fs.String("transcript", "", "transcript path (optional)")
	mode := fs.String("mode", "end", "end (session finished) or checkpoint (rolling, mid-session)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := validAgent(*agent); err != nil {
		fmt.Fprintln(stderr, "recallmem summarize-run:", err)
		return 2
	}
	if *session == "" {
		fmt.Fprintln(stderr, "recallmem summarize-run: --session is required")
		return 2
	}
	if *mode != "end" && *mode != "checkpoint" {
		fmt.Fprintf(stderr, "recallmem summarize-run: --mode must be end or checkpoint, got %q\n", *mode)
		return 2
	}
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem summarize-run:", err)
		return 1
	}
	warnKeyPerms(cfg, stderr)
	warnConfig(cfg, stderr)
	statePath, err := statePath()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem summarize-run:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	h := hookInput{SessionID: *session, CWD: *cwd, TranscriptPath: *transcript}
	eng := newEngram(10 * time.Second)
	if *mode == "checkpoint" {
		err = runCheckpointSummary(ctx, cfg, eng, statePath, *agent, h, *transcript, stderr)
	} else {
		err = runSummary(ctx, cfg, eng, statePath, *agent, h, *transcript, stderr)
	}
	var skipped errSkip
	if errors.As(err, &skipped) {
		return 0 // not a failure; the session stays unmarked
	}
	if err != nil {
		fmt.Fprintln(stderr, "recallmem summarize-run:", err)
		return 1
	}
	return 0
}
