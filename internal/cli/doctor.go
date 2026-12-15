package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jkapila/recallmem/internal/agents"
	"github.com/jkapila/recallmem/internal/color"
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/hooks"
	"github.com/jkapila/recallmem/internal/llm"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/summarize"
	"github.com/jkapila/recallmem/internal/textcut"
	"github.com/jkapila/recallmem/internal/transcripts"
)

// doctorEntry is one check result. The report collects entries and prints them at the
// end, as groups with a short summary or in full.
type doctorEntry struct {
	group   string
	sym     string // ✓ ok, ! warning, ✗ failure
	name    string // short name, listed in the group's green row when the check passed
	text    string
	details []string
	info    bool   // purely informational: shown only with --full
	issue   string // short headline for a warning; entries with the same group and issue share one row
	item    string // what the issue is about (an agent, a project), listed after the headline
	fix     string
}

// warn sets the short headline, the item and the fix shown for this entry in short mode.
func (e *doctorEntry) warn(issue, item, fix string) *doctorEntry {
	e.issue, e.item, e.fix = issue, item, fix
	return e
}

// doctorGroups is the order of the groups in the output.
var doctorGroups = []string{"Setup", "Hooks", "Instructions", "Projects", "Sessions", "Activity"}

type doctorReport struct {
	out     io.Writer
	entries []*doctorEntry
	noLLM   bool
}

func (d *doctorReport) add(group, sym, name, text string) *doctorEntry {
	e := &doctorEntry{group: group, sym: sym, name: name, text: text}
	d.entries = append(d.entries, e)
	return e
}

// raw adds an indented detail line under the last check.
func (d *doctorReport) raw(text string) {
	e := d.entries[len(d.entries)-1]
	e.details = append(e.details, text)
}

func (d *doctorReport) failed() bool {
	return slices.ContainsFunc(d.entries, func(e *doctorEntry) bool { return e.sym == "✗" })
}

// render prints the report: every check under its group heading with full, otherwise one
// green row per group for the checks that passed, then one row per thing to look at.
func (d *doctorReport) render(full bool) {
	on := color.Enabled(d.out)
	symColor := map[string]string{"✓": color.Green, "!": color.Yellow, "✗": color.Red}
	sym := func(s string) string { return color.Paint(on, symColor[s], s) }
	dim := func(s string) string { return color.Paint(on, color.Dim, s) }
	fmt.Fprintln(d.out, color.Paint(on, color.Bold, "RecallMem doctor"))
	if full {
		for _, g := range doctorGroups {
			first := true
			for _, e := range d.entries {
				if e.group != g {
					continue
				}
				if first {
					fmt.Fprintf(d.out, "\n%s\n", color.Paint(on, color.Bold, g))
					first = false
				}
				fmt.Fprintf(d.out, "  %s %s\n", sym(e.sym), e.text)
				for _, l := range e.details {
					fmt.Fprintf(d.out, "      %s\n", dim(l))
				}
			}
		}
		return
	}
	// Short: a green row lists only the checks that really passed.
	for _, g := range doctorGroups {
		var names []string
		for _, e := range d.entries {
			// a name that also has a warning in the group is not listed as passed
			if e.group == g && e.sym == "✓" && !e.info && !slices.ContainsFunc(d.entries, func(o *doctorEntry) bool {
				return o.group == g && o.name == e.name && o.sym != "✓" && !o.info
			}) {
				names = append(names, e.name)
			}
		}
		if len(names) > 0 {
			fmt.Fprintf(d.out, "  %s %s %s\n", sym("✓"), color.Paint(on, color.Bold, fmt.Sprintf("%-12s", g)), strings.Join(names, ", "))
		}
	}
	if d.noLLM {
		fmt.Fprintf(d.out, "  %s\n", dim("· LLM not tested (--no-llm)"))
	}
	failed, things := 0, 0
	done := map[*doctorEntry]bool{}
	for _, g := range doctorGroups {
		for _, e := range d.entries {
			if e.group != g || e.sym == "✓" || e.info || done[e] {
				continue
			}
			if e.sym == "✗" {
				failed++
			} else {
				things++
			}
			if e.issue == "" {
				done[e] = true
				fmt.Fprintf(d.out, "  %s %s\n", sym(e.sym), e.text)
				for _, l := range e.details {
					fmt.Fprintf(d.out, "      %s\n", dim(l))
				}
				if e.fix != "" {
					fmt.Fprintf(d.out, "      → %s\n", e.fix)
				}
				continue
			}
			var items []string // every entry with this headline
			for _, o := range d.entries {
				if o.group == g && o.sym == e.sym && o.issue == e.issue && !done[o] {
					done[o] = true
					if o.item != "" {
						items = append(items, o.item)
					}
				}
			}
			head, list := e.issue, ""
			switch {
			case len(items) > 4:
				head, list = fmt.Sprintf("%s (%d)", e.issue, len(items)), strings.Join(items[:4], ", ")+fmt.Sprintf(", +%d", len(items)-4)
			case len(items) > 0:
				head += ": " + strings.Join(items, ", ")
			}
			fmt.Fprintf(d.out, "  %s %s\n", sym(e.sym), head)
			if list != "" {
				fmt.Fprintf(d.out, "      %s\n", dim(list))
			}
			if e.fix != "" {
				fmt.Fprintf(d.out, "      → %s\n", e.fix)
			}
		}
	}
	verdict := "Working."
	if failed > 0 {
		verdict = fmt.Sprintf("Not working: %d failed.", failed)
	}
	if things > 0 {
		verdict += fmt.Sprintf(" %d %s to look at.", things, map[bool]string{true: "thing", false: "things"}[things == 1])
	}
	fmt.Fprintf(d.out, "%s   %s\n", verdict, dim("--full shows all checks"))
}

// cmdDoctor checks the setup and reports each problem on its own line. It reads
// config and hook files and makes GET requests to engram. It sends one request
// to the LLM endpoint unless --no-llm is set.
func cmdDoctor(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cwd := fs.String("cwd", "", "directory whose project to check (default: current directory)")
	noLLM := fs.Bool("no-llm", false, "skip the request to the LLM endpoint")
	full := fs.Bool("full", false, "show every check, with its details")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *cwd == "" {
		wd, err := os.Getwd()
		if err != nil {
			fmt.Fprintln(stderr, "recallmem doctor:", err)
			return 1
		}
		*cwd = wd
	}
	r := &doctorReport{out: stdout, noLLM: *noLLM}

	cfg := checkConfig(r)
	eng := store.NewEngram(3 * time.Second)
	sandboxed := checkEngram(r, eng)
	project, source, perr := eng.ProjectInfo(*cwd)
	if perr != nil {
		r.add("Setup", "✗", "project", "project: "+perr.Error())
	} else {
		r.add("Setup", "✓", "project", fmt.Sprintf("project: %s (source %s) for %s", project, source, *cwd))
		// Inject lists the project's observations; if that fails it prints nothing for this folder.
		if _, err := eng.RecentObservations(project, 1); err != nil {
			r.add("Setup", "✗", "inject", "inject: prints nothing for "+*cwd+": "+err.Error())
		}
	}
	checkKey(r, cfg)
	if *noLLM {
		r.add("Setup", "!", "LLM", "router: skipped (--no-llm)").info = true
	} else {
		checkRouter(r, cfg, stderr)
	}
	checkPrivacy(r, cfg, project, *cwd, perr == nil)
	checkHooks(r, sandboxed)
	checkInstructions(r, sandboxed)
	checkSweep(r, *cwd)
	checkCatchUp(r)
	checkFirstRun(r)
	checkRuns(r)

	r.render(*full)
	if r.failed() {
		return 1
	}
	return 0
}

// checkConfig reports the config file and returns the config to use. A file that
// does not parse is reported with its error (which includes the line), and the
// defaults are used.
func checkConfig(r *doctorReport) config.Config {
	path, err := config.ConfigPath()
	if err != nil {
		r.add("Setup", "✗", "config", "config: "+err.Error())
		return config.DefaultConfig()
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		r.add("Setup", "✗", "config", "config: "+err.Error())
		return cfg
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		r.add("Setup", "✓", "config", fmt.Sprintf("config: no file at %s, using defaults: base_url %s, model %s", path, cfg.BaseURL, cfg.Model))
	} else {
		fb := ""
		if len(cfg.FallbackModels) > 0 {
			fb = ", fallback models " + strings.Join(cfg.FallbackModels, ", ")
		}
		r.add("Setup", "✓", "config", fmt.Sprintf("config: %s parses; base_url %s, model %s%s", path, cfg.BaseURL, cfg.Model, fb))
	}
	for _, w := range config.ConfigWarnings(cfg) {
		r.add("Setup", "!", "config", "config: "+w)
	}
	return cfg
}

func isConnRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(strings.ToLower(err.Error()), "connection refused")
}

// checkEngram reports engram's health. It returns true when the connection was refused,
// which inside an agent's sandbox also means agent config files may be hidden.
func checkEngram(r *doctorReport, eng *store.Engram) bool {
	var health struct {
		Version string `json:"version"`
	}
	if err := eng.GetJSON("/health", nil, &health); err != nil {
		msg := fmt.Sprintf("engram: %s is not reachable (%v)", eng.Base, err)
		if isConnRefused(err) {
			msg += " (if this agent runs commands in a sandbox, localhost may be blocked; run doctor from a normal terminal)"
		}
		r.add("Setup", "✗", "engram", msg)
		if isConnRefused(err) {
			r.add("Setup", "!", "sandbox", "this shell looks sandboxed (engram refused); agent config files may be hidden here, so missing hooks/rules below are unverified. Run doctor from a normal terminal.")
			return true
		}
		return false
	}
	r.add("Setup", "✓", "engram", fmt.Sprintf("engram: %s healthy, version %s", eng.Base, health.Version))
	return false
}

// checkKey reports where the API key comes from. It never prints the value.
func checkKey(r *doctorReport, cfg config.Config) {
	switch {
	case cfg.APIKeyEnv != "" && os.Getenv(cfg.APIKeyEnv) != "":
		r.add("Setup", "✓", "API key", "api key: from env "+cfg.APIKeyEnv)
	case cfg.APIKey != "":
		r.add("Setup", "✓", "API key", "api key: api_key in the config file")
		if msg := config.KeyFileWarning(cfg); msg != "" {
			r.add("Setup", "!", "API key", "api key: "+msg)
		}
	case cfg.IsLocal():
		r.add("Setup", "✓", "API key", "api key: none needed for a local endpoint")
	case cfg.APIKeyEnv != "":
		r.add("Setup", "✗", "API key", "api key: env "+cfg.APIKeyEnv+" is not set and there is no api_key in the config file")
	default:
		r.add("Setup", "!", "API key", "api key: none configured for a remote endpoint")
	}
}

// checkRouter sends one tiny chat completion and reports the result. HTTP 200
// is not enough: the reply must carry text.
func checkRouter(r *doctorReport, cfg config.Config, logw io.Writer) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := time.Now()
	status, data, err := llm.PostChat(ctx, cfg, map[string]any{
		"max_tokens": 64,
		"messages":   []map[string]string{{"role": "user", "content": "Reply with OK"}},
	}, logw)
	ms := time.Since(start).Milliseconds()
	if err != nil {
		msg := fmt.Sprintf("router: model %s at %s: no response (%v)", cfg.Model, cfg.BaseURL, err)
		if cfg.IsLocal() {
			msg = fmt.Sprintf("router: nothing answered at %s; is the local model server running? (%v)", cfg.BaseURL, err)
		}
		r.add("Setup", "✗", "LLM", msg)
		return
	}
	if status != 200 {
		detail := llm.HttpStatusError(cfg, status, data).Error()
		r.add("Setup", "✗", "LLM", fmt.Sprintf("router: model %s, HTTP %d in %d ms: %s", cfg.Model, status, ms, textcut.Truncate(strings.Join(strings.Fields(detail), " "), 200)))
		return
	}
	reply, err := llm.ParseReply(data)
	if err != nil {
		r.add("Setup", "✗", "LLM", fmt.Sprintf("router: model %s, HTTP 200 but the reply is not JSON: %v", cfg.Model, err))
		return
	}
	if reply.Text == "" {
		fr := reply.FinishReason
		if fr == "" {
			fr = "unknown"
		}
		r.add("Setup", "✗", "LLM", fmt.Sprintf("router: model %s, HTTP 200 but empty reply (finish_reason=%s)", cfg.Model, fr))
		return
	}
	r.add("Setup", "✓", "LLM", fmt.Sprintf("router: model %s, HTTP 200 in %d ms", cfg.Model, ms))
}

// checkPrivacy says whether transcripts can leave the machine, and for which projects.
func checkPrivacy(r *doctorReport, cfg config.Config, project, cwd string, projectKnown bool) {
	switch {
	case cfg.IsLocal():
		r.add("Setup", "✓", "privacy", "privacy: local endpoint, transcripts stay on this machine")
	case !projectKnown:
		r.add("Setup", "!", "privacy", "privacy: remote endpoint, but the project is unknown, so privacy.remote_projects cannot be checked")
	case state.RemoteAllowed(cfg, project, cwd):
		r.add("Setup", "✓", "privacy", fmt.Sprintf("privacy: remote endpoint, project %s is in privacy.remote_projects", project))
	default:
		r.add("Setup", "✗", "privacy", fmt.Sprintf("privacy: remote endpoint, project %s is not in privacy.remote_projects; summaries for this project will be skipped", project))
	}
}

// notInstalledIssue is the short headline for a missing file: unverified in a sandbox, where it may just be hidden.
func notInstalledIssue(what, word string, sandboxed bool) string {
	if sandboxed {
		return what + " unverified (sandbox)"
	}
	return what + " " + word
}

// installFix is the fix for a missing hook: in a sandbox the file may just be hidden.
func installFix(sandboxed bool) string {
	if sandboxed {
		return "run recallmem doctor from a normal terminal"
	}
	return "recallmem hooks install --agent NAME"
}

// notInstalled is the word for a hook file that does not exist: in a sandbox it may just be hidden.
func notInstalled(sandboxed bool) string {
	if sandboxed {
		return hooks.Unverified
	}
	return "not installed"
}

// checkHooks reads each agent's hook file (read only) and reports which of RecallMem's
// hooks are registered there.
func checkHooks(r *doctorReport, sandboxed bool) {
	for _, agent := range agents.AgentNames {
		if agent == agents.AgentOMP || agent == agents.AgentPi {
			checkExtension(r, agent, sandboxed)
			continue
		}
		path, err := hooks.HookFile(agent)
		if err != nil {
			r.add("Hooks", "!", agent, "hooks "+agent+": "+err.Error()).warn("Hooks unreadable", agent, "recallmem doctor --full")
			continue
		}
		root, _, existed, err := hooks.ReadHookDoc(path)
		if err != nil {
			if hooks.IsReadError(err) {
				r.add("Hooks", "!", agent, fmt.Sprintf("hooks %s: %s: %s", agent, path, hooks.UnreadableStatus)).warn("Hooks unreadable", agent, "recallmem doctor --full")
			} else {
				r.add("Hooks", "!", agent, fmt.Sprintf("hooks %s: %v", agent, err)).warn("Hooks unreadable", agent, "recallmem doctor --full")
			}
			continue
		}
		if !existed {
			r.add("Hooks", "!", agent, fmt.Sprintf("hooks %s: %s (cannot read %s)", agent, notInstalled(sandboxed), path)).warn(notInstalledIssue("Hooks", "not installed", sandboxed), agent, installFix(sandboxed))
			continue
		}
		installed := hooks.InstalledEvents(root, agent)
		var have, missing []string
		for i, spec := range hooks.HookSpecs[agent] {
			if installed[i] {
				have = append(have, spec.Event)
			} else {
				missing = append(missing, spec.Event)
			}
		}
		if len(missing) == 0 {
			r.add("Hooks", "✓", agent, fmt.Sprintf("hooks %s: %s registered in %s", agent, strings.Join(have, ", "), path))
		} else {
			r.add("Hooks", "!", agent, fmt.Sprintf("hooks %s: not installed for %s in %s", agent, strings.Join(missing, ", "), path)).warn("Hooks incomplete", agent, "recallmem hooks install --agent NAME")
		}
	}
}

// checkInstructions reports, per agent, the global rules block and the skill copies (read only).
// Missing or foreign ones are warnings, never failures.
func checkInstructions(r *doctorReport, sandboxed bool) {
	for _, agent := range agents.AgentNames {
		text, ok := hooks.InstructionsSummary(agent, sandboxed)
		sym := "!"
		if ok {
			sym = "✓"
		}
		e := r.add("Instructions", sym, agent, "instructions "+agent+": "+text)
		if !ok {
			issue := notInstalledIssue("Instructions", "incomplete", sandboxed)
			if !sandboxed && strings.Contains(text, "skill missing") && (!strings.Contains(text, "block ") || strings.Contains(text, "block installed")) {
				issue = "Skill missing" // only the skill is absent
			}
			fix := "recallmem doctor --full"
			if sandboxed {
				fix = installFix(true)
			}
			e.warn(issue, agent, fix)
		}
	}
}

// checkExtension reports whether omp or pi has RecallMem's extension (and, for omp,
// whether config.yml lists it).
func checkExtension(r *doctorReport, agent string, sandboxed bool) {
	t, err := hooks.ExtensionFor(agent)
	if err != nil {
		r.add("Hooks", "!", agent, "hooks "+agent+": "+err.Error()).warn("Hooks unreadable", agent, "recallmem doctor --full")
		return
	}
	state, err := hooks.ExtensionFileState(t.File)
	if err != nil {
		r.add("Hooks", "!", agent, fmt.Sprintf("hooks %s: %s: %s", agent, t.File, hooks.UnreadableStatus)).warn("Hooks unreadable", agent, "recallmem doctor --full")
		return
	}
	if state != hooks.ExtSame {
		r.add("Hooks", "!", agent, fmt.Sprintf("hooks %s: extension %s at %s", agent, notInstalled(sandboxed), t.File)).warn(notInstalledIssue("Hooks", "not installed", sandboxed), agent, installFix(sandboxed))
		return
	}
	if agent == agents.AgentOMP {
		data, err := os.ReadFile(t.Config)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			r.add("Hooks", "!", agent, fmt.Sprintf("hooks %s: %s: %s", agent, t.Config, hooks.UnreadableStatus)).warn("Hooks unreadable", agent, "recallmem doctor --full")
			return
		}
		if _, changed, perr := hooks.EditOmpConfig(string(data), t.Entry, true); err != nil || perr != nil || changed {
			r.add("Hooks", "!", agent, fmt.Sprintf("hooks %s: extension file present but not listed in %s", agent, t.Config)).warn("Hooks incomplete", agent, "recallmem hooks install --agent NAME")
			return
		}
	}
	r.add("Hooks", "✓", agent, fmt.Sprintf("hooks %s: RecallMem extension installed at %s", agent, t.File))
}

// checkSweep shows when the Antigravity sweep last ran for this folder. It is only
// reported when Antigravity's data folder exists.
func checkSweep(r *doctorReport, cwd string) {
	root, err := transcripts.AntigravityDir()
	if err != nil {
		return
	}
	if _, err := os.Stat(root); err != nil {
		return
	}
	sp, err := state.StatePath()
	if err != nil {
		return
	}
	marks, err := summarize.LoadWatermarks(filepath.Join(filepath.Dir(sp), "sweep.json"))
	if err != nil {
		r.add("Activity", "!", "sweep", "sweep antigravity: "+err.Error())
		return
	}
	s, ok := marks[cwd]
	if !ok {
		r.add("Activity", "!", "sweep", "sweep antigravity: has not run for "+cwd).info = true
		return
	}
	cut, _ := time.Parse(time.RFC3339Nano, s)
	r.add("Activity", "✓", "sweep", fmt.Sprintf("sweep antigravity: last run for %s, cut-off %s", cwd, cut.Local().Format("2006-01-02 15:04:05"))).info = true
}

// checkCatchUp shows when the catch-up pass last ran and how many sessions it took so far.
func checkCatchUp(r *doctorReport) {
	sp, err := state.StatePath()
	if err != nil {
		return
	}
	c, err := summarize.LoadCatchUp(summarize.CatchUpPath(sp))
	if err != nil {
		r.add("Activity", "!", "catch-up", "catch-up: "+err.Error())
		return
	}
	last, err := time.Parse(time.RFC3339Nano, c.Last)
	if err != nil {
		r.add("Activity", "✓", "catch-up", "catch-up: has not run yet").info = true
		return
	}
	r.add("Activity", "✓", "catch-up", fmt.Sprintf("catch-up: last run %s, %d sessions caught so far", last.Local().Format("2006-01-02 15:04:05"), c.Caught)).info = true
}

// checkRuns shows the last summarize runs, how many sessions are done, and the last-inject files.
func checkRuns(r *doctorReport) {
	logPath, err := config.UserDir("XDG_STATE_HOME", filepath.Join(".local", "state"), "recallmem", "summarize.log")
	if err != nil {
		r.add("Activity", "!", "runs", "runs: "+err.Error())
		return
	}
	if data, err := os.ReadFile(logPath); err != nil {
		r.add("Activity", "!", "runs", "runs: no runs yet (no "+logPath+")").info = true
	} else {
		lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
		if len(lines) > 3 {
			lines = lines[len(lines)-3:]
		}
		r.add("Activity", "✓", "runs", "runs: last lines of "+logPath).info = true
		for _, l := range lines {
			r.raw(l)
		}
	}

	if sp, err := state.StatePath(); err == nil {
		if waiting, err := summarize.WaitingSessions(sp); err != nil {
			r.add("Sessions", "!", "retry", "retry: "+err.Error())
		} else if len(waiting) > 0 {
			r.add("Sessions", "!", "retry", fmt.Sprintf("retry: %d sessions waiting for retry (recallmem retry --dry-run lists them)", len(waiting))).
				warn(fmt.Sprintf("%d %s waiting", len(waiting), map[bool]string{true: "session", false: "sessions"}[len(waiting) == 1]), "", "recallmem retry --dry-run")
		} else {
			r.add("Sessions", "✓", "retry queue", "retry: 0 sessions waiting for retry")
		}
	}

	if sp, err := state.StatePath(); err != nil {
		r.add("Activity", "!", "runs", "done: "+err.Error())
	} else if st, err := state.LoadState(sp); err != nil {
		r.add("Activity", "!", "runs", fmt.Sprintf("done: cannot read %s: %v", sp, err))
	} else {
		r.add("Activity", "✓", "done", fmt.Sprintf("done: %d sessions in %s", len(st), sp)).info = true
	}

	var files []string // the global file per agent; per-project files are not listed
	for _, a := range agents.AgentNames {
		if f := filepath.Join(filepath.Dir(logPath), "last-inject-"+a+".md"); statOK(f) {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		r.add("Activity", "!", "runs", "last inject: none yet").info = true
		return
	}
	r.add("Activity", "✓", "last inject", "last inject files:").info = true
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil {
			r.raw(fmt.Sprintf("%s  %s", f, fi.ModTime().Format("2006-01-02 15:04:05")))
		}
	}
}

// checkFirstRun lists, for each project in projects.json, the ones asked and not yet
// decided (a warning), and the denied ones. Nothing is reported for an allowed project.
func checkFirstRun(r *doctorReport) {
	path, err := state.ProjectsPath()
	if err != nil {
		return
	}
	m, err := state.LoadProjects(path)
	if err != nil {
		r.add("Projects", "!", "projects", "projects: "+err.Error())
		return
	}
	for _, name := range slices.Sorted(maps.Keys(m)) {
		rec := m[name]
		switch {
		case rec.Decision == state.DecisionDenied:
			r.add("Projects", "✓", name, fmt.Sprintf("projects: %s is denied; RecallMem does not ask again", name)).info = true
		case rec.Decision == "" && rec.Asked != "":
			r.add("Projects", "!", name, fmt.Sprintf("projects: %s was asked on %s and is undecided (recallmem allow %s, or recallmem deny %s)", name, rec.Asked, name, name)).warn("Projects undecided", name, "recallmem allow NAME  or  recallmem deny NAME")
		}
	}
}

func statOK(p string) bool { _, err := os.Stat(p); return err == nil }
