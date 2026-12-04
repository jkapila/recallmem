package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"unicode"
)

// `allow` and `deny` answer the first-session question for a project. allow lists the
// project in privacy.remote_projects with a text edit that keeps comments and other lines.
// deny records the answer in projects.json only; it never removes a listed project.

const usageProjectCmd = "usage: recallmem allow|deny <project> [--dry-run]"

// projectArg reads the project name and --dry-run from the arguments, in either order.
func projectArg(args []string) (string, bool, error) {
	var project string
	dry := false
	for _, a := range args {
		switch {
		case a == "--dry-run":
			dry = true
		case strings.HasPrefix(a, "-"):
			return "", false, fmt.Errorf("unknown flag %s; %s", a, usageProjectCmd)
		case project != "":
			return "", false, fmt.Errorf("one project at a time; %s", usageProjectCmd)
		default:
			project = a
		}
	}
	if err := validProjectName(project); err != nil {
		return "", false, err
	}
	return project, dry, nil
}

// validProjectName refuses a name that cannot be written as a quoted item of the TOML list.
func validProjectName(p string) error {
	if p == "" {
		return fmt.Errorf("a project name is required; %s", usageProjectCmd)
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

// editRemoteProjects returns src with project added to the remote_projects list of the
// [privacy] table. changed is false when the project is already listed. Only the value
// line changes, and a trailing comment stays. It refuses a list that spans several lines,
// a value that is not a list, and text that does not parse afterwards.
func editRemoteProjects(src, project string) (out string, changed bool, err error) {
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

// readOptional returns the file's text, or "" with existed false when it is missing.
func readOptional(path string) (string, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(data), true, nil
}

// allowInConfig lists project in privacy.remote_projects of the config file. The original
// is kept as config.toml.bak first. It reports whether the file changed.
func allowInConfig(project string) (bool, error) {
	path, err := configPath()
	if err != nil {
		return false, err
	}
	src, existed, err := readOptional(path)
	if err != nil {
		return false, err
	}
	out, changed, err := editRemoteProjects(src, project)
	if err != nil || !changed {
		return false, err
	}
	perm := fs.FileMode(0o600)
	if existed {
		// The config can hold api_key, so the backup is private.
		if err := writeFileAtomic(path+".bak", []byte(src), 0o600); err != nil {
			return false, fmt.Errorf("backup: %w", err)
		}
		if fi, err := os.Stat(path); err == nil {
			perm = fi.Mode().Perm()
		}
	}
	return true, writeFileAtomic(path, []byte(out), perm)
}

// addedLines returns the lines of after that are not in before, for a dry run to show.
func addedLines(before, after string) []string {
	old := strings.Split(before, "\n")
	var out []string
	for _, l := range strings.Split(after, "\n") {
		if l != "" && !slices.Contains(old, l) {
			out = append(out, l)
		}
	}
	return out
}

// previewAllow prints the lines an allow would add, and writes nothing.
func previewAllow(project, path string, stdout, stderr io.Writer) int {
	src, _, err := readOptional(path)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem allow:", err)
		return 1
	}
	out, changed, err := editRemoteProjects(src, project)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem allow:", err)
		return 1
	}
	if !changed {
		fmt.Fprintf(stdout, "%s is already in privacy.remote_projects in %s; nothing to change\n", project, path)
		return 0
	}
	for _, l := range addedLines(src, out) {
		fmt.Fprintln(stdout, "+ "+l)
	}
	fmt.Fprintf(stdout, "dry run: would add %s to privacy.remote_projects in %s (backup %s.bak); nothing written\n", project, path, path)
	return 0
}

// cmdAllow lists a project in privacy.remote_projects and marks it allowed in projects.json.
func cmdAllow(args []string, stdout, stderr io.Writer) int {
	project, dry, err := projectArg(args)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem allow:", err)
		return 2
	}
	path, err := configPath()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem allow:", err)
		return 1
	}
	if dry {
		return previewAllow(project, path, stdout, stderr)
	}
	changed, err := allowInConfig(project)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem allow:", err)
		return 1
	}
	if changed {
		fmt.Fprintf(stdout, "added %s to privacy.remote_projects in %s (backup %s.bak)\n", project, path, path)
	} else {
		fmt.Fprintf(stdout, "%s is already in privacy.remote_projects in %s\n", project, path)
	}
	if err := updateProject(project, func(r *projectRecord) { r.Decision = decisionAllowed }); err != nil {
		fmt.Fprintln(stderr, "recallmem allow: record the decision:", err)
		return 1
	}
	return 0
}

// cmdDeny records that the user refused a project. RecallMem will not ask again, and a
// denied project gets no first-session block or starter brief. The config is not changed.
func cmdDeny(args []string, stdout, stderr io.Writer) int {
	project, dry, err := projectArg(args)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem deny:", err)
		return 2
	}
	path, err := projectsPath()
	if err != nil {
		fmt.Fprintln(stderr, "recallmem deny:", err)
		return 1
	}
	m, err := loadProjects(path)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem deny:", err)
		return 1
	}
	if m[project].Decision == decisionDenied {
		fmt.Fprintf(stdout, "%s is already denied in %s\n", project, path)
		return 0
	}
	if dry {
		fmt.Fprintf(stdout, "dry run: would record %s as denied in %s; nothing written\n", project, path)
		return 0
	}
	if err := updateProject(project, func(r *projectRecord) { r.Decision = decisionDenied }); err != nil {
		fmt.Fprintln(stderr, "recallmem deny:", err)
		return 1
	}
	fmt.Fprintf(stdout, "denied %s: recorded in %s; RecallMem will not ask again\n", project, path)
	if cfg, err := loadConfig(); err == nil && slices.Contains(cfg.RemoteProjects, project) {
		fmt.Fprintf(stdout, "note: %s is still in privacy.remote_projects; remove it there to stop its summaries\n", project)
	}
	return 0
}
