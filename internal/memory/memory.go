// Package memory keeps the per-project memory file: typed, keyed lines that a
// person can edit by hand and that agents update with `recallmem save`.
//
// File grammar (one item per line):
//
//   - [fact|decision|user|handoff] key: value #tag (since YYYY-MM-DD)
//   - was: old value (D1 to D2)            history; ", retired)" after a forget
//
// Lines the parser does not own are kept byte for byte.
package memory

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jkapila/recallmem/internal/config"
	"github.com/jkapila/recallmem/internal/redact"
	"github.com/jkapila/recallmem/internal/store"
	"github.com/jkapila/recallmem/internal/transcripts"
)

// ErrInvalid marks an item that breaks the grammar (empty, too long, multi-line, bad key, unterminated PEM).
var ErrInvalid = errors.New("invalid memory item")

const (
	maxKey   = 60
	maxValue = 300
	comment  = `<!-- edit freely; the same key replaces the old value; lines starting "  - was:" are history -->`
)

// Item is one memory line. Key is empty for an append-only line; handoff items never have a key.
type Item struct {
	Kind  string   // fact, decision, user or handoff
	Key   string   // as written; matched with NormKey
	Value string   // one line, 1-300 bytes
	Tags  []string // without the leading '#'
	Since string   // YYYY-MM-DD; empty on a hand-written line
}

// Result reports what an Update or Merge did. Redacted holds rule names, never values.
type Result struct {
	Added     []Item
	Replaced  []Replaced
	Unchanged []Item
	Ignored   []string // human-readable reasons
	Redacted  []string
}

// Replaced is an item that took a new value; Old is the value it replaced.
type Replaced struct {
	Item Item
	Old  string
}

var (
	itemRe  = regexp.MustCompile(`^- \[(fact|decision|user|handoff)\] (.+)$`)
	sinceRe = regexp.MustCompile(`\s+\(since (\d{4}-\d{2}-\d{2})\)$`)
	tagRe   = regexp.MustCompile(`\s+#([A-Za-z0-9_/.-]+)$`)
	wasRe   = regexp.MustCompile(`^  - was: (.*) \((\d{4}-\d{2}-\d{2}) to (\d{4}-\d{2}-\d{2})(, retired)?\)$`)
	tagOK   = regexp.MustCompile(`^[A-Za-z0-9_/.-]+$`)
	sepRe   = regexp.MustCompile(`[\s_-]+`)
)

// NormKey is the match form of a key: lowercase, trimmed, runs of space, '-' and '_' as one space.
func NormKey(k string) string {
	return sepRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(k)), " ")
}

func validKey(k string) bool {
	n := utf8.RuneCountInString(k)
	return n >= 1 && n <= maxKey && strings.TrimSpace(k) == k && !strings.ContainsAny(k, ":#(\n\r")
}

// ParseItem parses one item line. ok is false for any line the grammar does not own
// (checkboxes, links, unknown categories, empty or over-long values).
func ParseItem(line string) (Item, bool) {
	m := itemRe.FindStringSubmatch(strings.TrimRight(line, "\r"))
	if m == nil {
		return Item{}, false
	}
	it := Item{Kind: m[1]}
	rest := m[2]
	if s := sinceRe.FindStringSubmatch(rest); s != nil {
		it.Since = s[1]
		rest = rest[:len(rest)-len(s[0])]
	}
	rest = strings.TrimSpace(rest)
	if i := strings.Index(rest, ": "); i > 0 && it.Kind != "handoff" && validKey(rest[:i]) {
		it.Key, rest = rest[:i], strings.TrimSpace(rest[i+2:])
	}
	// Trailing #tags are tags only if a value remains: "color: #ff0000" keeps its value.
	for {
		t := tagRe.FindStringSubmatch(rest)
		if t == nil || strings.TrimSpace(rest[:len(rest)-len(t[0])]) == "" {
			break
		}
		it.Tags = append([]string{t[1]}, it.Tags...)
		rest = rest[:len(rest)-len(t[0])]
	}
	it.Value = strings.TrimSpace(rest)
	if it.Value == "" || len(it.Value) > maxValue {
		return Item{}, false
	}
	return it, true
}

// Format renders an item as its file line.
func Format(it Item) string {
	var b strings.Builder
	b.WriteString("- [" + it.Kind + "] ")
	if it.Key != "" {
		b.WriteString(it.Key + ": ")
	}
	b.WriteString(it.Value)
	for _, t := range it.Tags {
		b.WriteString(" #" + t)
	}
	if it.Since != "" {
		b.WriteString(" (since " + it.Since + ")")
	}
	return b.String()
}

// class: fact and decision share one key space.
func class(kind string) string {
	if kind == "decision" {
		return "fact"
	}
	return kind
}

func heading(kind string) string {
	switch kind {
	case "decision":
		return "Decisions"
	case "handoff":
		return "Handoff"
	case "user":
		return "User"
	}
	return "Facts"
}

type doc struct{ lines []string }

func (d *doc) find(it Item) int {
	for i, l := range d.lines {
		c, ok := ParseItem(l)
		if !ok || class(c.Kind) != class(it.Kind) {
			continue
		}
		switch {
		case it.Kind == "handoff":
			return i
		case it.Key != "":
			if c.Key != "" && NormKey(c.Key) == NormKey(it.Key) {
				return i
			}
		case c.Key == "" && c.Value == it.Value:
			return i
		}
	}
	return -1
}

func (d *doc) insertAt(i int, ls ...string) {
	d.lines = append(d.lines[:i], append(ls, d.lines[i:]...)...)
}

// add puts line under the section for kind, after that section's last non-blank line.
func (d *doc) add(kind, line string) {
	h := "## " + heading(kind)
	start := -1
	for i, l := range d.lines {
		if strings.EqualFold(strings.TrimSpace(l), h) {
			start = i
			break
		}
	}
	if start < 0 {
		if n := len(d.lines); n > 0 && strings.TrimSpace(d.lines[n-1]) != "" {
			d.lines = append(d.lines, "")
		}
		d.lines = append(d.lines, h, line)
		return
	}
	last := start
	for i := start + 1; i < len(d.lines) && !strings.HasPrefix(d.lines[i], "## "); i++ {
		if strings.TrimSpace(d.lines[i]) != "" {
			last = i
		}
	}
	d.insertAt(last+1, line)
}

func union(a, b []string) []string {
	out := append([]string{}, a...)
	for _, t := range b {
		if !contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// Merge applies items to doc text and returns the new text. today is YYYY-MM-DD.
// Items must already be clean (see Update). An unchanged merge returns doc byte for byte.
func Merge(text string, items []Item, today string) (string, Result) {
	var res Result
	d := &doc{lines: strings.Split(text, "\n")}
	final := d.lines[len(d.lines)-1] == ""
	if final {
		d.lines = d.lines[:len(d.lines)-1]
	}
	changed := false
	for _, it := range items {
		if it.Kind == "handoff" {
			it.Key = ""
		}
		if p, ok := ParseItem(Format(it)); ok { // compare in the form the file stores ("see #42" reads back as "see" #42)
			it.Value, it.Tags = p.Value, p.Tags
		}
		i := d.find(it)
		if i < 0 {
			it.Since = today
			d.add(it.Kind, Format(it))
			res.Added = append(res.Added, it)
			changed = true
			continue
		}
		cur, _ := ParseItem(d.lines[i])
		if cur.Value == it.Value { // same value: keep first-seen since, union tags
			if tags := union(cur.Tags, it.Tags); len(tags) != len(cur.Tags) {
				cur.Tags = tags
				d.lines[i] = Format(cur)
				changed = true
			}
			res.Unchanged = append(res.Unchanged, cur)
			continue
		}
		if cur.Since != "" && today < cur.Since {
			res.Ignored = append(res.Ignored, fmt.Sprintf("%q: saved value is newer (%s)", it.Key, cur.Since))
			continue
		}
		old := cur
		cur.Value, cur.Since = it.Value, today
		if len(it.Tags) > 0 {
			cur.Tags = it.Tags
		}
		if it.Kind != "handoff" {
			since := old.Since
			if since == "" {
				since = today
			}
			d.insertAt(i+1, fmt.Sprintf("  - was: %s (%s to %s)", old.Value, since, today))
		}
		d.lines[i] = Format(cur)
		res.Replaced = append(res.Replaced, Replaced{Item: cur, Old: old.Value})
		changed = true
	}
	if !changed {
		return text, res
	}
	out := strings.Join(d.lines, "\n")
	if final || text == "" {
		out += "\n"
	}
	return out, res
}

// retire turns the current line for key into a retired history line.
func retire(text, key, today string) (string, Item, bool) {
	d := &doc{lines: strings.Split(text, "\n")}
	for i, l := range d.lines {
		it, ok := ParseItem(l)
		if !ok || it.Kind == "handoff" || it.Key == "" || NormKey(it.Key) != NormKey(key) {
			continue
		}
		since := it.Since
		if since == "" {
			since = today
		}
		was := fmt.Sprintf("  - was: %s (%s to %s, retired)", it.Value, since, today)
		if i > 0 && strings.TrimSpace(d.lines[i-1]) != "" { // keep the previous item from adopting it as history
			d.lines[i] = ""
			d.insertAt(i+1, was)
		} else {
			d.lines[i] = was
		}
		return strings.Join(d.lines, "\n"), it, true
	}
	return text, Item{}, false
}

// Current returns the live items (no history) of the project file, then user.md.
func Current(project string) ([]Item, error) {
	var out []Item
	for _, get := range []func() (string, error){func() (string, error) { return File(project) }, UserFile} {
		path, err := get()
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, l := range strings.Split(string(data), "\n") {
			if it, ok := ParseItem(l); ok {
				out = append(out, it)
			}
		}
	}
	return out, nil
}

// Dir is the memory folder: $XDG_DATA_HOME/recallmem/memory, else ~/.local/share/recallmem/memory.
func Dir() (string, error) {
	return config.UserDir("XDG_DATA_HOME", filepath.Join(".local", "share"), "recallmem", "memory")
}

// FileName makes a project name safe as a file name on every platform; inject also names per-project state files with it.
func FileName(project string) string {
	return strings.NewReplacer("/", "_", `\`, "_", ":", "_", "*", "_", "?", "_", `"`, "_", "<", "_", ">", "_", "|", "_").Replace(project) + ".md"
}

// File is the memory file of a project: Dir()/projects/<project>.md, so no project name
// can collide with user.md. A file from the old layout (Dir()/<project>.md) is moved once.
func File(project string) (string, error) {
	if strings.TrimSpace(project) == "" {
		return "", fmt.Errorf("%w: empty project", ErrInvalid)
	}
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "projects", FileName(project))
	if old := filepath.Join(dir, FileName(project)); project != "user" && !fileExists(path) && fileExists(old) {
		if os.MkdirAll(filepath.Dir(path), 0o700) == nil {
			os.Rename(old, path) // best effort; on failure the project starts a fresh file
		}
	}
	return path, nil
}

// UserFile holds the user items, shared by all projects; it is never synced to engram.
func UserFile() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "user.md"), nil
}

func newDoc(title, project string, sections ...string) string {
	s := "---\ntitle: " + title + "\ntype: recallmem-memory\nproject: " + project + "\n---\n\n" + comment + "\n"
	for _, h := range sections {
		s += "\n## " + h + "\n"
	}
	return s
}

// Clean strips <private> spans, masks secrets (the user's own email and phone stay readable),
// and checks the grammar. rules lists the redaction rules that fired.
func Clean(it Item) (out Item, rules []string, err error) {
	out = it
	var hits []string
	for _, p := range []*string{&out.Key, &out.Value} {
		*p = strings.TrimSpace(transcripts.PrivateRe.ReplaceAllString(*p, ""))
		var h []string
		*p, h = redact.RedactSecrets(*p)
		hits = append(hits, h...)
	}
	if contains(hits, "pem-partial") {
		return out, hits, fmt.Errorf("%w: unterminated private key", ErrInvalid)
	}
	switch {
	case it.Key != "" && out.Key == "":
		return out, hits, fmt.Errorf("%w: key is empty after removing <private> text", ErrInvalid)
	case out.Kind != "fact" && out.Kind != "decision" && out.Kind != "user" && out.Kind != "handoff":
		return out, hits, fmt.Errorf("%w: unknown kind %q", ErrInvalid, out.Kind)
	case out.Value == "" || len(out.Value) > maxValue:
		return out, hits, fmt.Errorf("%w: value must be 1-%d bytes", ErrInvalid, maxValue)
	case strings.ContainsAny(out.Value, "\r\n"):
		return out, hits, fmt.Errorf("%w: value must be one line", ErrInvalid)
	case out.Key != "" && (out.Kind == "handoff" || !validKey(out.Key)):
		return out, hits, fmt.Errorf("%w: key must be 1-%d characters without : # ( or a newline", ErrInvalid, maxKey)
	}
	for _, t := range out.Tags {
		if !tagOK.MatchString(t) {
			return out, hits, fmt.Errorf("%w: bad tag %q", ErrInvalid, t)
		}
	}
	return out, hits, nil
}

// lock takes a small lock file next to path; a lock older than 10 minutes is taken over.
// shortcut: two processes can both take over a stale lock at once (rare, needs a >10 min stale lock), use O_EXCL rename if it ever bites.
func lock(path string) (func(), error) {
	lp := path + ".lock"
	deadline := time.Now().Add(10 * time.Second)
	for {
		if err := os.MkdirAll(filepath.Dir(lp), 0o700); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(lp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintf(f, "%d\n", os.Getpid())
			f.Close()
			return func() { os.Remove(lp) }, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		if fi, serr := os.Stat(lp); serr == nil && time.Since(fi.ModTime()) > 10*time.Minute {
			os.Remove(lp)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("memory file is locked: %s", lp)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// edit runs fn on the file's current text under the lock and writes the result atomically.
func edit(path string, fresh string, fn func(text string) (string, error)) error {
	unlock, err := lock(path)
	if err != nil {
		return err
	}
	defer unlock()
	data, err := os.ReadFile(path)
	text := string(data)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		text = fresh
	case err != nil:
		return err
	}
	out, err := fn(text)
	if err != nil || (out == text && fileExists(path)) {
		return err
	}
	return config.WriteFileAtomic(path, []byte(out), 0o600)
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

var now = time.Now

// Update merges items into the project file (user items into user.md) under a lock,
// re-reading the file first so hand edits win. Every item is cleaned first; one bad
// item (ErrInvalid) rejects the whole call and writes nothing.
func Update(project string, items []Item) (Result, error) {
	var res Result
	clean := map[bool][]Item{}
	for _, it := range items {
		c, rules, err := Clean(it)
		res.Redacted = append(res.Redacted, rules...)
		if err != nil {
			return res, err
		}
		clean[c.Kind == "user"] = append(clean[c.Kind == "user"], c)
	}
	today := now().Format("2006-01-02")
	for isUser, its := range clean {
		path, err := File(project)
		fresh := newDoc("Project memory: "+project, project, "Facts", "Decisions", "Handoff")
		if isUser {
			path, err = UserFile()
			fresh = newDoc("User memory", "user", "User")
		}
		if err != nil {
			return res, err
		}
		err = edit(path, fresh, func(text string) (string, error) {
			out, r := Merge(text, its, today)
			res.Added, res.Replaced = append(res.Added, r.Added...), append(res.Replaced, r.Replaced...)
			res.Unchanged, res.Ignored = append(res.Unchanged, r.Unchanged...), append(res.Ignored, r.Ignored...)
			return out, nil
		})
		if err != nil {
			return res, err
		}
	}
	return res, nil
}

// Forget retires the current item with key (project file first, then user.md): its line becomes
// a "was: ... retired" history line. An unknown key returns an error and changes nothing.
func Forget(project, key string) (Item, error) {
	today := now().Format("2006-01-02")
	var gone Item
	for _, get := range []func() (string, error){func() (string, error) { return File(project) }, UserFile} {
		path, err := get()
		if err != nil {
			return gone, err
		}
		if !fileExists(path) {
			continue
		}
		found := false
		err = edit(path, "", func(text string) (string, error) {
			out, it, ok := retire(text, key, today)
			gone, found = it, ok
			return out, nil
		})
		if err != nil || found {
			return gone, err
		}
	}
	return gone, fmt.Errorf("no current item with key %q", key)
}

// Sync upserts the project file to engram (best effort; the caller treats an error as a warning).
// It registers RecallMem's own memory session and always ends it. user.md is never synced.
func Sync(eng store.Store, project, cwd string) error {
	path, err := File(project)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	eff, _, err := eng.RegisterSession("recallmem-memory-"+project, project, cwd)
	if err != nil {
		return err
	}
	defer eng.EndSession(eff)
	return eng.SaveMemory(eff, project, string(data))
}
