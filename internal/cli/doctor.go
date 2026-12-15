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
	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/hooks"
	"github.com/jkapila/recallmem/internal/llm"
	"github.com/jkapila/recallmem/internal/state"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/summarize"
	"github.com/jkapila/recallmem/internal/textcut"
	"github.com/jkapila/recallmem/internal/transcripts"
)

// doctorReport prints one line per check. A line starting with ✗ marks the run as failed.
type doctorReport struct {
	out    io.Writer
	failed bool
}

func (d *doctorReport) line(sym, text string) {
	if sym == "✗" {
		d.failed = true
	}
	fmt.Fprintf(d.out, "%s %s\n", sym, text)
}

// raw prints an indented detail line under the check above it.
func (d *doctorReport) raw(text string) { fmt.Fprintf(d.out, "    %s\n", text) }

// cmdDoctor checks the setup and reports each problem on its own line. It reads
// config and hook files and makes GET requests to engram. It sends one request
// to the LLM endpoint unless --no-llm is set.
func cmdDoctor(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cwd := fs.String("cwd", "", "directory whose project to check (default: current directory)")
	noLLM := fs.Bool("no-llm", false, "skip the request to the LLM endpoint")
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
	r := &doctorReport{out: stdout}

	cfg := checkConfig(r)
	eng := store.NewEngram(3 * time.Second)
	sandboxed := checkEngram(r, eng)
	project, source, perr := eng.ProjectInfo(*cwd)
	if perr != nil {
		r.line("✗", "project: "+perr.Error())
	} else {
		r.line("✓", fmt.Sprintf("project: %s (source %s) for %s", project, source, *cwd))
		// Inject lists the project's observations; if that fails it prints nothing for this folder.
		if _, err := eng.RecentObservations(project, 1); err != nil {
			r.line("✗", "inject: prints nothing for "+*cwd+": "+err.Error())
		}
	}
	checkKey(r, cfg)
	if *noLLM {
		r.line("!", "router: skipped (--no-llm)")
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

	if r.failed {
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
		r.line("✗", "config: "+err.Error())
		return config.DefaultConfig()
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		r.line("✗", "config: "+err.Error())
		return cfg
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		r.line("✓", fmt.Sprintf("config: no file at %s, using defaults: base_url %s, model %s", path, cfg.BaseURL, cfg.Model))
	} else {
		fb := ""
		if len(cfg.FallbackModels) > 0 {
			fb = ", fallback models " + strings.Join(cfg.FallbackModels, ", ")
		}
		r.line("✓", fmt.Sprintf("config: %s parses; base_url %s, model %s%s", path, cfg.BaseURL, cfg.Model, fb))
	}
	for _, w := range config.ConfigWarnings(cfg) {
		r.line("!", "config: "+w)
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
		r.line("✗", msg)
		if isConnRefused(err) {
			r.line("!", "this shell looks sandboxed (engram refused); agent config files may be hidden here, so missing hooks/rules below are unverified. Run doctor from a normal terminal.")
			return true
		}
		return false
	}
	r.line("✓", fmt.Sprintf("engram: %s healthy, version %s", eng.Base, health.Version))
	return false
}

// checkKey reports where the API key comes from. It never prints the value.
func checkKey(r *doctorReport, cfg config.Config) {
	switch {
	case cfg.APIKeyEnv != "" && os.Getenv(cfg.APIKeyEnv) != "":
		r.line("✓", "api key: from env "+cfg.APIKeyEnv)
	case cfg.APIKey != "":
		r.line("✓", "api key: api_key in the config file")
		if msg := config.KeyFileWarning(cfg); msg != "" {
			r.line("!", "api key: "+msg)
		}
	case cfg.IsLocal():
		r.line("✓", "api key: none needed for a local endpoint")
	case cfg.APIKeyEnv != "":
		r.line("✗", "api key: env "+cfg.APIKeyEnv+" is not set and there is no api_key in the config file")
	default:
		r.line("!", "api key: none configured for a remote endpoint")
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
		r.line("✗", msg)
		return
	}
	if status != 200 {
		detail := llm.HttpStatusError(cfg, status, data).Error()
		r.line("✗", fmt.Sprintf("router: model %s, HTTP %d in %d ms: %s", cfg.Model, status, ms, textcut.Truncate(strings.Join(strings.Fields(detail), " "), 200)))
		return
	}
	reply, err := llm.ParseReply(data)
	if err != nil {
		r.line("✗", fmt.Sprintf("router: model %s, HTTP 200 but the reply is not JSON: %v", cfg.Model, err))
		return
	}
	if reply.Text == "" {
		fr := reply.FinishReason
		if fr == "" {
			fr = "unknown"
		}
		r.line("✗", fmt.Sprintf("router: model %s, HTTP 200 but empty reply (finish_reason=%s)", cfg.Model, fr))
		return
	}
	r.line("✓", fmt.Sprintf("router: model %s, HTTP 200 in %d ms", cfg.Model, ms))
}

// checkPrivacy says whether transcripts can leave the machine, and for which projects.
func checkPrivacy(r *doctorReport, cfg config.Config, project, cwd string, projectKnown bool) {
	switch {
	case cfg.IsLocal():
		r.line("✓", "privacy: local endpoint, transcripts stay on this machine")
	case !projectKnown:
		r.line("!", "privacy: remote endpoint, but the project is unknown, so privacy.remote_projects cannot be checked")
	case state.RemoteAllowed(cfg, project, cwd):
		r.line("✓", fmt.Sprintf("privacy: remote endpoint, project %s is in privacy.remote_projects", project))
	default:
		r.line("✗", fmt.Sprintf("privacy: remote endpoint, project %s is not in privacy.remote_projects; summaries for this project will be skipped", project))
	}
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
			r.line("!", "hooks "+agent+": "+err.Error())
			continue
		}
		root, _, existed, err := hooks.ReadHookDoc(path)
		if err != nil {
			if hooks.IsReadError(err) {
				r.line("!", fmt.Sprintf("hooks %s: %s: %s", agent, path, hooks.UnreadableStatus))
			} else {
				r.line("!", fmt.Sprintf("hooks %s: %v", agent, err))
			}
			continue
		}
		if !existed {
			r.line("!", fmt.Sprintf("hooks %s: %s (cannot read %s)", agent, notInstalled(sandboxed), path))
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
			r.line("✓", fmt.Sprintf("hooks %s: %s registered in %s", agent, strings.Join(have, ", "), path))
		} else {
			r.line("!", fmt.Sprintf("hooks %s: not installed for %s in %s", agent, strings.Join(missing, ", "), path))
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
		r.line(sym, "instructions "+agent+": "+text)
	}
}

// checkExtension reports whether omp or pi has RecallMem's extension (and, for omp,
// whether config.yml lists it).
func checkExtension(r *doctorReport, agent string, sandboxed bool) {
	t, err := hooks.ExtensionFor(agent)
	if err != nil {
		r.line("!", "hooks "+agent+": "+err.Error())
		return
	}
	state, err := hooks.ExtensionFileState(t.File)
	if err != nil {
		r.line("!", fmt.Sprintf("hooks %s: %s: %s", agent, t.File, hooks.UnreadableStatus))
		return
	}
	if state != hooks.ExtSame {
		r.line("!", fmt.Sprintf("hooks %s: extension %s at %s", agent, notInstalled(sandboxed), t.File))
		return
	}
	if agent == agents.AgentOMP {
		data, err := os.ReadFile(t.Config)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			r.line("!", fmt.Sprintf("hooks %s: %s: %s", agent, t.Config, hooks.UnreadableStatus))
			return
		}
		if _, changed, perr := hooks.EditOmpConfig(string(data), t.Entry, true); err != nil || perr != nil || changed {
			r.line("!", fmt.Sprintf("hooks %s: extension file present but not listed in %s", agent, t.Config))
			return
		}
	}
	r.line("✓", fmt.Sprintf("hooks %s: RecallMem extension installed at %s", agent, t.File))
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
		r.line("!", "sweep antigravity: "+err.Error())
		return
	}
	s, ok := marks[cwd]
	if !ok {
		r.line("!", "sweep antigravity: has not run for "+cwd)
		return
	}
	cut, _ := time.Parse(time.RFC3339Nano, s)
	r.line("✓", fmt.Sprintf("sweep antigravity: last run for %s, cut-off %s", cwd, cut.Local().Format("2006-01-02 15:04:05")))
}

// checkCatchUp shows when the catch-up pass last ran and how many sessions it took so far.
func checkCatchUp(r *doctorReport) {
	sp, err := state.StatePath()
	if err != nil {
		return
	}
	c, err := summarize.LoadCatchUp(summarize.CatchUpPath(sp))
	if err != nil {
		r.line("!", "catch-up: "+err.Error())
		return
	}
	last, err := time.Parse(time.RFC3339Nano, c.Last)
	if err != nil {
		r.line("✓", "catch-up: has not run yet")
		return
	}
	r.line("✓", fmt.Sprintf("catch-up: last run %s, %d sessions caught so far", last.Local().Format("2006-01-02 15:04:05"), c.Caught))
}

// checkRuns shows the last summarize runs, how many sessions are done, and the last-inject files.
func checkRuns(r *doctorReport) {
	logPath, err := config.UserDir("XDG_STATE_HOME", filepath.Join(".local", "state"), "recallmem", "summarize.log")
	if err != nil {
		r.line("!", "runs: "+err.Error())
		return
	}
	if data, err := os.ReadFile(logPath); err != nil {
		r.line("!", "runs: no runs yet (no "+logPath+")")
	} else {
		lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
		if len(lines) > 3 {
			lines = lines[len(lines)-3:]
		}
		r.line("✓", "runs: last lines of "+logPath)
		for _, l := range lines {
			r.raw(l)
		}
	}

	if sp, err := state.StatePath(); err == nil {
		if waiting, err := summarize.WaitingSessions(sp); err != nil {
			r.line("!", "retry: "+err.Error())
		} else if len(waiting) > 0 {
			r.line("!", fmt.Sprintf("retry: %d sessions waiting for retry (recallmem retry --dry-run lists them)", len(waiting)))
		} else {
			r.line("✓", "retry: 0 sessions waiting for retry")
		}
	}

	if sp, err := state.StatePath(); err != nil {
		r.line("!", "done: "+err.Error())
	} else if st, err := state.LoadState(sp); err != nil {
		r.line("!", fmt.Sprintf("done: cannot read %s: %v", sp, err))
	} else {
		r.line("✓", fmt.Sprintf("done: %d sessions in %s", len(st), sp))
	}

	var files []string // the global file per agent; per-project files are not listed
	for _, a := range agents.AgentNames {
		if f := filepath.Join(filepath.Dir(logPath), "last-inject-"+a+".md"); statOK(f) {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		r.line("!", "last inject: none yet")
		return
	}
	r.line("✓", "last inject files:")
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
		r.line("!", "projects: "+err.Error())
		return
	}
	for _, name := range slices.Sorted(maps.Keys(m)) {
		rec := m[name]
		switch {
		case rec.Decision == state.DecisionDenied:
			r.line("✓", fmt.Sprintf("projects: %s is denied; RecallMem does not ask again", name))
		case rec.Decision == "" && rec.Asked != "":
			r.line("!", fmt.Sprintf("projects: %s was asked on %s and is undecided (recallmem allow %s, or recallmem deny %s)", name, rec.Asked, name, name))
		}
	}
}

func statOK(p string) bool { _, err := os.Stat(p); return err == nil }
