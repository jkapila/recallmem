package llm

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jkapila/recallmem/internal/config"
)

// sectionSet describes the headings an LLM reply must use: the canonical names in
// output order, the spellings that map to them, and the ones that must have text.
type sectionSet struct {
	kind     string
	canon    []string
	aliases  map[string]string // lower-cased spelling -> canonical name
	required []string
}

func newSectionSet(kind string, canon, required []string, extra map[string]string) sectionSet {
	s := sectionSet{kind: kind, canon: canon, aliases: map[string]string{}, required: required}
	for _, c := range canon {
		s.aliases[strings.ToLower(c)] = c
	}
	for k, v := range extra {
		s.aliases[k] = v
	}
	return s
}

var BriefSet = newSectionSet("brief",
	[]string{"Overall goal", "Current state", "Decisions", "Open ideas", "Pitfalls"},
	[]string{"Overall goal"},
	map[string]string{"goal": "Overall goal", "project goal": "Overall goal", "gotchas": "Pitfalls", "decision": "Decisions", "open idea": "Open ideas"})

var SummarySet = newSectionSet("summary",
	[]string{"Goal", "Investigated", "Learned", "Accomplished", "Next steps", "Relevant files"},
	[]string{"Goal", "Next steps"},
	map[string]string{"next step": "Next steps", "files": "Relevant files"})

// headingName reports the canonical section a line starts, if it is a heading. A
// heading is a markdown heading (any level), a bold line, or a plain "Name:" line
// that names a known section. Case, a trailing colon, bold marks and extra spaces
// are ignored.
func headingName(line string, set sectionSet) (string, bool) {
	t := strings.TrimSpace(line)
	if t == "" {
		return "", false
	}
	markup := strings.HasPrefix(t, "#") || strings.HasPrefix(t, "**")
	if !markup && !strings.HasSuffix(t, ":") {
		return "", false
	}
	name := strings.Trim(strings.TrimLeft(t, "#"), "*: \t")
	name = strings.ToLower(strings.Join(strings.Fields(name), " "))
	canon, ok := set.aliases[name]
	return canon, ok
}

// junkRe matches the count lines some models add at the end, such as
// "**Word count:** 249", "**Byte count: 1499**" or "Word count: 249".
var junkRe = regexp.MustCompile(`(?i)^\s*(\*\*[^*]+\*\*:?|\*\*[^*]+:\*\*|(word|byte) count:?)\s*\d+\**\s*$`)

// NormalizeSections rewrites a reply to the canonical "## Name" headings, in the
// set's order. Text before the first known heading is dropped. Unknown headings
// stay as plain text in the section above them. Optional sections with no text are
// written empty. missing lists the required sections with no text.
func NormalizeSections(reply string, set sectionSet) (string, []string) {
	bodies := map[string][]string{}
	cur := ""
	for _, line := range strings.Split(reply, "\n") {
		if name, ok := headingName(line, set); ok {
			cur = name
			continue
		}
		if cur != "" && !junkRe.MatchString(line) {
			bodies[cur] = append(bodies[cur], line)
		}
	}
	var b strings.Builder
	var missing []string
	for _, name := range set.canon {
		body := strings.TrimSpace(strings.Join(bodies[name], "\n"))
		b.WriteString("## " + name + "\n")
		if body != "" {
			b.WriteString(body + "\n")
		}
		b.WriteString("\n")
	}
	for _, name := range set.required {
		if strings.TrimSpace(strings.Join(bodies[name], "")) == "" {
			missing = append(missing, name)
		}
	}
	return strings.TrimSpace(b.String()), missing
}

// skeletonPrompt is the stricter instruction for the one retry: the exact headings to fill in.
func skeletonPrompt(set sectionSet) string {
	var b strings.Builder
	b.WriteString("Your previous reply did not use the required headings. Reply with exactly this skeleton, each heading written as shown and filled in, and nothing else:\n\n")
	for _, name := range set.canon {
		b.WriteString("## " + name + "\n(text, or empty)\n\n")
	}
	return b.String()
}

// SectionReply asks the LLM for a reply in the given sections. A reply missing a
// required section is retried once with a stricter prompt that holds the skeleton.
// If the retry fails too, nothing is returned: both raw replies are saved to the
// last-bad-reply file for kind, and the error names it.
func SectionReply(ctx context.Context, cfg config.Config, set sectionSet, system, user string, maxOut int, logw io.Writer) (string, error) {
	reply, err := ChatComplete(ctx, cfg, system, user, maxOut, logw)
	if err != nil {
		return "", err
	}
	text, missing := NormalizeSections(reply, set)
	if len(missing) == 0 {
		return text, nil
	}
	fmt.Fprintf(logw, "recallmem: %s reply lacks %s; retrying once with the skeleton\n", set.kind, strings.Join(missing, ", "))
	retry, err := ChatComplete(ctx, cfg, system+"\n\n"+skeletonPrompt(set), user, maxOut, logw)
	if err != nil {
		return "", err
	}
	text, missing = NormalizeSections(retry, set)
	if len(missing) == 0 {
		return text, nil
	}
	path, werr := saveBadReply(set.kind, reply+"\n\n----- retry -----\n\n"+retry)
	if werr != nil {
		return "", fmt.Errorf("%s reply lacks required section(s) %s; raw reply not saved: %v", set.kind, strings.Join(missing, ", "), werr)
	}
	return "", fmt.Errorf("%s reply lacks required section(s) %s; raw replies saved to %s", set.kind, strings.Join(missing, ", "), path)
}

// saveBadReply writes a raw reply that could not be used, so a person can inspect it.
func saveBadReply(kind, raw string) (string, error) {
	path, err := config.UserDir("XDG_STATE_HOME", filepath.Join(".local", "state"), "recallmem", "last-bad-reply-"+kind+".md")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(raw+"\n"), 0o600); err != nil {
		return "", err
	}
	return path, nil
}
