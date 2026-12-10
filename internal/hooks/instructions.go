package hooks

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jkapila/recallmem"
	"github.com/jkapila/recallmem/internal/agents"
	"github.com/jkapila/recallmem/internal/config"
)

// RecallMem's rules block goes into each agent's global rules file between two marker
// lines, and its skill is copied into each agent's skills folder. Everything outside the
// markers, and any skill RecallMem did not write, is left alone.

const (
	blockBegin  = "<!-- recallmem:begin"
	blockEnd    = "<!-- recallmem:end -->"
	skillMarker = "<!-- managed by recallmem; recallmem instructions uninstall removes it -->"
	// BlockSource is where the block lives in the repository, for agents with no rules file.
	BlockSource = "instructions/recallmem.block.md"
)

// The embedded sources. A Windows checkout may embed CRLF, so both are normalized.
var (
	instructionsBlock = strings.ReplaceAll(recallmem.InstructionsBlock, "\r\n", "\n")
	skillSource       = strings.ReplaceAll(recallmem.SkillMD, "\r\n", "\n")
)

// blockLines finds the marker lines: a line that is exactly a marker once trimmed. A line that
// starts like a marker but has more on it counts as bad; a marker mentioned mid-line is prose.
func blockLines(lines []string) (begins, ends []int, bad int) {
	for i, l := range lines {
		t := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(t, blockBegin) && strings.HasSuffix(t, "-->"):
			begins = append(begins, i)
		case t == blockEnd:
			ends = append(ends, i)
		case strings.HasPrefix(t, blockBegin) || strings.HasPrefix(t, blockEnd):
			bad++
		}
	}
	return
}

// EditBlock adds (or replaces) or removes RecallMem's marked block in a rules file's text.
// With no markers, add appends the block after one blank line. With one begin line before
// one end line, the lines between them (inclusive) are replaced or removed; removal also
// takes one adjacent blank line. Any other marker layout is an error and nothing changes.
// A file that uses CRLF keeps CRLF. It returns the new text and whether it changed.
func EditBlock(orig, block string, add bool) (string, bool, error) {
	eol := "\n"
	if strings.Contains(orig, "\r\n") {
		eol = "\r\n"
	}
	// Only the block takes the file's line ending; other lines stay byte-for-byte.
	block = strings.ReplaceAll(strings.TrimRight(strings.ReplaceAll(block, "\r\n", "\n"), "\n")+"\n", "\n", eol)
	lines := strings.SplitAfter(orig, "\n")
	begins, ends, bad := blockLines(lines)
	if bad > 0 {
		return "", false, fmt.Errorf("a RecallMem marker line has other text on it, nothing changed")
	}
	isBlank := func(l string) bool { return l == "\n" || l == "\r\n" }
	var out string
	switch {
	case len(begins) == 0 && len(ends) == 0:
		if !add {
			return orig, false, nil
		}
		out = orig
		if out != "" {
			if !strings.HasSuffix(out, "\n") {
				out += eol
			}
			out += eol
		}
		out += block
	case len(begins) == 1 && len(ends) == 1 && begins[0] < ends[0]:
		before, after := lines[:begins[0]], lines[ends[0]+1:]
		if add {
			out = strings.Join(before, "") + block + strings.Join(after, "")
		} else {
			if n := len(before); n > 0 && isBlank(before[n-1]) {
				before = before[:n-1]
			} else if len(after) > 0 && isBlank(after[0]) {
				after = after[1:]
			}
			out = strings.Join(before, "") + strings.Join(after, "")
		}
	default:
		return "", false, fmt.Errorf("RecallMem markers are malformed (%d begin, %d end lines, or end before begin), nothing changed", len(begins), len(ends))
	}
	return out, out != orig, nil
}

// instructionsTarget says where an agent reads global rules and skills.
type instructionsTarget struct {
	Rules  string   // the global rules file; empty for omp and pi
	Skills []string // skills folders; the skill goes to <dir>/recallmem/SKILL.md
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// InstructionsFor returns the global rules file and skills folders of an agent. Folders
// that only some installs have are listed only when their parent already exists.
func InstructionsFor(agent string) (instructionsTarget, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return instructionsTarget{}, err
	}
	var t instructionsTarget
	switch agent {
	case agents.AgentClaude:
		t = instructionsTarget{Rules: filepath.Join(home, ".claude", "CLAUDE.md"), Skills: []string{filepath.Join(home, ".claude", "skills")}}
	case agents.AgentCodex:
		t = instructionsTarget{Rules: filepath.Join(home, ".codex", "AGENTS.md"), Skills: []string{filepath.Join(home, ".agents", "skills")}}
		if d := filepath.Join(home, ".codex", "skills"); isDir(d) {
			t.Skills = append(t.Skills, d)
		}
	case agents.AgentAntigravity:
		t.Rules = filepath.Join(home, ".gemini", "GEMINI.md")
		if isDir(filepath.Join(home, ".gemini", "antigravity")) {
			t.Skills = []string{filepath.Join(home, ".gemini", "antigravity", "skills")}
		}
	case agents.AgentOMP, agents.AgentPi:
		dir := filepath.Join(home, "."+agent, "agent")
		if isDir(dir) {
			t.Skills = []string{filepath.Join(dir, "skills")}
		}
	default:
		return t, fmt.Errorf("unknown agent %q", agent)
	}
	return t, nil
}

// skillContent is the skill with the managed marker as the first line after the frontmatter.
func skillContent() (string, error) {
	if !strings.HasPrefix(skillSource, "---\n") {
		return "", errors.New("embedded skill has no frontmatter")
	}
	end := strings.Index(skillSource[4:], "\n---\n")
	if end < 0 {
		return "", errors.New("embedded skill frontmatter is not closed")
	}
	cut := 4 + end + len("\n---\n")
	return skillSource[:cut] + skillMarker + "\n" + skillSource[cut:], nil
}

// skill file states
const (
	skillAbsent = iota
	skillOurs
	skillForeign
)

// skillState reads <dir>/recallmem/SKILL.md without following links: a symlink at either
// level, or a file without the managed marker, is someone else's.
func skillState(dir string) (state int, path, data string, err error) {
	sub := filepath.Join(dir, "recallmem")
	path = filepath.Join(sub, "SKILL.md")
	fi, err := os.Lstat(sub)
	if errors.Is(err, fs.ErrNotExist) {
		return skillAbsent, path, "", nil
	}
	if err != nil {
		return skillAbsent, path, "", err
	}
	if !fi.IsDir() {
		return skillForeign, path, "", nil
	}
	fi, err = os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return skillAbsent, path, "", nil
	}
	if err != nil {
		return skillAbsent, path, "", err
	}
	if !fi.Mode().IsRegular() {
		return skillForeign, path, "", nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return skillAbsent, path, "", err
	}
	if !strings.Contains(string(b), skillMarker) {
		return skillForeign, path, "", nil
	}
	return skillOurs, path, string(b), nil
}

// resolveRules follows a symlinked rules file (dotfile repos), so the write replaces the
// target and keeps the link. A dangling link resolves to its target, which is created;
// if the target's folder is missing it is an error. A link is never replaced.
func resolveRules(path string) (string, error) {
	for range 40 {
		if p, err := filepath.EvalSymlinks(path); err == nil {
			return p, nil
		}
		fi, err := os.Lstat(path)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			return path, nil
		}
		target, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		if !isDir(filepath.Dir(target)) {
			return "", fmt.Errorf("%s is a link to %s, whose folder does not exist; create it or fix the link", path, target)
		}
		path = target
	}
	return "", fmt.Errorf("%s: too many levels of symbolic links", path)
}

func begins(text string) bool {
	b, _, _ := blockLines(strings.SplitAfter(text, "\n"))
	return len(b) > 0
}

// BlockStatus is "installed", "outdated", "missing", "malformed", or UnreadableStatus for a rules file.
func BlockStatus(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "missing"
		}
		return UnreadableStatus
	}
	_, changed, err := EditBlock(string(b), instructionsBlock, true)
	switch {
	case err != nil:
		return "malformed"
	case !changed:
		return "installed"
	case begins(string(b)):
		return "outdated"
	}
	return "missing"
}

// SkillViaCLI is the status of a recallmem skill that another tool (the skills CLI) installed.
const SkillViaCLI = "installed (skills CLI)"

// namedRecallmem follows links and reports whether the file's frontmatter says name: recallmem.
func namedRecallmem(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return false
	}
	front, _, ok := strings.Cut(rest, "\n---")
	if !ok {
		return false
	}
	for _, l := range strings.Split(front, "\n") {
		if v, ok := strings.CutPrefix(l, "name:"); ok {
			return strings.Trim(strings.TrimSpace(v), `"'`) == "recallmem"
		}
	}
	return false
}

// SkillStatus is "installed", "outdated", "foreign", "missing", or UnreadableStatus for one skills folder.
func SkillStatus(dir string) string {
	want, _ := skillContent()
	state, _, data, err := skillState(dir)
	switch {
	case err != nil:
		return UnreadableStatus
	case state == skillForeign:
		if namedRecallmem(filepath.Join(dir, "recallmem", "SKILL.md")) {
			return SkillViaCLI
		}
		return "foreign"
	case state == skillAbsent:
		return "missing"
	case data != want:
		return "outdated"
	}
	return "installed"
}

// InstructionsSummary is the doctor line for one agent and whether everything is installed.
func InstructionsSummary(agent string) (string, bool) {
	t, err := InstructionsFor(agent)
	if err != nil {
		return err.Error(), false
	}
	var parts []string
	ok := true
	if t.Rules != "" {
		st := BlockStatus(t.Rules)
		ok = ok && st == "installed"
		parts = append(parts, fmt.Sprintf("block %s in %s", st, t.Rules))
	}
	for _, d := range t.Skills {
		st := SkillStatus(d)
		ok = ok && (st == "installed" || st == SkillViaCLI)
		part := fmt.Sprintf("skill %s in %s", st, d)
		if st == "missing" {
			part += " (hint: npx skills add <repo> -g -s recallmem)"
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return "no rules file or skills folder", false
	}
	return strings.Join(parts, ", "), ok
}

// shortcut: install/uninstall do not lock the rules file, so two runs at once can lose one edit; add a lock if that ever happens.
// CmdInstructions installs, removes or reports RecallMem's rules block and skill for one agent.
func CmdInstructions(args []string, stdout, stderr io.Writer) int {
	const usageLine = "usage: recallmem instructions install|uninstall|status --agent claude|codex|antigravity|omp|pi [--dry-run]"
	if len(args) == 0 || !slices.Contains([]string{"install", "uninstall", "status"}, args[0]) {
		fmt.Fprintln(stderr, usageLine)
		return 2
	}
	action := args[0]
	flags := flag.NewFlagSet("instructions "+action, flag.ContinueOnError)
	flags.SetOutput(stderr)
	agent := flags.String("agent", "", "claude, codex, antigravity, omp or pi")
	dry := flags.Bool("dry-run", false, "print what would change and write nothing")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	if err := agents.ValidAgent(*agent); err != nil {
		fmt.Fprintln(stderr, "recallmem instructions:", err)
		fmt.Fprintln(stderr, usageLine)
		return 2
	}
	t, err := InstructionsFor(*agent)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem instructions:", err)
		return 1
	}
	if action == "status" {
		if t.Rules != "" {
			fmt.Fprintf(stdout, "%s rules block in %s: %s\n", *agent, t.Rules, BlockStatus(t.Rules))
		}
		for _, d := range t.Skills {
			fmt.Fprintf(stdout, "%s skill in %s: %s\n", *agent, d, SkillStatus(d))
		}
		if t.Rules == "" && len(t.Skills) == 0 {
			fmt.Fprintf(stdout, "%s: no rules file or skills folder\n", *agent)
		}
		return 0
	}
	add := action == "install"

	// The rules file first: a malformed one stops the run before anything is written.
	if t.Rules != "" {
		path, err := resolveRules(t.Rules)
		if err != nil {
			fmt.Fprintln(stderr, "recallmem instructions:", err)
			return 1
		}
		orig, err := os.ReadFile(path)
		existed := err == nil
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintln(stderr, "recallmem instructions:", err)
			return 1
		}
		next, changed, err := EditBlock(string(orig), instructionsBlock, add)
		if err != nil {
			fmt.Fprintf(stderr, "recallmem instructions: %s: %v\n", path, err)
			return 1
		}
		switch {
		case !changed && add:
			fmt.Fprintf(stdout, "rules block already current in %s\n", path)
		case !changed:
			fmt.Fprintf(stdout, "no rules block in %s\n", path)
		case *dry && add:
			fmt.Fprintf(stdout, "dry run: would write this block into %s:\n%s", path, instructionsBlock)
		case *dry:
			fmt.Fprintf(stdout, "dry run: would remove the rules block from %s\n", path)
		default:
			if err := writeHookDoc(path, []byte(next), orig, existed); err != nil {
				fmt.Fprintln(stderr, "recallmem instructions:", err)
				return 1
			}
			verb := map[bool]string{true: "wrote the rules block into", false: "removed the rules block from"}[add]
			fmt.Fprintf(stdout, "%s %s (backup %s.recallmem.bak)\n", verb, path, path)
		}
	} else if add {
		fmt.Fprintf(stdout, "%s has no global rules file RecallMem edits; to use the rules, copy the block from %s in the RecallMem repository into its AGENTS.md\n", *agent, BlockSource)
	}

	want, err := skillContent()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem instructions:", err)
		return 1
	}
	for _, d := range t.Skills {
		state, path, data, err := skillState(d)
		if err != nil {
			fmt.Fprintln(stderr, "recallmem instructions:", err)
			return 1
		}
		switch {
		case state == skillForeign:
			fmt.Fprintf(stdout, "skill %s is not RecallMem's (a link or another file), left alone\n", filepath.Join(d, "recallmem"))
		case add && state == skillOurs && data == want:
			fmt.Fprintf(stdout, "skill already current at %s\n", path)
		case add && *dry:
			fmt.Fprintf(stdout, "dry run: would write %s\n", path)
		case add:
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				fmt.Fprintln(stderr, "recallmem instructions:", err)
				return 1
			}
			if err := config.WriteFileAtomic(path, []byte(want), 0o644); err != nil {
				fmt.Fprintln(stderr, "recallmem instructions:", err)
				return 1
			}
			fmt.Fprintf(stdout, "wrote skill %s\n", path)
		case state == skillAbsent:
			fmt.Fprintf(stdout, "no RecallMem skill in %s\n", d)
		case *dry:
			fmt.Fprintf(stdout, "dry run: would remove %s\n", path)
		default:
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				fmt.Fprintln(stderr, "recallmem instructions:", err)
				return 1
			}
			os.Remove(filepath.Dir(path)) // only if empty
			fmt.Fprintf(stdout, "removed skill %s\n", path)
		}
	}
	if *dry {
		fmt.Fprintln(stderr, "dry run: nothing written")
	}
	return 0
}
