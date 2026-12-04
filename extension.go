package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// oh-my-pi (omp) and pi load a TypeScript extension rather than a hooks file. The
// extension only shells out to this binary. The binary's absolute path is written into
// the copy at install time.

const (
	agentOMP = "omp"
	agentPi  = "pi"

	// extMarker is in every extension RecallMem writes. Uninstall removes only files that have it.
	extMarker = "RECALLMEM_EXTENSION"
	// extPlaceholder is the binary path in the embedded source.
	extPlaceholder = `"__RECALLMEM_BIN__"`
)

//go:embed extensions/omp/index.ts
var ompExtensionSrc []byte

//go:embed extensions/pi/recallmem.ts
var piExtensionSrc []byte

// extensionTarget says where an agent loads the extension from.
type extensionTarget struct {
	file   string // the extension file RecallMem writes
	config string // omp only: the config.yml that lists the extension directory
	entry  string // omp only: the directory line added to config.yml's extensions list
}

// extensionFor returns the install locations for omp or pi. omp gets its own directory
// outside its auto-loaded extensions folder, so the extension is listed only once, in config.yml.
// pi auto-loads single files from its extensions folder.
func extensionFor(agent string) (extensionTarget, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return extensionTarget{}, err
	}
	switch agent {
	case agentOMP:
		dir := filepath.Join(home, ".omp", "agent", "recallmem")
		return extensionTarget{file: filepath.Join(dir, "index.ts"), config: filepath.Join(home, ".omp", "agent", "config.yml"), entry: dir}, nil
	case agentPi:
		return extensionTarget{file: filepath.Join(home, ".pi", "agent", "extensions", "recallmem.ts")}, nil
	}
	return extensionTarget{}, fmt.Errorf("%q has no extension", agent)
}

// extensionSource is the embedded extension with this binary's absolute path in it.
func extensionSource(agent string) ([]byte, error) {
	src := ompExtensionSrc
	if agent == agentPi {
		src = piExtensionSrc
	}
	exe, err := hookExecutable()
	if err != nil {
		return nil, err
	}
	if abs, err := filepath.Abs(exe); err == nil {
		exe = abs
	}
	quoted, err := json.Marshal(exe)
	if err != nil {
		return nil, err
	}
	if !bytes.Contains(src, []byte(extPlaceholder)) {
		return nil, errors.New("embedded extension has no binary placeholder")
	}
	return bytes.Replace(src, []byte(extPlaceholder), quoted, 1), nil
}

// yamlItemRe matches one item of a block list: two spaces, a dash, the value.
var yamlItemRe = regexp.MustCompile(`^  - (.*)$`)

// yamlListValue reads one list item's value, without quotes or a trailing comment.
func yamlListValue(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

// yamlItem writes a path as a list item. A path with a character that YAML reads as
// syntax is quoted.
func yamlItem(path string) string {
	if strings.ContainsAny(path, " :#'\"") {
		return `  - "` + strings.ReplaceAll(path, `"`, `\"`) + `"`
	}
	return "  - " + path
}

// editOmpConfig adds or removes the extension directory in config.yml's top-level
// extensions list. It edits the text, so the rest of the file keeps its layout. It
// refuses any structure it does not know: a flow list, a second extensions key, or a
// list indented differently. It returns the new text and whether it changed.
func editOmpConfig(orig, entry string, add bool) (string, bool, error) {
	lines := strings.Split(strings.TrimSuffix(orig, "\n"), "\n")
	key := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "extensions:") {
			if key >= 0 {
				return "", false, errors.New("config.yml has two extensions keys, nothing changed")
			}
			if strings.TrimSpace(l) != "extensions:" {
				return "", false, fmt.Errorf("config.yml extensions is not a block list (%q), nothing changed", strings.TrimSpace(l))
			}
			key = i
		}
	}
	if key < 0 {
		if !add {
			return orig, false, nil
		}
		text := strings.TrimSuffix(orig, "\n")
		if text != "" {
			text += "\n"
		}
		return text + "extensions:\n" + yamlItem(entry) + "\n", true, nil
	}
	// The list runs from key+1 while lines are items (or blank); anything else ends it.
	end := key + 1
	var items []int
	for end < len(lines) {
		l := lines[end]
		if strings.TrimSpace(l) == "" {
			end++
			continue
		}
		if !strings.HasPrefix(l, " ") {
			break
		}
		if !yamlItemRe.MatchString(l) {
			return "", false, fmt.Errorf("config.yml extensions list has an unexpected line %q, nothing changed", l)
		}
		items = append(items, end)
		end++
	}
	found := -1
	for _, i := range items {
		if yamlListValue(yamlItemRe.FindStringSubmatch(lines[i])[1]) == entry {
			found = i
		}
	}
	if add {
		if found >= 0 {
			return orig, false, nil
		}
		at := key
		if len(items) > 0 {
			at = items[len(items)-1]
		}
		out := append([]string{}, lines[:at+1]...)
		out = append(out, yamlItem(entry))
		out = append(out, lines[at+1:]...)
		return strings.Join(out, "\n") + "\n", true, nil
	}
	if found < 0 {
		return orig, false, nil
	}
	var out []string
	for i, l := range lines {
		if i == found {
			continue
		}
		if i == key && len(items) == 1 {
			continue // the list is empty now: drop the key too
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n") + "\n", true, nil
}

// hasMarker reports whether an existing file is one RecallMem wrote.
func hasMarker(data []byte) bool {
	return bytes.Contains(data, []byte(extMarker))
}

// cmdExtensionHooks is hooks install|uninstall|status for omp and pi. Like the hooks
// files, it backs up the config before a change, writes through a temp file, and does
// nothing on --dry-run.
func cmdExtensionHooks(action, agent string, dry bool, stdout, stderr io.Writer) int {
	t, err := extensionFor(agent)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem hooks:", err)
		return 1
	}
	if action == "status" {
		printExtensionStatus(stdout, agent, t)
		return 0
	}
	fileOK, err := extensionFileState(t.file)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem hooks:", err)
		return 1
	}
	var cfgOrig []byte
	cfgExisted := false
	cfgChanged := false
	var cfgNew string
	if agent == agentOMP {
		cfgOrig, err = os.ReadFile(t.config)
		if err != nil {
			fmt.Fprintf(stderr, "recallmem hooks: %v (is omp set up? config.yml is required)\n", err)
			return 1
		}
		cfgExisted = true
		cfgNew, cfgChanged, err = editOmpConfig(string(cfgOrig), t.entry, action == "install")
		if err != nil {
			fmt.Fprintln(stderr, "recallmem hooks:", err)
			return 1
		}
	}
	switch action {
	case "install":
		src, err := extensionSource(agent)
		if err != nil {
			fmt.Fprintln(stderr, "recallmem hooks:", err)
			return 1
		}
		if fileOK == extForeign {
			fmt.Fprintf(stderr, "recallmem hooks: %s exists and is not RecallMem's, nothing changed\n", t.file)
			return 1
		}
		fileChanged := fileOK != extSame || !bytes.Equal(mustRead(t.file), src)
		if !fileChanged && !cfgChanged {
			fmt.Fprintf(stdout, "RecallMem %s extension already installed at %s, nothing changed\n", agent, t.file)
			return 0
		}
		if dry {
			fmt.Fprintf(stdout, "dry run: would write %s (%d bytes)\n", t.file, len(src))
			if cfgChanged {
				fmt.Fprintf(stdout, "dry run: would change %s:\n%s", t.config, cfgNew)
			}
			fmt.Fprintln(stderr, "dry run: nothing written")
			return 0
		}
		if fileChanged {
			if err := writeExtensionFile(t.file, src); err != nil {
				fmt.Fprintln(stderr, "recallmem hooks:", err)
				return 1
			}
		}
		if cfgChanged {
			if err := writeHookDoc(t.config, []byte(cfgNew), cfgOrig, cfgExisted); err != nil {
				fmt.Fprintln(stderr, "recallmem hooks:", err)
				return 1
			}
		}
		fmt.Fprintf(stdout, "installed RecallMem %s extension at %s\n", agent, t.file)
		if agent == agentOMP {
			fmt.Fprintf(stdout, "listed in %s under extensions\n", t.config)
		}
		return 0
	case "uninstall":
		if fileOK == extForeign {
			fmt.Fprintf(stderr, "recallmem hooks: %s is not RecallMem's, left alone\n", t.file)
		}
		if !cfgChanged && fileOK != extSame {
			fmt.Fprintf(stdout, "no RecallMem %s extension in %s, nothing changed\n", agent, t.file)
			return 0
		}
		if dry {
			fmt.Fprintf(stdout, "dry run: would remove %s\n", t.file)
			if cfgChanged {
				fmt.Fprintf(stdout, "dry run: would change %s:\n%s", t.config, cfgNew)
			}
			fmt.Fprintln(stderr, "dry run: nothing written")
			return 0
		}
		if cfgChanged {
			if err := writeHookDoc(t.config, []byte(cfgNew), cfgOrig, cfgExisted); err != nil {
				fmt.Fprintln(stderr, "recallmem hooks:", err)
				return 1
			}
		}
		if fileOK == extSame {
			if err := os.Remove(t.file); err != nil && !errors.Is(err, fs.ErrNotExist) {
				fmt.Fprintln(stderr, "recallmem hooks:", err)
				return 1
			}
			os.Remove(filepath.Dir(t.file)) // only if empty; omp's own directory is ours
		}
		fmt.Fprintf(stdout, "removed RecallMem %s extension from %s\n", agent, t.file)
		return 0
	}
	return 2
}

// extension file states
const (
	extAbsent = iota
	extSame   // written by RecallMem
	extForeign
)

// extensionFileState says whether the extension file is absent, RecallMem's, or someone else's.
func extensionFileState(path string) (int, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return extAbsent, nil
	}
	if err != nil {
		return extAbsent, err
	}
	if hasMarker(data) {
		return extSame, nil
	}
	return extForeign, nil
}

// mustRead returns a file's bytes, or nil when it cannot be read (an absent file compares unequal).
func mustRead(path string) []byte {
	data, _ := os.ReadFile(path)
	return data
}

// writeExtensionFile writes the extension through a temp file in its directory.
func writeExtensionFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// printExtensionStatus shows whether the extension file exists, and for omp whether
// config.yml lists it.
func printExtensionStatus(w io.Writer, agent string, t extensionTarget) {
	state, _ := extensionFileState(t.file)
	fmt.Fprintf(w, "%s extension at %s: %s\n", agent, t.file, map[int]string{extAbsent: "not installed", extSame: "installed", extForeign: "present but not RecallMem's"}[state])
	if agent != agentOMP {
		return
	}
	data, err := os.ReadFile(t.config)
	if err != nil {
		fmt.Fprintf(w, "  %s: not readable\n", t.config)
		return
	}
	_, changed, err := editOmpConfig(string(data), t.entry, true)
	listed := err == nil && !changed
	fmt.Fprintf(w, "  config %s: %s\n", t.config, map[bool]string{true: "listed", false: "not listed"}[listed])
}

// parsePiSession reads an omp or pi session file (JSONL). Only "message" lines with a
// user or assistant role count; their text blocks are kept. Tool calls, tool results,
// thinking, custom messages and session metadata are dropped.
func parsePiSession(r io.Reader) ([]Turn, error) {
	var turns []Turn
	err := eachLine(r, func(line []byte) {
		var m struct {
			Type    string `json:"type"`
			Message struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &m) != nil || m.Type != "message" {
			return
		}
		if m.Message.Role != "user" && m.Message.Role != "assistant" {
			return
		}
		var s string
		if json.Unmarshal(m.Message.Content, &s) == nil {
			turns = appendTurn(turns, m.Message.Role, s)
			return
		}
		var blocks []textBlock
		if json.Unmarshal(m.Message.Content, &blocks) != nil {
			return
		}
		for _, b := range blocks {
			if b.Type == "text" {
				turns = appendTurn(turns, m.Message.Role, b.Text)
			}
		}
	})
	return turns, err
}

// piSessionPath finds a session file by id: <sessions>/<cwd folder>/<timestamp>_<id>.jsonl.
// The folder name encodes the cwd, so the search uses only the id.
func piSessionPath(agent, id string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	sub := ".omp"
	if agent == agentPi {
		sub = ".pi"
	}
	matches, _ := filepath.Glob(filepath.Join(home, sub, "agent", "sessions", "*", "*_"+id+".jsonl"))
	if len(matches) == 0 {
		return "", fmt.Errorf("no %s session file for %s", agent, id)
	}
	return matches[0], nil
}
