package cli

import (
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jkapila/recallmem/internal/brief"
	"github.com/jkapila/recallmem/internal/inject"
	"github.com/jkapila/recallmem/internal/redact"
	"github.com/jkapila/recallmem/internal/store"
)

// cmdRedactCheck runs the redactor over the brief seed input for a project, or over
// a file, and prints what it would mask. For each match it prints the rule and 20
// characters of context on each side, with the match shown as <rule>. The matched
// value is never printed. It makes GET requests to engram and writes nothing.
var markerRe = regexp.MustCompile(`\[REDACTED:([^\]]+)\]`)

func cmdRedactCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("redact-check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cwd := fs.String("cwd", "", "directory whose project's seed input to check (default: current directory)")
	file := fs.String("file", "", "check this file instead of the seed input")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	var text, source string
	if *file != "" {
		data, err := os.ReadFile(*file)
		if err != nil {
			fmt.Fprintln(stderr, "recallmem redact-check:", err)
			return 1
		}
		text, source = string(data), "file "+*file
	} else {
		if *cwd == "" {
			wd, err := os.Getwd()
			if err != nil {
				fmt.Fprintln(stderr, "recallmem redact-check:", err)
				return 1
			}
			*cwd = wd
		}
		eng := store.NewEngram(10 * time.Second)
		project, err := eng.ProjectFor(*cwd)
		if err != nil {
			fmt.Fprintln(stderr, "recallmem redact-check:", err)
			return 1
		}
		cfg := inject.LoadConfigOrDefault(stderr, "recallmem redact-check")
		if text, err = brief.SeedInput(eng, project, cfg, cfg.BriefSeedCount, false, io.Discard); err != nil {
			fmt.Fprintln(stderr, "recallmem redact-check:", err)
			return 1
		}
		source = "brief seed input for " + project
	}

	// Input that already holds a marker is lowercased first, so the markers counted below are only ours.
	masked, hits := redact.Redact(strings.ReplaceAll(text, "[REDACTED:", "[redacted:"))
	fmt.Fprintf(stdout, "source: %s (%d bytes)\n", source, len(text))
	if len(hits) == 0 {
		fmt.Fprintln(stdout, "hits: none, nothing would be masked")
		return 0
	}
	fmt.Fprintf(stdout, "hits: %d\nper rule: %s\n", len(hits), redact.HitSummary(hits))
	// Context comes from the masked output, so a neighbouring hit appears only as its marker.
	marks := markerRe.FindAllStringSubmatchIndex(masked, -1)
	if len(marks) != len(hits) {
		fmt.Fprintf(stdout, "warning: %d markers for %d hits; context may be incomplete\n", len(marks), len(hits))
	}
	flat := strings.NewReplacer("\r", " ", "\n", " ", "\t", " ")
	for i, m := range marks {
		before, after := redact.Around(masked, m[0], m[1])
		before = markerRe.ReplaceAllString(before, "<$1>")
		after = markerRe.ReplaceAllString(after, "<$1>")
		fmt.Fprintf(stdout, "%4d. %s: %s<%s>%s\n", i+1, masked[m[2]:m[3]], flat.Replace(before), masked[m[2]:m[3]], flat.Replace(after))
	}
	return 0
}
