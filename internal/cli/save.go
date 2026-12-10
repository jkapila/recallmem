package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jkapila/recallmem/internal/brief"
	"github.com/jkapila/recallmem/internal/memory"
	"github.com/jkapila/recallmem/internal/redact"
	"github.com/jkapila/recallmem/internal/store"
)

const saveUsage = "usage: recallmem save fact|decision|user|handoff \"key: value\" [#tag ...] [--cwd DIR]\n       recallmem forget \"key\" [--cwd DIR]\n"

// splitCwd pulls --cwd DIR out of args and returns the rest.
func splitCwd(args []string) (rest []string, cwd string, ok bool) {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--cwd" && i+1 < len(args):
			cwd = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--cwd="):
			cwd = strings.TrimPrefix(args[i], "--cwd=")
		case strings.HasPrefix(args[i], "--"):
			return nil, "", false
		default:
			rest = append(rest, args[i])
		}
	}
	return rest, cwd, true
}

// memoryProject resolves the project (engram's rules, walking up from cwd) and the engram client.
func memoryProject(cwd string) (string, string, *store.Engram, error) {
	if cwd == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", "", nil, err
		}
		cwd = wd
	}
	eng := store.NewEngram(3 * time.Second)
	project, err := brief.ResolveProject(eng, cwd)
	return project, cwd, eng, err
}

func syncWarn(eng *store.Engram, project, cwd string, stderr io.Writer) {
	// shortcut: a racing older sync can briefly leave engram stale; the next save corrects it
	if err := memory.Sync(eng, project, cwd); err != nil {
		fmt.Fprintf(stderr, "recallmem: warning: engram sync failed (the local memory file is saved): %v\n", err)
	}
}

func cmdSave(args []string, stdout, stderr io.Writer) int {
	rest, cwd, ok := splitCwd(args)
	if !ok || len(rest) < 2 {
		fmt.Fprint(stderr, saveUsage)
		return 2
	}
	kind, text := rest[0], rest[1]
	var tags []string
	for _, t := range rest[2:] {
		if !strings.HasPrefix(t, "#") {
			fmt.Fprintf(stderr, "recallmem: save: unexpected argument %q (tags start with #)\n", t)
			return 2
		}
		tags = append(tags, strings.TrimPrefix(t, "#"))
	}
	if strings.Contains(strings.ToLower(text), "<private>") {
		fmt.Fprintln(stderr, "recallmem: save: refusing text that contains <private>; nothing was saved")
		return 2
	}
	if strings.ContainsAny(text, "\r\n") {
		fmt.Fprintf(stderr, "recallmem: save: bad item (value must be on one line)\n")
		return 2
	}
	// Built directly, not parsed: a '#' inside the value ("color: #ff0000") is not a tag.
	it := memory.Item{Kind: kind, Value: text, Tags: tags}
	if k, v, found := strings.Cut(text, ": "); found && kind != "handoff" {
		it.Key, it.Value = k, strings.TrimSpace(v)
	}
	project, cwd, eng, err := memoryProject(cwd)
	if err != nil {
		fmt.Fprintf(stderr, "recallmem: save: %v\n", err)
		return 1
	}
	res, err := memory.Update(project, []memory.Item{it})
	if errors.Is(err, memory.ErrInvalid) {
		fmt.Fprintf(stderr, "recallmem: save: %v\n", err)
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "recallmem: save: %v\n", err)
		return 1
	}
	line := saveLine(res, it)
	fmt.Fprintln(stdout, line)
	if len(res.Added)+len(res.Replaced) > 0 && it.Kind != "user" {
		syncWarn(eng, project, cwd, stderr)
	}
	return 0
}

// saveLine is the one-line answer to a save, shared with the MCP server.
func saveLine(res memory.Result, it memory.Item) string {
	var line string
	switch {
	case len(res.Replaced) > 0:
		r := res.Replaced[0]
		line = fmt.Sprintf("saved: %s (replaced %s; undo: recallmem forget %q)", memory.Format(noSince(r.Item)), r.Old, r.Item.Key)
	case len(res.Added) > 0:
		a := res.Added[0]
		line = "saved: " + memory.Format(noSince(a))
		if a.Key != "" {
			line += fmt.Sprintf(" (undo: recallmem forget %q)", a.Key)
		}
	case len(res.Unchanged) > 0:
		line = "unchanged: " + memory.Format(noSince(res.Unchanged[0]))
	default:
		line = "ignored: " + strings.Join(res.Ignored, "; ")
	}
	if len(res.Redacted) > 0 {
		line += " [redacted: " + redact.HitSummary(res.Redacted) + "]"
	}
	return line
}

func noSince(it memory.Item) memory.Item { it.Since = ""; return it }

func cmdForget(args []string, stdout, stderr io.Writer) int {
	rest, cwd, ok := splitCwd(args)
	if !ok || len(rest) != 1 {
		fmt.Fprint(stderr, saveUsage)
		return 2
	}
	project, cwd, eng, err := memoryProject(cwd)
	if err != nil {
		fmt.Fprintf(stderr, "recallmem: forget: %v\n", err)
		return 1
	}
	it, err := memory.Forget(project, rest[0])
	if err != nil {
		fmt.Fprintf(stderr, "recallmem: forget: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "forgot: %s (kept as history, retired)\n", memory.Format(noSince(it)))
	if it.Kind != "user" {
		syncWarn(eng, project, cwd, stderr)
	}
	return 0
}
