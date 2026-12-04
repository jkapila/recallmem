package main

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
	"time"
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
	eng := newEngram(3 * time.Second)
	checkEngram(r, eng)
	project, source, perr := eng.ProjectInfo(*cwd)
	if perr != nil {
		r.line("✗", "project: "+perr.Error())
	} else {
		r.line("✓", fmt.Sprintf("project: %s (source %s) for %s", project, source, *cwd))
	}
	checkKey(r, cfg)
	if *noLLM {
		r.line("!", "router: skipped (--no-llm)")
	} else {
		checkRouter(r, cfg, stderr)
	}
	checkPrivacy(r, cfg, project, perr == nil)
	checkHooks(r)
	checkSweep(r, *cwd)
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
func checkConfig(r *doctorReport) Config {
	path, err := configPath()
	if err != nil {
		r.line("✗", "config: "+err.Error())
		return defaultConfig()
	}
	cfg, err := loadConfig()
	if err != nil {
		r.line("✗", "config: "+err.Error())
		return cfg
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		r.line("✓", fmt.Sprintf("config: no file at %s, using defaults: base_url %s, model %s", path, cfg.BaseURL, cfg.Model))
	} else {
		r.line("✓", fmt.Sprintf("config: %s parses; base_url %s, model %s", path, cfg.BaseURL, cfg.Model))
	}
	for _, w := range configWarnings(cfg) {
		r.line("!", "config: "+w)
	}
	return cfg
}

func checkEngram(r *doctorReport, eng *engram) {
	var health struct {
		Version string `json:"version"`
	}
	if err := eng.getJSON("/health", nil, &health); err != nil {
		r.line("✗", fmt.Sprintf("engram: %s is not reachable (%v)", eng.base, err))
		return
	}
	r.line("✓", fmt.Sprintf("engram: %s healthy, version %s", eng.base, health.Version))
}

// checkKey reports where the API key comes from. It never prints the value.
func checkKey(r *doctorReport, cfg Config) {
	switch {
	case cfg.APIKeyEnv != "" && os.Getenv(cfg.APIKeyEnv) != "":
		r.line("✓", "api key: from env "+cfg.APIKeyEnv)
	case cfg.APIKey != "":
		r.line("✓", "api key: api_key in the config file")
		if msg := keyFileWarning(cfg); msg != "" {
			r.line("!", "api key: "+msg)
		}
	case cfg.isLocal():
		r.line("✓", "api key: none needed for a local endpoint")
	case cfg.APIKeyEnv != "":
		r.line("✗", "api key: env "+cfg.APIKeyEnv+" is not set and there is no api_key in the config file")
	default:
		r.line("!", "api key: none configured for a remote endpoint")
	}
}

// checkRouter sends one tiny chat completion and reports the result. HTTP 200
// is not enough: the reply must carry text.
func checkRouter(r *doctorReport, cfg Config, logw io.Writer) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := time.Now()
	status, data, err := postChat(ctx, cfg, map[string]any{
		"max_tokens": 64,
		"messages":   []map[string]string{{"role": "user", "content": "Reply with OK"}},
	}, logw)
	ms := time.Since(start).Milliseconds()
	if err != nil {
		msg := fmt.Sprintf("router: model %s at %s: no response (%v)", cfg.Model, cfg.BaseURL, err)
		if cfg.isLocal() {
			msg = fmt.Sprintf("router: nothing answered at %s; is the local model server running? (%v)", cfg.BaseURL, err)
		}
		r.line("✗", msg)
		return
	}
	if status != 200 {
		detail := httpStatusError(cfg, status, data).Error()
		r.line("✗", fmt.Sprintf("router: model %s, HTTP %d in %d ms: %s", cfg.Model, status, ms, truncate(strings.Join(strings.Fields(detail), " "), 200)))
		return
	}
	reply, err := parseReply(data)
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
func checkPrivacy(r *doctorReport, cfg Config, project string, projectKnown bool) {
	switch {
	case cfg.isLocal():
		r.line("✓", "privacy: local endpoint, transcripts stay on this machine")
	case !projectKnown:
		r.line("!", "privacy: remote endpoint, but the project is unknown, so privacy.remote_projects cannot be checked")
	case slices.Contains(cfg.RemoteProjects, project):
		r.line("✓", fmt.Sprintf("privacy: remote endpoint, project %s is in privacy.remote_projects", project))
	default:
		r.line("✗", fmt.Sprintf("privacy: remote endpoint, project %s is not in privacy.remote_projects; summaries for this project will be skipped", project))
	}
}

// checkHooks reads each agent's hook file (read only) and reports which of RecallMem's
// hooks are registered there.
func checkHooks(r *doctorReport) {
	for _, agent := range agentNames {
		if agent == agentOMP || agent == agentPi {
			checkExtension(r, agent)
			continue
		}
		path, err := hookFile(agent)
		if err != nil {
			r.line("!", "hooks "+agent+": "+err.Error())
			continue
		}
		root, _, existed, err := readHookDoc(path)
		if err != nil {
			r.line("!", fmt.Sprintf("hooks %s: %v", agent, err))
			continue
		}
		if !existed {
			r.line("!", fmt.Sprintf("hooks %s: not installed (cannot read %s)", agent, path))
			continue
		}
		installed := installedEvents(root, agent)
		var have, missing []string
		for i, spec := range hookSpecs[agent] {
			if installed[i] {
				have = append(have, spec.event)
			} else {
				missing = append(missing, spec.event)
			}
		}
		if len(missing) == 0 {
			r.line("✓", fmt.Sprintf("hooks %s: %s registered in %s", agent, strings.Join(have, ", "), path))
		} else {
			r.line("!", fmt.Sprintf("hooks %s: not installed for %s in %s", agent, strings.Join(missing, ", "), path))
		}
	}
}

// checkExtension reports whether omp or pi has RecallMem's extension (and, for omp,
// whether config.yml lists it).
func checkExtension(r *doctorReport, agent string) {
	t, err := extensionFor(agent)
	if err != nil {
		r.line("!", "hooks "+agent+": "+err.Error())
		return
	}
	state, err := extensionFileState(t.file)
	if err != nil || state != extSame {
		r.line("!", fmt.Sprintf("hooks %s: extension not installed at %s", agent, t.file))
		return
	}
	if agent == agentOMP {
		data, err := os.ReadFile(t.config)
		if _, changed, perr := editOmpConfig(string(data), t.entry, true); err != nil || perr != nil || changed {
			r.line("!", fmt.Sprintf("hooks %s: extension file present but not listed in %s", agent, t.config))
			return
		}
	}
	r.line("✓", fmt.Sprintf("hooks %s: RecallMem extension installed at %s", agent, t.file))
}

// checkSweep shows when the Antigravity sweep last ran for this folder. It is only
// reported when Antigravity's data folder exists.
func checkSweep(r *doctorReport, cwd string) {
	root, err := antigravityDir()
	if err != nil {
		return
	}
	if _, err := os.Stat(root); err != nil {
		return
	}
	sp, err := statePath()
	if err != nil {
		return
	}
	marks, err := loadWatermarks(filepath.Join(filepath.Dir(sp), "sweep.json"))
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

// checkRuns shows the last summarize runs, how many sessions are done, and the last-inject files.
func checkRuns(r *doctorReport) {
	logPath, err := userDir("XDG_STATE_HOME", filepath.Join(".local", "state"), "recallmem", "summarize.log")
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

	if sp, err := statePath(); err == nil {
		if waiting, err := waitingSessions(sp); err != nil {
			r.line("!", "retry: "+err.Error())
		} else if len(waiting) > 0 {
			r.line("!", fmt.Sprintf("retry: %d sessions waiting for retry (recallmem retry --dry-run lists them)", len(waiting)))
		} else {
			r.line("✓", "retry: 0 sessions waiting for retry")
		}
	}

	if sp, err := statePath(); err != nil {
		r.line("!", "done: "+err.Error())
	} else if st, err := loadState(sp); err != nil {
		r.line("!", fmt.Sprintf("done: cannot read %s: %v", sp, err))
	} else {
		r.line("✓", fmt.Sprintf("done: %d sessions in %s", len(st), sp))
	}

	files, _ := filepath.Glob(filepath.Join(filepath.Dir(logPath), "last-inject-*.md"))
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
	path, err := projectsPath()
	if err != nil {
		return
	}
	m, err := loadProjects(path)
	if err != nil {
		r.line("!", "projects: "+err.Error())
		return
	}
	for _, name := range slices.Sorted(maps.Keys(m)) {
		rec := m[name]
		switch {
		case rec.Decision == decisionDenied:
			r.line("✓", fmt.Sprintf("projects: %s is denied; RecallMem does not ask again", name))
		case rec.Decision == "" && rec.Asked != "":
			r.line("!", fmt.Sprintf("projects: %s was asked on %s and is undecided (recallmem allow %s, or recallmem deny %s)", name, rec.Asked, name, name))
		}
	}
}
