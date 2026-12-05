package transcripts

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jkapila/recallmem/internal/agents"
)

// PastSession is one finished or old session file of a folder.
type PastSession struct {
	Agent string
	Path  string
	Mod   time.Time
}

// piDirName is the omp and pi session folder name of a cwd: separators become dashes,
// wrapped in "--" (/mnt/d/app is --mnt-d-app--).
func piDirName(cwd string) string {
	s := strings.Trim(cwd, `/\`)
	s = strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(s)
	return "--" + s + "--"
}

// codexCwd is the cwd in the session_meta first line of a rollout file.
func codexCwd(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	line, _ := bufio.NewReaderSize(f, 1<<16).ReadBytes('\n')
	var m struct {
		Type    string `json:"type"`
		Payload struct {
			CWD string `json:"cwd"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &m) != nil || m.Type != "session_meta" {
		return ""
	}
	return m.Payload.CWD
}

// SessionsFor lists the past sessions of cwd from claude, codex, omp and pi, newest
// first, at most limit. Antigravity is not covered (its conversations sit in SQLite).
// shortcut: codex rollouts are matched by reading each first line, newest first, until
// limit match; upgrade to an index if a codex history gets slow.
func SessionsFor(cwd string, limit int) []PastSession {
	home, err := os.UserHomeDir()
	if err != nil || cwd == "" || limit <= 0 {
		return nil
	}
	var all []PastSession
	add := func(agent string, paths []string, keep func(string) bool) {
		var found []PastSession
		for _, p := range paths {
			if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
				found = append(found, PastSession{agent, p, fi.ModTime()})
			}
		}
		sort.Slice(found, func(i, j int) bool { return found[i].Mod.After(found[j].Mod) })
		n := 0
		for _, s := range found {
			if n == limit {
				break
			}
			if keep == nil || keep(s.Path) {
				all = append(all, s)
				n++
			}
		}
	}
	glob := func(parts ...string) []string {
		m, _ := filepath.Glob(filepath.Join(parts...))
		return m
	}
	add(agents.AgentClaude, glob(home, ".claude", "projects", claudeProjectDir(cwd), "*.jsonl"), nil)
	add(agents.AgentCodex, glob(home, ".codex", "sessions", "*", "*", "*", "rollout-*.jsonl"),
		func(p string) bool { return codexCwd(p) == cwd })
	add(agents.AgentOMP, glob(home, ".omp", "agent", "sessions", piDirName(cwd), "*.jsonl"), nil)
	add(agents.AgentPi, glob(home, ".pi", "agent", "sessions", piDirName(cwd), "*.jsonl"), nil)
	sort.Slice(all, func(i, j int) bool { return all[i].Mod.After(all[j].Mod) })
	if len(all) > limit {
		all = all[:limit]
	}
	return all
}
