package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

// UsageProjectCmd is the usage line of allow and deny.
const UsageProjectCmd = "usage: recallmem allow|deny <project> [--dry-run]"

// ValidProjectName refuses a name that cannot be written as a quoted item of the TOML list.
func ValidProjectName(p string) error {
	if p == "" {
		return fmt.Errorf("a project name is required; %s", UsageProjectCmd)
	}
	if strings.ContainsAny(p, `"'\[],#`) || strings.TrimSpace(p) != p || strings.IndexFunc(p, unicode.IsControl) >= 0 {
		return fmt.Errorf("project name %q cannot be written to privacy.remote_projects", p)
	}
	return nil
}

// stripComment returns s up to a # that is outside quotes.
func stripComment(s string) string {
	var q rune
	for i, r := range s {
		switch {
		case q != 0:
			if r == q {
				q = 0
			}
		case r == '"' || r == '\'':
			q = r
		case r == '#':
			return s[:i]
		}
	}
	return s
}

// tableName returns the name of a [table] header line, or "" when the line is not one.
func tableName(line string) string {
	code := strings.TrimSpace(stripComment(line))
	if !strings.HasPrefix(code, "[") || !strings.HasSuffix(code, "]") {
		return ""
	}
	return strings.TrimSpace(code[1 : len(code)-1])
}

// quotedItems reads a single-line list of quoted names, such as ["a", 'b'].
func quotedItems(list string) ([]string, error) {
	var out []string
	for _, item := range strings.Split(list[1:len(list)-1], ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if len(item) < 2 || (item[0] != '"' && item[0] != '\'') || item[len(item)-1] != item[0] || strings.ContainsAny(item[1:len(item)-1], `"'`) {
			return nil, fmt.Errorf("%s is not a quoted name", item)
		}
		out = append(out, item[1:len(item)-1])
	}
	return out, nil
}

// EditRemoteProjects returns src with project added to the remote_projects list of the
// [privacy] table. changed is false when the project is already listed. Only the value
// line changes, and a trailing comment stays. It refuses a list that spans several lines,
// a value that is not a list, and text that does not parse afterwards.
func EditRemoteProjects(src, project string) (out string, changed bool, err error) {
	lines := strings.SplitAfter(src, "\n")
	inPrivacy := false
	privacyAt, keyAt, privacyTables := -1, -1, 0
	for i, raw := range lines {
		t := strings.TrimSpace(raw)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if strings.HasPrefix(t, "[") {
			inPrivacy = tableName(t) == "privacy"
			if inPrivacy {
				privacyAt = i
				privacyTables++
			}
			continue
		}
		if k, _, ok := strings.Cut(t, "="); inPrivacy && ok && strings.TrimSpace(k) == "remote_projects" {
			if keyAt >= 0 {
				return "", false, errors.New("remote_projects appears twice in [privacy]")
			}
			keyAt = i
		}
	}
	if privacyTables > 1 {
		return "", false, errors.New("[privacy] appears twice")
	}

	quoted := `"` + project + `"`
	if keyAt < 0 {
		// No list yet: add the key under an existing [privacy] table, or add the table.
		line := "remote_projects = [" + quoted + "]\n"
		if privacyAt >= 0 {
			if !strings.HasSuffix(lines[privacyAt], "\n") {
				lines[privacyAt] += "\n"
			}
			out = strings.Join(slices.Insert(lines, privacyAt+1, line), "")
		} else {
			out = src
			if out != "" && !strings.HasSuffix(out, "\n") {
				out += "\n"
			}
			if out != "" {
				out += "\n"
			}
			out += "[privacy]\n" + line
		}
	} else {
		code := stripComment(lines[keyAt])
		_, val, _ := strings.Cut(code, "=")
		val = strings.TrimSpace(val)
		switch {
		case !strings.HasPrefix(val, "["):
			return "", false, errors.New("remote_projects is not a list")
		case !strings.HasSuffix(val, "]"):
			return "", false, errors.New("remote_projects spans several lines; edit config.toml by hand")
		}
		items, err := quotedItems(val)
		if err != nil {
			return "", false, fmt.Errorf("remote_projects cannot be parsed: %w", err)
		}
		if slices.Contains(items, project) {
			return src, false, nil
		}
		raw := lines[keyAt]
		end := strings.LastIndex(code, "]") // code is a prefix of raw, so the index is valid for raw
		head, rest := raw[:end], raw[end:]
		inside := strings.TrimSpace(head[strings.Index(head, "[")+1:])
		sep := ", "
		switch {
		case inside == "":
			sep = ""
		case strings.HasSuffix(inside, ","):
			sep = " "
		}
		lines[keyAt] = head + sep + quoted + rest
		out = strings.Join(lines, "")
	}

	// Check the result the way the config loader reads it.
	tbl, err := parseTOML(out)
	if err != nil {
		return "", false, fmt.Errorf("the edited config does not parse: %w", err)
	}
	got, err := parseList(tbl["privacy"]["remote_projects"])
	if err != nil || !slices.Contains(got, project) {
		return "", false, errors.New("the edit did not add the project; config left unchanged")
	}
	return out, true, nil
}

// ReadOptional returns the file's text, or "" with existed false when it is missing.
func ReadOptional(path string) (string, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(data), true, nil
}

// AllowInConfig lists project in privacy.remote_projects of the config file. The original
// is kept as config.toml.bak first. It reports whether the file changed.
func AllowInConfig(project string) (bool, error) {
	path, err := ConfigPath()
	if err != nil {
		return false, err
	}
	src, existed, err := ReadOptional(path)
	if err != nil {
		return false, err
	}
	out, changed, err := EditRemoteProjects(src, project)
	if err != nil || !changed {
		return false, err
	}
	perm := fs.FileMode(0o600)
	if existed {
		// The config can hold api_key, so the backup is private.
		if err := WriteFileAtomic(path+".bak", []byte(src), 0o600); err != nil {
			return false, fmt.Errorf("backup: %w", err)
		}
		if fi, err := os.Stat(path); err == nil {
			perm = fi.Mode().Perm()
		}
	}
	return true, WriteFileAtomic(path, []byte(out), perm)
}

// Allowed says whether project may send transcripts to a remote endpoint: it is listed in
// RemoteProjects, or cwd sits in a plain folder whose name is listed. The walk up from cwd
// never leaves a git repo, so a repo below an allowed folder must be listed itself.
func Allowed(cfg Config, project, cwd string) bool {
	if slices.Contains(cfg.RemoteProjects, project) {
		return true
	}
	if cwd == "" || hasGit(cwd) {
		return false
	}
	for dir := filepath.Dir(cwd); ; dir = filepath.Dir(dir) {
		if slices.Contains(cfg.RemoteProjects, strings.ToLower(filepath.Base(dir))) {
			return true
		}
		if hasGit(dir) || filepath.Dir(dir) == dir {
			return false
		}
	}
}

func hasGit(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}
