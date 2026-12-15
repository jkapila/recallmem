// Package brief merges, fades and seeds project briefs.
package brief

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/llm"
	"github.com/jkapila/recallmem/internal/memory"
	"github.com/jkapila/recallmem/internal/redact"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/textcut"
)

const briefPromptTemplate = `You maintain the PROJECT BRIEF for the project "{PROJECT}": a short, always-current note for the next coding agent on this project.
You get the current brief (it may be empty) and session summaries of recent work. Merge them into the brief.
Session summaries are NEWEST FIRST, each headed with its date. A newer fact supersedes an older one. Anything a newer
summary resolved must be dropped or moved to Decisions, never listed as pending.
Keep what is still true. Drop stale items. Record each decision with the reason for it.
The input may tag items: [decision] items go under Decisions, [gotcha] items go under Pitfalls,
and open [discovery] items and ideas go under Open ideas. Drop the tags in the brief.
Every bullet ends with a marker (seen YYYY-MM-DD). Copy the existing marker unchanged on every bullet you keep, even when the new input mentions it again.
Only a new bullet gets the marker (seen {TODAY}).
Use exactly these markdown headings, in this order, and nothing else: ## Overall goal, ## Current state, ## Decisions, ## Open ideas, ## Pitfalls.
No title line, no word or byte counts.

## Overall goal
One or two sentences on what the project itself is for and is building toward. It is not the current task, and it is not writing a brief.

## Current state
At most 10 bullets, newest first, one line each. Fold older state into Decisions if it is durable, otherwise drop it.
Bullet list of what works and what is in progress.

## Decisions
Bullet list. Each item states the decision and why.

## Open ideas
Bullet list of ideas not yet decided.

## Pitfalls
Bullet list of gotchas to avoid.

Write no ids, hashes, review or lineage tokens, and no commit SHAs longer than 7 characters.
At most 5 bullets per section (Current state: at most 10), one line each.
Keep the whole brief under 400 words, and about {BRIEF_BYTES} bytes. Do not invent facts that are not in the input.`

// briefSessionID is the engram session that brief observations are written under.
// The brief belongs to the project, not to one session.
func briefSessionID(project string) string { return "recallmem-brief-" + project }

// NewestBrief returns the content of the newest project brief in obs, or "".
func NewestBrief(obs []store.Observation) string {
	for _, o := range obs {
		if o.Type == store.BriefType {
			return o.Content
		}
	}
	return ""
}

// currentBrief reads the project's brief from engram or the local copy, and its update time.
func currentBrief(eng store.Store, project string) (string, error) {
	content, _, err := currentBriefWithTime(eng, project)
	return content, err
}

func currentBriefWithTime(eng store.Store, project string) (string, time.Time, error) {
	obs, err := eng.RecentObservations(project, store.RecentFetchLimit)
	if err != nil {
		return "", time.Time{}, err
	}
	content, err := briefFromObs(obs, project)
	if err != nil {
		return "", time.Time{}, err
	}
	return content, briefLastUpdated(obs, project), nil
}

func briefLastUpdated(obs []store.Observation, project string) time.Time {
	var latest time.Time
	if path, err := BriefFile(project); err == nil {
		if info, err := os.Stat(path); err == nil {
			latest = info.ModTime()
		}
	}
	for _, o := range obs {
		if o.Type != store.BriefType {
			continue
		}
		for _, value := range []string{o.UpdatedAt, o.CreatedAt} {
			if at, ok := briefTimestamp(value); ok && at.After(latest) {
				latest = at
			}
		}
		break
	}
	return latest
}

func briefTimestamp(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	for _, layout := range []string{time.RFC3339Nano, time.DateTime, "2006-01-02"} {
		at, err := time.Parse(layout, value)
		if err == nil {
			return at, true
		}
	}
	return time.Time{}, false
}

// briefFromObs returns the newest brief in obs, falling back to the local copy.
// Engram reads only its newest rows, so an older brief can be missing from obs.
func briefFromObs(obs []store.Observation, project string) (string, error) {
	if b := NewestBrief(obs); b != "" {
		return b, nil
	}
	return ReadLocalBrief(project)
}

// BriefFile is the local copy of a project's brief, in the state directory.
// The project name is kept to one file name: separators become underscores.
func BriefFile(project string) (string, error) {
	name := strings.NewReplacer("/", "_", `\`, "_").Replace(project)
	return config.UserDir("XDG_STATE_HOME", filepath.Join(".local", "state"), "recallmem", "brief-"+name+".md")
}

// ReadLocalBrief returns the local copy of the brief, or "" when there is none.
func ReadLocalBrief(project string) (string, error) {
	path, err := BriefFile(project)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(data)), err
}

// BriefPrompt is the brief system prompt for project, with the byte limit from the config.
func BriefPrompt(cfg config.Config, project string) string {
	p := strings.ReplaceAll(briefPromptTemplate, "{PROJECT}", project)
	p = strings.ReplaceAll(p, "{BRIEF_BYTES}", strconv.Itoa(cfg.Inject.BriefBytes))
	return strings.ReplaceAll(p, "{TODAY}", state.Now().Format("2006-01-02"))
}

// hexRun matches a run of hex digits: an id, a hash or a SHA.
var hexRun = regexp.MustCompile(`[0-9a-fA-F]{13,}`)

// shortenHex cuts each hex run longer than 12 characters to its first 7 and "…".
func shortenHex(s string) string {
	return hexRun.ReplaceAllStringFunc(s, func(h string) string { return h[:7] + "…" })
}

// StoredBriefBytes is the most a saved brief may hold. A full reply (up to
// brief_max_output_tokens, about 4 bytes a token) is never cut when saved;
// inject.brief_bytes only limits what is injected.
func StoredBriefBytes(cfg config.Config) int {
	return max(cfg.Inject.BriefBytes, 4*cfg.BriefMaxOutputTokens)
}

// CleanBrief shortens hex runs and caps a brief at storedBriefBytes, cutting at a
// line boundary. The sections are checked by sectionReply.
func CleanBrief(reply string, cfg config.Config) (string, error) {
	s := shortenHex(strings.TrimSpace(reply))
	if limit := StoredBriefBytes(cfg); len(s) > limit {
		s = textcut.TruncateBytes(s, limit)
		if i := strings.LastIndex(s, "\n"); i > 0 {
			s = s[:i]
		}
	}
	return strings.TrimSpace(s), nil
}

// redactForLLM applies the privacy policy to text about to leave for the LLM.
// For a remote endpoint it fails closed on an unterminated PEM key only.
func redactForLLM(cfg config.Config, text string) (string, []string, error) {
	remote := !cfg.IsLocal()
	if !cfg.Redact && !remote {
		return text, nil, nil
	}
	text, hits := redact.Redact(text)
	for _, rule := range hits {
		if remote && rule == "pem-partial" {
			return "", hits, fmt.Errorf("redaction unsure (%s found), brief not updated", rule)
		}
	}
	return text, hits, nil
}

// saveBrief upserts the project brief in engram, then writes the local copy.
// Engram keeps one row per project and topic key. The local copy lets a later
// merge recover the brief when engram's newest rows no longer include it.
func saveBrief(eng store.Store, project, cwd, content string) error {
	sid := briefSessionID(project)
	eff, _, err := eng.RegisterSession(sid, project, cwd) // the brief session is always RecallMem's, so it is always ended
	if err != nil {
		return err
	}
	defer eng.EndSession(eff) // never leave the brief session active: two active sessions block omitted-session writes
	if err := eng.SaveBrief(eff, project, content); err != nil {
		return err
	}
	path, err := BriefFile(project)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content+"\n"), 0o600)
}

// writeBrief runs the brief LLM call on input, then saves the result. It returns
// the saved brief.
func writeBrief(ctx context.Context, cfg config.Config, eng store.Store, project, cwd, input string, logw io.Writer) (string, error) {
	text, hits, err := redactForLLM(cfg, input)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(logw, "recallmem: project %s brief input redacted: %s\n", project, redact.HitSummary(hits))
	reply, err := llm.SectionReply(ctx, cfg, llm.BriefSet, BriefPrompt(cfg, project), text, cfg.BriefMaxOutputTokens, logw)
	if err != nil {
		return "", err
	}
	old, _ := currentBrief(eng, project) // best effort: without it every bullet is new
	brief, err := CleanBrief(ApplyFade(keepSeen(old, reply, state.Now()), cfg, state.Now()), cfg)
	if err != nil {
		return "", err
	}
	if err := saveBrief(eng, project, cwd, brief); err != nil {
		return "", err
	}
	return brief, nil
}

// bulletKey normalizes a bullet for matching old against new: no seen marker,
// lowercase, collapsed spaces, no trailing punctuation.
func bulletKey(line string) string {
	line = seenRe.ReplaceAllString(line, "")
	return strings.TrimRight(strings.Join(strings.Fields(strings.ToLower(line)), " "), ".,;:!")
}

// keepSeen restores first-seen dates: a bullet of next whose normalized text is in old
// takes the old date when that is earlier; a bullet without a marker gets today.
func keepSeen(old, next string, today time.Time) string {
	first := map[string]string{}
	for _, l := range strings.Split(old, "\n") {
		if m := seenRe.FindStringSubmatch(l); isBullet(l) && m != nil {
			k := bulletKey(l)
			if d, ok := first[k]; !ok || m[1] < d {
				first[k] = m[1]
			}
		}
	}
	lines := strings.Split(next, "\n")
	for i, l := range lines {
		if !isBullet(l) {
			continue
		}
		date := today.Format("2006-01-02")
		if m := seenRe.FindStringSubmatch(l); m != nil {
			date = m[1]
		}
		if d, ok := first[bulletKey(l)]; ok && d < date {
			date = d
		}
		lines[i] = seenRe.ReplaceAllString(l, "") + " (seen " + date + ")"
	}
	return strings.Join(lines, "\n")
}

// UpdateBrief merges a new session summary into the project brief. It is called
// after the summary is saved; an error here does not undo the summary.
func UpdateBrief(ctx context.Context, cfg config.Config, eng store.Store, project, cwd, summary string, logw io.Writer) error {
	old, updatedAt, err := currentBriefWithTime(eng, project)
	if err != nil {
		return err
	}
	if old == "" {
		old = "(none)"
	}
	input := "CURRENT BRIEF:\n" + old + "\n\nNEW SESSION SUMMARY (newest, " + state.Now().Format("2006-01-02") + "):\n"
	if endedAt, ok := sessionEndedAt(summary); ok && !updatedAt.IsZero() && endedAt.Before(updatedAt) {
		input += "NOTE: this session ended before the current brief was last updated. Add facts that are missing, never revert or override newer facts in the brief.\n"
	}
	input += summary
	// Project items only: user.md is personal and never goes into the project brief.
	if mem, merr := memory.Current(project); merr == nil {
		var b strings.Builder
		for _, it := range mem {
			if it.Kind != "user" {
				b.WriteString(memory.Format(it) + "\n")
			}
		}
		if b.Len() > 0 {
			input += "\n\nCURRENT MEMORY (authoritative; do not repeat; drop brief bullets that contradict it):\n" + b.String()
		}
	}
	_, err = writeBrief(ctx, cfg, eng, project, cwd, input, logw)
	return err
}

func sessionEndedAt(summary string) (time.Time, bool) {
	line, _, _ := strings.Cut(summary, "\n")
	const prefix = "Ended: "
	if !strings.HasPrefix(line, prefix) {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, strings.TrimPrefix(line, prefix))
	return at, err == nil
}

// dateOf is the YYYY-MM-DD part of an observation's created_at, or "unknown date".
func dateOf(o store.Observation) string {
	if len(o.CreatedAt) >= 10 {
		return o.CreatedAt[:10]
	}
	return "unknown date"
}

// seedBrief builds a first brief from the newest session summaries in one LLM call.
func seedBrief(ctx context.Context, cfg config.Config, eng store.Store, project, cwd string, count int, force bool, logw io.Writer) (string, error) {
	input, err := SeedInput(eng, project, cfg, count, force, logw)
	if errors.Is(err, errNoSummaries) && force {
		fmt.Fprintf(logw, "recallmem: no session summaries for project %s; building a starter brief instead\n", project)
		if err := RunStarter(ctx, cfg, eng, project, cwd, logw); err != nil {
			return "", err
		}
		return currentBrief(eng, project)
	}
	if err != nil {
		return "", err
	}
	return writeBrief(ctx, cfg, eng, project, cwd, input, logw)
}

var errNoSummaries = errors.New("no session summaries for project")

// lowValueSummary reports a session summary the seed skips: one made by
// agentmemory, or a generic "User asks" title.
func lowValueSummary(o store.Observation) bool {
	return strings.HasPrefix(o.Title, "Session summary: User asks") || strings.HasPrefix(o.SessionID, "agentmemory-")
}

// SeedInput is the text that brief --seed sends: the current brief and the newest
// count session summaries. Low-value summaries are skipped and not counted. When the
// input would go over llm.max_input_tokens, the oldest summaries are left out, and the
// log says how many were used. With force, low-value summaries are used too and an
// oversized newest summary is sent whole and trimmed after redaction (the cap stays hard).
func SeedInput(eng store.Store, project string, cfg config.Config, count int, force bool, logw io.Writer) (string, error) {
	obs, err := eng.RecentObservations(project, store.RecentFetchLimit)
	if err != nil {
		return "", err
	}
	cur, err := briefFromObs(obs, project)
	if err != nil {
		return "", err
	}
	if cur == "" {
		cur = "(none)"
	}
	var b strings.Builder
	b.WriteString("CURRENT BRIEF:\n" + cur + "\n\nSESSION SUMMARIES, newest first:\n")
	budget := cfg.MaxInputTokens*4 - utf8.RuneCountInString(BriefPrompt(cfg, project))
	total, n, skipped := 0, 0, 0
	for _, o := range obs {
		if o.Type != store.SessionSummaryType {
			continue
		}
		if !force && lowValueSummary(o) {
			skipped++
			continue
		}
		total++
		if n == count {
			continue
		}
		entry := fmt.Sprintf("\n--- session summary %d (%s) ---\n%s\n", n+1, dateOf(o), o.Content)
		if used := utf8.RuneCountInString(b.String()); used+utf8.RuneCountInString(entry) > budget {
			if !force || n > 0 {
				continue // over budget: this and every older summary are left out
			}
			if budget-used <= 0 {
				return "", fmt.Errorf("llm.max_input_tokens (%d) leaves no room for a summary after the prompt and current brief", cfg.MaxInputTokens)
			}
			// Not cut here: a cut before redaction could split a secret and miss its rule.
			// llm.ChatComplete trims the end to llm.max_input_tokens after redaction.
			fmt.Fprintln(logw, "recallmem: newest summary is over llm.max_input_tokens; the LLM call trims it after redaction")
		}
		n++
		b.WriteString(entry)
	}
	if n == 0 {
		switch {
		case total+skipped == 0:
			return "", fmt.Errorf("%w %s; run `recallmem starter`, or use --force", errNoSummaries, project)
		case total == 0:
			return "", fmt.Errorf("all %d session summaries for project %s were skipped as low value (agentmemory or \"User asks\"); use --force to include them", skipped, project)
		}
		return "", fmt.Errorf("no session summaries for project %s fit in llm.max_input_tokens; use --force to trim the newest one to fit", project)
	}
	msg := fmt.Sprintf("recallmem: brief seed used %d session summaries", n)
	if n < total && n < count {
		msg = fmt.Sprintf("recallmem: brief seed used %d of the newest %d summaries; the oldest were over llm.max_input_tokens", n, total)
	}
	fmt.Fprintf(logw, "%s; skipped %d agentmemory or \"User asks\" summaries\n", msg, skipped)
	return b.String(), nil
}

// CmdBrief prints the project brief, or with --seed builds and saves a first one.
func CmdBrief(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("brief", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cwd := fs.String("cwd", "", "directory whose project to use (default: current directory)")
	seed := fs.Bool("seed", false, "build a brief from the last session summaries and save it")
	force := fs.Bool("force", false, "with --seed: use low-value summaries, trim an oversized newest one to fit, or fall back to the starter")
	count := fs.Int("count", 0, "with --seed: how many session summaries to read (default brief.seed_count)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *force && !*seed {
		fmt.Fprintln(stderr, "recallmem brief: --force only works with --seed")
		return 2
	}
	if *cwd == "" {
		wd, err := os.Getwd()
		if err != nil {
			fmt.Fprintln(stderr, "recallmem brief:", err)
			return 1
		}
		*cwd = wd
	}
	eng := store.NewEngram(10 * time.Second)
	project, source, err := eng.ProjectInfo(*cwd)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem brief:", err)
		return 1
	}
	if source == store.SourceLocal && !*seed { // engram unreachable: print the local copy
		b, err := ReadLocalBrief(project)
		if err != nil || b == "" {
			fmt.Fprintf(stderr, "recallmem brief: engram unreachable and no local brief for %s\n", project)
			return 1
		}
		fmt.Fprintln(stdout, "(offline: engram unreachable; local copies)")
		fmt.Fprintln(stdout, b)
		return 0
	}
	if !*seed {
		b, err := currentBrief(eng, project)
		if err != nil {
			fmt.Fprintln(stderr, "recallmem brief:", err)
			return 1
		}
		if b == "" {
			fmt.Fprintln(stderr, "recallmem brief: no brief yet for", project)
			return 0
		}
		fmt.Fprintln(stdout, b)
		return 0
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem brief:", err)
		return 1
	}
	config.WarnConfig(cfg, stderr)
	if !cfg.IsLocal() && !state.RemoteAllowed(cfg, project, *cwd) {
		fmt.Fprintf(stderr, "recallmem brief: remote base_url and project %s is not in privacy.remote_projects\n", project)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if *count < 0 {
		fmt.Fprintln(stderr, "recallmem brief: --count must be positive")
		return 2
	}
	if *count == 0 {
		*count = cfg.BriefSeedCount
	}
	b, err := seedBrief(ctx, cfg, eng, project, *cwd, *count, *force, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem brief --seed:", err)
		return 1
	}
	fmt.Fprintln(stdout, b)
	return 0
}
