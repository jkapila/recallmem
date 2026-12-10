package memory

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/jkapila/recallmem/internal/config"
)

// EditOutcome describes what ApplyEdit wrote to disk.
type EditOutcome struct {
	Changed  bool
	Merged   bool
	MergeRes Result
	Redacted []string
	Deleted  []string // keys the editor removed, kept removed in a merge
}

// NewProjectDoc returns the standard header and empty sections for a project memory file.
func NewProjectDoc(project string) string {
	return newDoc("Project memory: "+project, project, "Facts", "Decisions", "Handoff")
}

// NewUserDoc returns the standard header and empty section for user.md.
func NewUserDoc() string {
	return newDoc("User memory", "user", "User")
}

// EnsureFile reads path under the memory lock, creating it with fresh if missing,
// and returns its contents and sha256 digest.
func EnsureFile(path, fresh string) ([]byte, [32]byte, error) {
	unlock, err := lock(path)
	if err != nil {
		return nil, [32]byte{}, err
	}
	defer unlock()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if werr := config.WriteFileAtomic(path, []byte(fresh), 0o600); werr != nil {
			return nil, [32]byte{}, werr
		}
		data = []byte(fresh)
	} else if err != nil {
		return nil, [32]byte{}, err
	}
	return data, sha256.Sum256(data), nil
}

// ValidateDoc validates every recallmem item line in text with ParseItem and Clean.
// Unknown lines are preserved byte for byte. If any item line is invalid, reasons
// lists the per-line errors.
func ValidateDoc(text string) (cleanedText string, items []Item, redacted []string, reasons []string) {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		it, ok := ParseItem(line)
		if !ok {
			continue
		}
		c, rules, err := Clean(it)
		if err != nil {
			reasons = append(reasons, fmt.Sprintf("line %d: %v", i+1, err))
			continue
		}
		redacted = append(redacted, rules...)
		items = append(items, c)
		if len(rules) > 0 || c.Key != it.Key || c.Value != it.Value {
			suffix := ""
			if strings.HasSuffix(line, "\r") {
				suffix = "\r"
			}
			lines[i] = Format(c) + suffix
		}
	}
	if len(reasons) > 0 {
		return "", nil, nil, reasons
	}
	return strings.Join(lines, "\n"), items, redacted, nil
}

// ApplyEdit writes validated cleanedText to path under the memory lock if path still
// has origHash on disk. If path changed on disk meanwhile, it re-merges items into
// the current file with Merge instead of overwriting, and retires the items the editor
// deleted (present in origText, absent from items) so the merge does not bring them back.
func ApplyEdit(path string, origHash [32]byte, origText, cleanedText string, items []Item, redacted []string) (EditOutcome, error) {
	var out EditOutcome
	out.Redacted = redacted
	unlock, err := lock(path)
	if err != nil {
		return out, err
	}
	defer unlock()
	diskBytes, err := os.ReadFile(path)
	if err != nil {
		return out, err
	}
	if sha256.Sum256(diskBytes) == origHash {
		if string(diskBytes) == cleanedText {
			return out, nil
		}
		if err := config.WriteFileAtomic(path, []byte(cleanedText), 0o600); err != nil {
			return out, err
		}
		out.Changed = true
		return out, nil
	}
	today := now().Format("2006-01-02")
	merged, res := Merge(string(diskBytes), items, today)
	kept := map[string]bool{}
	for _, it := range items {
		kept[class(it.Kind)+"|"+NormKey(it.Key)] = true
	}
	for _, l := range strings.Split(origText, "\n") {
		it, ok := ParseItem(l)
		if !ok || it.Key == "" || it.Kind == "handoff" || kept[class(it.Kind)+"|"+NormKey(it.Key)] {
			continue
		}
		if m, _, found := retire(merged, it.Key, today); found {
			merged = m
			out.Deleted = append(out.Deleted, it.Key)
		}
	}
	out.Merged = true
	out.MergeRes = res
	if merged == string(diskBytes) {
		return out, nil
	}
	if err := config.WriteFileAtomic(path, []byte(merged), 0o600); err != nil {
		return out, err
	}
	out.Changed = true
	return out, nil
}
