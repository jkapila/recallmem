package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/memory"
	"github.com/jkapila/recallmem/internal/redact"
	"github.com/jkapila/recallmem/internal/store"
)

const memoryUsage = "usage: recallmem memory [--cwd DIR] [--user] [--edit]\n"

func parseMemoryArgs(args []string) (cwd string, user, edit, ok bool) {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--cwd" && i+1 < len(args):
			cwd = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--cwd="):
			cwd = strings.TrimPrefix(args[i], "--cwd=")
		case args[i] == "--user":
			user = true
		case args[i] == "--edit":
			edit = true
		default:
			return "", false, false, false
		}
	}
	return cwd, user, edit, true
}

func resolveEditor() string {
	if v := os.Getenv("VISUAL"); v != "" {
		return v
	}
	if e := os.Getenv("EDITOR"); e != "" {
		return e
	}
	if runtime.GOOS == "windows" {
		return "notepad"
	}
	return "vi"
}

func editorCommand(editor, filePath string) *exec.Cmd {
	if _, err := os.Stat(editor); err == nil {
		return exec.Command(editor, filePath)
	}
	parts := strings.Fields(editor)
	if len(parts) == 0 {
		return exec.Command(editor, filePath)
	}
	return exec.Command(parts[0], append(parts[1:], filePath)...)
}

func cmdMemory(args []string, stdout, stderr io.Writer) int {
	cwd, userFlag, editFlag, ok := parseMemoryArgs(args)
	if !ok {
		fmt.Fprint(stderr, memoryUsage)
		return 2
	}

	var (
		path        string
		fresh       string
		project     string
		resolvedCwd string
		eng         *store.Engram
		err         error
	)
	if userFlag {
		path, err = memory.UserFile()
		fresh = memory.NewUserDoc()
	} else {
		project, resolvedCwd, eng, err = memoryProject(cwd)
		if err == nil {
			path, err = memory.File(project)
			fresh = memory.NewProjectDoc(project)
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "recallmem: memory: %v\n", err)
		return 1
	}

	if !editFlag {
		return showMemoryFile(path, stdout, stderr)
	}

	origBytes, origHash, err := memory.EnsureFile(path, fresh)
	if err != nil {
		fmt.Fprintf(stderr, "recallmem: memory: %v\n", err)
		return 1
	}

	tmp, err := os.CreateTemp("", "recallmem-memory-*.md")
	if err != nil {
		fmt.Fprintf(stderr, "recallmem: memory: %v\n", err)
		return 1
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(origBytes); err != nil {
		tmp.Close()
		fmt.Fprintf(stderr, "recallmem: memory: %v\n", err)
		return 1
	}
	if err := tmp.Close(); err != nil {
		fmt.Fprintf(stderr, "recallmem: memory: %v\n", err)
		return 1
	}

	editor := resolveEditor()
	cmd := editorCommand(editor, tmpPath)
	cmd.Stdin = os.Stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(stderr, "recallmem: memory: editor %q failed: %v\n", editor, err)
		return 1
	}

	editedBytes, err := os.ReadFile(tmpPath)
	if err != nil {
		fmt.Fprintf(stderr, "recallmem: memory: %v\n", err)
		return 1
	}
	if string(editedBytes) == string(origBytes) {
		fmt.Fprintf(stdout, "no changes: %s\n", path)
		return 0
	}

	cleanedText, items, redacted, reasons := memory.ValidateDoc(string(editedBytes))
	if len(reasons) > 0 {
		rejectedPath := path + ".rejected"
		if werr := config.WriteFileAtomic(rejectedPath, editedBytes, 0o600); werr != nil {
			fmt.Fprintf(stderr, "recallmem: memory: could not write %s: %v\n", rejectedPath, werr)
		}
		for _, r := range reasons {
			fmt.Fprintf(stderr, "recallmem: memory: %s\n", r)
		}
		fmt.Fprintf(stderr, "recallmem: memory: validation failed; saved rejected buffer to %s\n", rejectedPath)
		return 2
	}

	outcome, err := memory.ApplyEdit(path, origHash, string(origBytes), cleanedText, items, redacted)
	if err != nil {
		fmt.Fprintf(stderr, "recallmem: memory: %v\n", err)
		return 1
	}

	if outcome.Merged {
		printMergeOutcome(path, outcome, stdout)
	} else if outcome.Changed {
		line := "saved: " + path
		if len(outcome.Redacted) > 0 {
			line += " [redacted: " + redact.HitSummary(outcome.Redacted) + "]"
		}
		fmt.Fprintln(stdout, line)
	} else {
		fmt.Fprintf(stdout, "no changes: %s\n", path)
	}

	if outcome.Changed && !userFlag {
		syncWarn(eng, project, resolvedCwd, stderr)
	}
	return 0
}

func showMemoryFile(path string, stdout, stderr io.Writer) int {
	fmt.Fprintln(stdout, path)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintln(stdout, "(no memory file yet)")
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "recallmem: memory: %v\n", err)
		return 1
	}
	count := 0
	for _, line := range strings.Split(string(data), "\n") {
		if it, ok := memory.ParseItem(line); ok {
			fmt.Fprintln(stdout, memory.Format(it))
			count++
		}
	}
	if count == 0 {
		fmt.Fprintln(stdout, "(no items)")
	}
	return 0
}

func printMergeOutcome(path string, outcome memory.EditOutcome, stdout io.Writer) {
	fmt.Fprintf(stdout, "merged concurrent changes into %s:\n", path)
	for _, a := range outcome.MergeRes.Added {
		fmt.Fprintf(stdout, "  added: %s\n", memory.Format(noSince(a)))
	}
	for _, r := range outcome.MergeRes.Replaced {
		fmt.Fprintf(stdout, "  replaced: %s (was %s)\n", memory.Format(noSince(r.Item)), r.Old)
	}
	for _, ig := range outcome.MergeRes.Ignored {
		fmt.Fprintf(stdout, "  ignored: %s\n", ig)
	}
	for _, k := range outcome.Deleted {
		fmt.Fprintf(stdout, "  deleted: %s (kept deleted)\n", k)
	}
	if len(outcome.Deleted) == 0 && len(outcome.MergeRes.Added) == 0 && len(outcome.MergeRes.Replaced) == 0 && len(outcome.MergeRes.Ignored) == 0 {
		fmt.Fprintln(stdout, "  (no new changes)")
	}
	if len(outcome.Redacted) > 0 {
		fmt.Fprintf(stdout, "  [redacted: %s]\n", redact.HitSummary(outcome.Redacted))
	}
}
