package transcripts

import (
	"bufio"
	"encoding/json"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jkapila/recallmem/internal/agents"
)

// Found is one session file with the folder its agent was started in. It carries
// metadata only; this listing never reads message text and is not used to pick text
// for an LLM (SessionsFor does that, and stays exact-folder).
type Found struct {
	Agent string
	ID    string
	CWD   string // "" when the file names no folder
	Mod   time.Time
	Size  int64
	// Subagent is a Codex thread spawned by another session (session_meta source is an
	// object, not a string like "exec"); it is not a session of its own.
	Subagent bool
}

// headMeta returns the first string values of keys found in the first maxLines lines,
// at the top level or in "payload". Lines over 4 MB end the scan.
func headMeta(file string, maxLines int, keys ...string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(file)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<16), 4<<20)
	for i := 0; i < maxLines && sc.Scan(); i++ {
		var d map[string]json.RawMessage
		if json.Unmarshal(sc.Bytes(), &d) != nil {
			continue
		}
		var payload map[string]json.RawMessage
		_ = json.Unmarshal(d["payload"], &payload)
		for _, src := range []map[string]json.RawMessage{d, payload} {
			for _, k := range keys {
				var v string
				raw := src[k]
				if json.Unmarshal(raw, &v) != nil && len(raw) > 0 && raw[0] == '{' {
					v = "{}" // an object, for example codex's subagent source
				}
				if _, ok := out[k]; !ok && v != "" {
					out[k] = v
				}
			}
		}
	}
	return out
}

// ListAll lists every claude, codex (archived too), omp and pi session on this machine.
// Claude files in subagent folders are not sessions: only <project>/<id>.jsonl count.
// Antigravity lives in SQLite and is listed by the caller.
func ListAll() []Found {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	var out []Found
	add := func(agent string, pattern []string, keys []string, lines int, id func(stem string, m map[string]string) string) {
		files, _ := filepath.Glob(filepath.Join(pattern...))
		for _, p := range files {
			fi, err := os.Stat(p)
			if err != nil || !fi.Mode().IsRegular() {
				continue
			}
			m := headMeta(p, lines, keys...)
			out = append(out, Found{agent, id(strings.TrimSuffix(filepath.Base(p), ".jsonl"), m), m["cwd"], fi.ModTime(), fi.Size(), m["source"] == "{}"})
		}
	}
	stem := func(s string, _ map[string]string) string { return s }
	// omp and pi name files <timestamp>_<id>.jsonl, and hooks use that id.
	tail := func(s string, _ map[string]string) string { return s[strings.LastIndex(s, "_")+1:] }
	codexID := func(s string, m map[string]string) string {
		if m["id"] != "" {
			return m["id"]
		}
		return s
	}
	add(agents.AgentClaude, []string{home, ".claude", "projects", "*", "*.jsonl"}, []string{"cwd"}, 60, stem)
	add(agents.AgentCodex, []string{home, ".codex", "sessions", "*", "*", "*", "rollout-*.jsonl"}, []string{"id", "cwd", "source"}, 3, codexID)
	add(agents.AgentCodex, []string{home, ".codex", "archived_sessions", "rollout-*.jsonl"}, []string{"id", "cwd", "source"}, 3, codexID)
	add(agents.AgentOMP, []string{home, ".omp", "agent", "sessions", "*", "*.jsonl"}, []string{"cwd"}, 5, tail)
	add(agents.AgentPi, []string{home, ".pi", "agent", "sessions", "*", "*.jsonl"}, []string{"cwd"}, 5, tail)
	return out
}

var winPath = regexp.MustCompile(`^([A-Za-z]):[\\/]*(.*)$`)

// NormPath is a comparison key: file:// stripped, Windows D:\x as /mnt/d/x, lowercase, clean.
func NormPath(p string) string {
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "file://") {
		if u, err := url.Parse(p); err == nil {
			p = u.Path
		}
	}
	if m := winPath.FindStringSubmatch(p); m != nil {
		p = "/mnt/" + strings.ToLower(m[1]) + "/" + m[2]
	}
	return strings.ToLower(path.Clean(strings.ReplaceAll(p, `\`, "/")))
}

// GitRoot is the nearest folder at or above dir that holds .git, or "".
func GitRoot(dir string) string {
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		if filepath.Dir(d) == d {
			return ""
		}
	}
}

// MatchKind says how a session's cwd relates to folder: "exact", "variant" (same path in
// another case or Windows spelling), "sub" (below folder), "parent" (above folder, within
// its git root root) or "" for no relation.
func MatchKind(cwd, folder, root string) string {
	if cwd == "" {
		return ""
	}
	if cwd == folder {
		return "exact"
	}
	c, f := NormPath(cwd), NormPath(folder)
	switch {
	case c == f:
		return "variant"
	case strings.HasPrefix(c, f+"/"):
		return "sub"
	case root != "":
		if r := NormPath(root); strings.HasPrefix(f, c+"/") && (c == r || strings.HasPrefix(c, r+"/")) {
			return "parent"
		}
	}
	return ""
}
