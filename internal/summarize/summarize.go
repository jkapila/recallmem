// Package summarize summarizes sessions: at the end, at checkpoints, by sweep and on retry.
package summarize

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jkapila/recallmem/internal/agents"
	"github.com/jkapila/recallmem/internal/brief"
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/llm"
	"github.com/jkapila/recallmem/internal/redact"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/transcripts"
)

const SummaryPrompt = `You write a short handoff note about a coding-agent session for the next agent that works on the same project.
Use exactly these markdown headings, in this order, and nothing else: ## Goal, ## Investigated, ## Learned, ## Accomplished, ## Next steps, ## Handoff, ## Relevant files, and optionally ## Facts.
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

## Handoff
Resume with: <one prompt the user can paste to start the next session, naming the first concrete task>
Check first: <what to verify before continuing, e.g. uncommitted work, failing tests, unpushed commits; or 'nothing'>
In both Handoff lines, name exact workspace-relative file paths (e.g. gtm/scraped/v4/S-INTL-APAC/p14.json), not human labels.

## Relevant files
Bullet list of file paths mentioned in the session.

## Facts (optional)
One line per durable fact or decision the user stated or confirmed in this transcript (numbers, prices, dates, names, rules): "- [fact|decision] key: value". Reuse a key from KNOWN KEYS when it is the same fact. Leave the section out if there are none. Never facts about the assistant, never secrets.

Tag a notable item by putting one of these at the start of its bullet: [decision], [gotcha], [bugfix] or [discovery].
Use a tag only when the item fits it, and only for items that matter later. Write "None" for a section with nothing to say.

Keep the whole note under 300 words. Do not invent facts that are not in the transcript.
`

// MinSummaryTokens is the least new conversation text (estimated tokens) worth a
// summary. A variable so tests can set it to 0.
var MinSummaryTokens = 200

// errSkip means the session is left unsummarized on purpose. It is not marked
// done, so it can be summarized later.
type errSkip struct {
	reason string
	// waitProject is set when the only reason is that this project is not in
	// privacy.remote_projects: the session then waits until the project is allowed.
	waitProject string
}

func (e errSkip) Error() string { return e.reason }

// RunSummary summarizes one session and saves it to engram. Any failure leaves
// the session unmarked, so a later run can try again. logw gets one line per
// session: the redaction counts, and the reason for a skip.
func RunSummary(ctx context.Context, cfg config.Config, eng store.Store, statePath string, agent string, h agents.HookInput, transcript string, logw io.Writer) error {
	done, err := state.LoadState(statePath)
	if err != nil {
		return err
	}
	dir := SessionsDirFrom(statePath)
	if st, err := LoadSession(dir, h.SessionID); err != nil {
		return err
	} else if ended(done, h.SessionID, st) {
		return nil
	}
	if transcript == "" {
		if transcript, err = transcripts.TranscriptPath(agent, h); err != nil && !errors.Is(err, transcripts.ErrNoTranscript) {
			return err
		}
	}
	// The agent writes no transcript for a session closed before its first message
	// (or an omp --no-session run): nothing to summarize, so do not retry it.
	transcriptInfo, statErr := os.Stat(transcript)
	if transcript == "" || errors.Is(statErr, fs.ErrNotExist) {
		fmt.Fprintf(logw, "recallmem: session %s: skipped, no transcript was written\n", h.SessionID)
		return state.MarkDone(statePath, h.SessionID)
	}
	if statErr != nil {
		return statErr
	}
	// Checkpoints may have summarized the start of the session. Then only the rest is read,
	// and it is merged into the saved session summary.
	release, ok, err := AcquireLock(LockPath(dir, h.SessionID), 5*time.Minute)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("session %s: a checkpoint is still running; try again later", h.SessionID)
	}
	defer release()
	st, err := LoadSession(dir, h.SessionID)
	if err != nil {
		return err
	}
	var prev string
	var offset int64
	if st.Summary != "" && st.Offset > 0 {
		off, err := fitOffset(transcript, st.Offset, h.SessionID, logw)
		if err != nil {
			return err
		}
		prev, offset = st.Summary, off
		fmt.Fprintf(logw, "recallmem: session %s: merging the transcript after the last checkpoint\n", h.SessionID)
	}
	data, _, err := readSince(transcript, offset, true)
	if err != nil {
		return err
	}
	turns, err := transcripts.ParseTranscript(agent, bytes.NewReader(data))
	if err != nil {
		return err
	}
	turns, private := transcripts.HidePrivate(turns)
	saveMarkers(eng, st.Project, h.CWD, h.SessionID, turns, transcriptInfo.ModTime(), logw)
	if n := estimateTokens(turns); len(turns) == 0 || n < MinSummaryTokens {
		fmt.Fprintf(logw, "recallmem: session %s: skipped, too short (%d tokens)\n", h.SessionID, n)
		return state.MarkDone(statePath, h.SessionID) // nothing worth a summary; do not retry
	}
	project, err := sessionProject(eng, st.Project, h.CWD)
	if err != nil {
		return err
	}
	turns, err = prepareTurns(cfg, project, h.SessionID, turns, private, logw)
	if err != nil {
		return err
	}
	summary, err := mergeSummary(ctx, cfg, project, h.SessionID, prev, turns, logw)
	if err != nil {
		return err
	}
	summary = saveFacts(eng, project, h.CWD, h.SessionID, summary, transcriptInfo.ModTime(), logw)
	summary = withEnded(summary, transcriptInfo.ModTime())
	if err := eng.SaveSummary(h.SessionID, project, h.CWD, summary); err != nil {
		return err
	}
	// The summary is kept even if the brief fails; the session is still done.
	if err := brief.UpdateBrief(ctx, cfg, eng, project, h.CWD, summary, logw); err != nil {
		fmt.Fprintf(logw, "recallmem: session %s: project brief not updated: %v\n", h.SessionID, err)
	}
	return state.MarkDone(statePath, h.SessionID)
}

// prepareTurns applies the privacy policy to the turns before any LLM call: the
// project allow-list for a remote endpoint, then redaction. It returns a errSkip
// when the session must not be sent.
func prepareTurns(cfg config.Config, project, sessionID string, turns []transcripts.Turn, private int, logw io.Writer) ([]transcripts.Turn, error) {
	remote := !cfg.IsLocal()
	if remote && !slices.Contains(cfg.RemoteProjects, project) {
		err := skip(logw, sessionID, "remote base_url and project "+project+" is not in privacy.remote_projects").(errSkip)
		err.waitProject = project
		return nil, err
	}
	if !cfg.Redact && !remote {
		fmt.Fprintf(logw, "recallmem: session %s private=%d redaction off (local base_url)\n", sessionID, private)
		return turns, nil
	}
	var hits []string
	for i := range turns {
		var found []string
		turns[i].Text, found = redact.Redact(turns[i].Text)
		hits = append(hits, found...)
	}
	fmt.Fprintf(logw, "recallmem: session %s private=%d redacted: %s\n", sessionID, private, redact.HitSummary(hits))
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
func mergeSummary(ctx context.Context, cfg config.Config, project, sessionID, prev string, turns []transcripts.Turn, logw io.Writer) (string, error) {
	system := SummaryPrompt
	if prev != "" {
		system += mergePrompt
	}
	// The transcript budget has to leave room for the prompt and the previous summary inside llm.max_input_tokens.
	keys := knownKeys(project)
	overhead := (len(system) + len(keys)) / 4
	if prev != "" {
		overhead += len(prev) / 4
	}
	before := transcripts.RenderTurns(turns)
	turns = transcripts.TrimTail(turns, cfg.MaxInputTokens-overhead)
	if transcripts.RenderTurns(turns) != before {
		fmt.Fprintf(logw, "recallmem: session %s transcript trimmed to the newest turns\n", sessionID)
	}
	user := transcripts.RenderTurns(turns)
	if prev != "" {
		user = "CURRENT SUMMARY:\n" + prev + "\n\nNEW TRANSCRIPT:\n" + user
	}
	if keys != "" {
		user += "\n\nKNOWN KEYS: " + keys
	}
	return llm.SectionReply(ctx, cfg, llm.SummarySet, system, user, cfg.MaxOutputTokens, logw)
}

// withEnded adds transcript timing metadata outside the model's control.
func withEnded(summary string, at time.Time) string {
	lines := strings.Split(summary, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "Ended: ") {
			continue
		}
		kept = append(kept, line)
	}
	body := strings.TrimLeft(strings.Join(kept, "\n"), "\n")
	return "Ended: " + at.UTC().Format(time.RFC3339) + "\n" + body
}

// mergePrompt is added to summaryPrompt when a previous summary is merged in.
const mergePrompt = `

You are updating an existing summary of this same session. The user message holds CURRENT SUMMARY, the summary so far, and NEW TRANSCRIPT, what happened since. Reply with the full updated summary in the same headings. Keep what is still true, add what is new, and do not repeat an item. Replace the Handoff with one that reflects the latest state; keep exactly one Handoff with its two required lines.
`

func skip(logw io.Writer, session, reason string) error {
	fmt.Fprintf(logw, "recallmem: session %s skipped: %s\n", session, reason)
	return errSkip{reason: reason}
}

func CmdSummarize(args []string, stdin io.Reader, stderr io.Writer) int {
	fs := flag.NewFlagSet("summarize", flag.ContinueOnError)
	fs.SetOutput(stderr)
	agent := fs.String("agent", "", "claude or codex")
	if fs.Parse(args) != nil {
		return 0
	}
	if err := agents.ValidAgent(*agent); err != nil {
		fmt.Fprintln(stderr, "recallmem summarize:", err)
		return 0 // hooks must never fail the session
	}
	h, err := agents.ReadHook(stdin)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem summarize:", err)
		return 0
	}
	logPath, err := config.UserDir("XDG_STATE_HOME", filepath.Join(".local", "state"), "recallmem", "summarize.log")
	if err != nil {
		fmt.Fprintln(stderr, "recallmem summarize:", err)
		return 0
	}
	run := []string{"summarize-run", "--agent", *agent, "--session", h.SessionID, "--cwd", h.CWD, "--transcript", h.TranscriptPath}
	if err := state.StartDetached(run, logPath); err != nil {
		fmt.Fprintln(stderr, "recallmem summarize:", err)
	}
	return 0
}

func CmdSummarizeRun(args []string, stderr io.Writer) int {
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
	if err := agents.ValidAgent(*agent); err != nil {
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
	cfg, err := config.LoadConfig()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem summarize-run:", err)
		return 1
	}
	config.WarnKeyPerms(cfg, stderr)
	config.WarnConfig(cfg, stderr)
	statePath, err := state.StatePath()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem summarize-run:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	h := agents.HookInput{SessionID: *session, CWD: *cwd, TranscriptPath: *transcript}
	eng := store.NewEngram(10 * time.Second)
	err = runRecorded(ctx, cfg, eng, statePath, *mode, *agent, h, *transcript, stderr)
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
