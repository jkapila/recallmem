package main

import (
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
Use exactly these headings, in this order, and nothing else:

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
	f, err := os.Open(transcript)
	if err != nil {
		return fmt.Errorf("transcript: %w", err)
	}
	turns, err := parseTranscript(agent, f)
	f.Close()
	if err != nil {
		return err
	}
	turns, private := hidePrivate(turns)
	if len(turns) == 0 {
		return markDone(statePath, h.SessionID) // nothing to say; do not retry
	}
	project, err := eng.projectFor(h.CWD)
	if err != nil {
		return err
	}
	remote := !cfg.isLocal()
	if remote && !slices.Contains(cfg.RemoteProjects, project) {
		return skip(logw, h.SessionID, "remote base_url and project "+project+" is not in privacy.remote_projects")
	}
	if cfg.Redact || remote {
		var hits []string
		for i := range turns {
			var found []string
			turns[i].Text, found = redact(turns[i].Text)
			hits = append(hits, found...)
		}
		fmt.Fprintf(logw, "recallmem: session %s private=%d redacted: %s\n", h.SessionID, private, hitSummary(hits))
		// Fail closed only for an unterminated PEM key: masking may have cut it short. Other hits are already masked.
		for _, rule := range hits {
			if remote && rule == "pem-partial" {
				return skip(logw, h.SessionID, "remote base_url and redaction unsure ("+rule+" found)")
			}
		}
	} else {
		fmt.Fprintf(logw, "recallmem: session %s private=%d redaction off (local base_url)\n", h.SessionID, private)
	}
	// The transcript budget also has to leave room for the prompt inside llm.max_input_tokens.
	before := renderTurns(turns)
	turns = trimTail(turns, min(cfg.MaxTokens, cfg.MaxInputTokens-len(summaryPrompt)/4))
	if renderTurns(turns) != before {
		fmt.Fprintf(logw, "recallmem: session %s transcript trimmed to the newest turns\n", h.SessionID)
	}
	summary, err := sectionReply(ctx, cfg, summarySet, summaryPrompt, renderTurns(turns), cfg.MaxOutputTokens, logw)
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
	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem summarize-run:", err)
		return 1
	}
	warnKeyPerms(cfg, stderr)
	statePath, err := statePath()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem summarize-run:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	h := hookInput{SessionID: *session, CWD: *cwd, TranscriptPath: *transcript}
	err = runSummary(ctx, cfg, newEngram(10*time.Second), statePath, *agent, h, *transcript, stderr)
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
