package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// hookSpec is one RecallMem entry in an agent's hooks file.
type hookSpec struct {
	event   string // SessionStart, Stop or SessionEnd
	sub     string // the recallmem subcommand the entry runs
	matcher string // "" means the group has no matcher
	timeout int    // seconds
}

var hookSpecs = map[string][]hookSpec{
	agentClaude: {
		{"SessionStart", "inject", "startup|resume|clear|compact", 10},
		{"PostToolUse", "checkpoint", "", 5},
		{"Stop", "checkpoint", "", 5},
		{"SessionEnd", "summarize", "", 5},
	},
	agentCodex: {
		{"SessionStart", "inject", "startup|resume|clear", 10},
		{"PostToolUse", "checkpoint", "", 5},
		{"Stop", "checkpoint", "", 5},
		{"SessionEnd", "summarize", "", 5},
	},
	agentAntigravity: {
		{"SessionStart", "inject", "", 10},
		{"Stop", "checkpoint", "", 5},
		{"PostToolUse", "checkpoint", "*", 5},
	},
}

// hookExecutable is os.Executable. It is a variable so a test can give a path with spaces.
var hookExecutable = os.Executable

const codexTrustLine = "Codex asks you to trust new hooks: run `codex` once interactively and accept them."
const codexConfigLine = `Optional: set enabled = false under [plugins."engram@engram"] in ~/.codex/config.toml so engram's own session-start context does not duplicate RecallMem's.`

// hookFile is the agent's hooks file under the home directory.
func hookFile(agent string) (string, error) {
	if agent == agentAntigravity {
		return antigravityHookFile()
	}
	if agent == agentOMP || agent == agentPi {
		return "", fmt.Errorf("%s has an extension, not a hooks file", agent)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if agent == agentClaude {
		return filepath.Join(home, ".claude", "settings.json"), nil
	}
	return filepath.Join(home, ".codex", "hooks.json"), nil
}

// hookCommand is the command an entry runs: this binary's absolute path, then the subcommand.
func hookCommand(sub, agent string) (string, error) {
	exe, err := hookExecutable()
	if err != nil {
		return "", err
	}
	if abs, err := filepath.Abs(exe); err == nil {
		exe = abs
	}
	if strings.ContainsAny(exe, " \t") {
		exe = `"` + exe + `"`
	}
	return exe + " " + sub + " --agent " + agent, nil
}

// isRecallMemCmd reports whether a hook command runs the recallmem subcommand sub.
// The binary may have a path, a suffix or quotes, so only "recallmem" anywhere in
// the command and " sub " after it are checked.
func isRecallMemCmd(cmd, sub string) bool {
	return strings.Contains(cmd, "recallmem") && strings.Contains(cmd, " "+sub+" ")
}

// isOurs reports whether a hook command is RecallMem's entry for sub and agent.
func isOurs(cmd, sub, agent string) bool {
	return isRecallMemCmd(cmd, sub) && strings.Contains(cmd, " --agent "+agent)
}

// readHookDoc parses a hooks file. A missing file is an empty object. Anything
// that is not one JSON object is an error, and the caller then writes nothing.
func readHookDoc(path string) (root map[string]any, orig []byte, existed bool, err error) {
	orig, err = os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{}, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	if len(bytes.TrimSpace(orig)) == 0 {
		return map[string]any{}, orig, true, nil
	}
	dec := json.NewDecoder(bytes.NewReader(orig))
	dec.UseNumber() // numbers come back exactly as they were written
	if err := dec.Decode(&root); err != nil {
		return nil, nil, false, fmt.Errorf("%s is not valid JSON, nothing changed: %w", path, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, nil, false, fmt.Errorf("%s has data after the JSON object, nothing changed", path)
	}
	if root == nil {
		return nil, nil, false, fmt.Errorf("%s is not a JSON object, nothing changed", path)
	}
	return root, orig, true, nil
}

// eventGroups returns the groups of one event, or nil when the event is absent.
func eventGroups(hooks map[string]any, event string) ([]any, error) {
	v, ok := hooks[event]
	if !ok {
		return nil, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("hooks.%s is not an array, nothing changed", event)
	}
	return arr, nil
}

// hooksObject returns root["hooks"] as an object, or an error when it is some other type.
func hooksObject(root map[string]any) (map[string]any, error) {
	v, ok := root["hooks"]
	if !ok {
		return map[string]any{}, nil
	}
	h, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New(`"hooks" is not an object, nothing changed`)
	}
	return h, nil
}

// installHooks adds RecallMem's entries that are missing and updates a stale command path.
// It reports whether root changed.
func installHooks(root map[string]any, agent string) (bool, error) {
	if agent == agentAntigravity {
		return installAntigravity(root)
	}
	hooks, err := hooksObject(root)
	if err != nil {
		return false, err
	}
	changed := false
	for _, spec := range hookSpecs[agent] {
		cmd, err := hookCommand(spec.sub, agent)
		if err != nil {
			return false, err
		}
		groups, err := eventGroups(hooks, spec.event)
		if err != nil {
			return false, err
		}
		found := false
		for _, g := range groups {
			gm, ok := g.(map[string]any)
			if !ok {
				continue
			}
			entries, _ := gm["hooks"].([]any)
			for _, e := range entries {
				em, ok := e.(map[string]any)
				if !ok {
					continue
				}
				if c, _ := em["command"].(string); isOurs(c, spec.sub, agent) {
					found = true
					if c != cmd {
						em["command"] = cmd
						changed = true
					}
				}
			}
		}
		if found {
			continue
		}
		entry := map[string]any{"type": "command", "command": cmd, "timeout": spec.timeout}
		group := map[string]any{"hooks": []any{entry}}
		if spec.matcher != "" {
			group["matcher"] = spec.matcher
		}
		hooks[spec.event] = append(groups, group)
		changed = true
	}
	root["hooks"] = hooks
	return changed, nil
}

// uninstallHooks removes RecallMem's entries. A group left with no entries is dropped,
// an event array left empty is dropped, and the "hooks" key goes when it is empty.
// It reports whether root changed.
func uninstallHooks(root map[string]any, agent string) (bool, error) {
	if agent == agentAntigravity {
		return uninstallAntigravity(root)
	}
	if _, ok := root["hooks"]; !ok {
		return false, nil
	}
	hooks, err := hooksObject(root)
	if err != nil {
		return false, err
	}
	changed := false
	for _, spec := range hookSpecs[agent] {
		groups, err := eventGroups(hooks, spec.event)
		if err != nil {
			return false, err
		}
		if groups == nil {
			continue
		}
		kept := []any{}
		for _, g := range groups {
			gm, ok := g.(map[string]any)
			if !ok {
				kept = append(kept, g)
				continue
			}
			entries, ok := gm["hooks"].([]any)
			if !ok {
				kept = append(kept, g)
				continue
			}
			var rest []any
			for _, e := range entries {
				if em, ok := e.(map[string]any); ok {
					if c, _ := em["command"].(string); isOurs(c, spec.sub, agent) {
						changed = true
						continue
					}
				}
				rest = append(rest, e)
			}
			if len(rest) == len(entries) {
				kept = append(kept, g)
				continue
			}
			if len(rest) > 0 {
				gm["hooks"] = rest
				kept = append(kept, gm)
			}
		}
		if len(kept) == 0 {
			delete(hooks, spec.event)
		} else {
			hooks[spec.event] = kept
		}
	}
	if len(hooks) == 0 {
		delete(root, "hooks")
	} else {
		root["hooks"] = hooks
	}
	return changed, nil
}

// installedEvents reports, for each spec of agent, whether RecallMem's entry is in root.
func installedEvents(root map[string]any, agent string) []bool {
	if agent == agentAntigravity {
		return installedAntigravity(root)
	}
	hooks, _ := root["hooks"].(map[string]any)
	out := make([]bool, len(hookSpecs[agent]))
	for i, spec := range hookSpecs[agent] {
		groups, _ := hooks[spec.event].([]any)
		for _, g := range groups {
			gm, _ := g.(map[string]any)
			entries, _ := gm["hooks"].([]any)
			for _, e := range entries {
				em, _ := e.(map[string]any)
				if c, _ := em["command"].(string); isOurs(c, spec.sub, agent) {
					out[i] = true
				}
			}
		}
	}
	return out
}

// encodeHookDoc renders root with 2-space indent and no HTML escaping, so commands keep their text.
func encodeHookDoc(root map[string]any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(root); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// writeHookDoc keeps the original as <file>.recallmem.bak (the latest one only), then
// writes the new content to a temp file in the same directory and renames it over the file.
func writeHookDoc(path string, data, orig []byte, existed bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	perm := fs.FileMode(0o600)
	if existed {
		// Backups can hold env values from settings.json, so they are private.
		if err := os.WriteFile(path+".recallmem.bak", orig, 0o600); err != nil {
			return fmt.Errorf("backup: %w", err)
		}
		if fi, err := os.Stat(path); err == nil {
			perm = fi.Mode().Perm()
		}
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op once renamed
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), perm); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// cmdHooks installs, removes or reports RecallMem's hook entries for one agent.
func cmdHooks(args []string, stdout, stderr io.Writer) int {
	const usageLine = "usage: recallmem hooks install|uninstall|status --agent claude|codex|antigravity [--dry-run]"
	if len(args) == 0 || !slices.Contains([]string{"install", "uninstall", "status"}, args[0]) {
		fmt.Fprintln(stderr, usageLine)
		return 2
	}
	action := args[0]
	fs := flag.NewFlagSet("hooks "+action, flag.ContinueOnError)
	fs.SetOutput(stderr)
	agent := fs.String("agent", "", "claude, codex or antigravity")
	dry := fs.Bool("dry-run", false, "print the resulting JSON and write nothing")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if err := validAgent(*agent); err != nil {
		fmt.Fprintln(stderr, "recallmem hooks:", err)
		fmt.Fprintln(stderr, usageLine)
		return 2
	}
	if *agent == agentOMP || *agent == agentPi {
		return cmdExtensionHooks(action, *agent, *dry, stdout, stderr)
	}
	path, err := hookFile(*agent)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem hooks:", err)
		return 1
	}
	root, orig, existed, err := readHookDoc(path)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem hooks:", err)
		return 1
	}
	if action == "status" {
		printHookStatus(stdout, *agent, path, root, existed)
		return 0
	}
	var changed bool
	if action == "install" {
		changed, err = installHooks(root, *agent)
	} else {
		changed, err = uninstallHooks(root, *agent)
	}
	if err != nil {
		fmt.Fprintln(stderr, "recallmem hooks:", err)
		return 1
	}
	if *dry {
		data, err := encodeHookDoc(root)
		if err != nil {
			fmt.Fprintln(stderr, "recallmem hooks:", err)
			return 1
		}
		stdout.Write(data)
		fmt.Fprintf(stderr, "dry run: %s not written\n", path)
		return 0
	}
	if !changed {
		if action == "install" {
			fmt.Fprintf(stdout, "RecallMem hooks already installed in %s, nothing changed\n", path)
		} else {
			fmt.Fprintf(stdout, "no RecallMem hooks in %s, nothing changed\n", path)
		}
		return 0
	}
	data, err := encodeHookDoc(root)
	if err == nil {
		err = writeHookDoc(path, data, orig, existed)
	}
	if err != nil {
		fmt.Fprintln(stderr, "recallmem hooks:", err)
		return 1
	}
	if action == "install" {
		fmt.Fprintf(stdout, "installed RecallMem hooks in %s\n", path)
		printHookStatus(stdout, *agent, path, root, true)
		if *agent == agentCodex {
			fmt.Fprintln(stdout, codexTrustLine)
			fmt.Fprintln(stdout, codexConfigLine)
		}
	} else {
		fmt.Fprintf(stdout, "removed RecallMem hooks from %s\n", path)
	}
	return 0
}

// printHookStatus prints one line per RecallMem event: installed or not installed.
func printHookStatus(w io.Writer, agent, path string, root map[string]any, existed bool) {
	note := ""
	if !existed {
		note = " (file does not exist)"
	}
	fmt.Fprintf(w, "%s hooks in %s%s\n", agent, path, note)
	installed := installedEvents(root, agent)
	for i, spec := range hookSpecs[agent] {
		state := "not installed"
		if installed[i] {
			state = "installed"
		}
		fmt.Fprintf(w, "  %s (%s): %s\n", spec.event, spec.sub, state)
	}
}
