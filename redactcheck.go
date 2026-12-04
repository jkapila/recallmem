package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// cmdRedactCheck runs the redactor over the brief seed input for a project, or over
// a file, and prints what it would mask. For each match it prints the rule and 20
// characters of context on each side, with the match shown as <rule>. The matched
// value is never printed. It makes GET requests to engram and writes nothing.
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
		eng := newEngram(10 * time.Second)
		project, err := eng.projectFor(*cwd)
		if err != nil {
			fmt.Fprintln(stderr, "recallmem redact-check:", err)
			return 1
		}
		if text, err = seedInput(eng, project); err != nil {
			fmt.Fprintln(stderr, "recallmem redact-check:", err)
			return 1
		}
		source = "brief seed input for " + project
	}

	type match struct{ rule, before, after string }
	var matches []match
	_, hits := redactNoted(text, func(rule, before, after string) {
		matches = append(matches, match{rule, before, after})
	})
	fmt.Fprintf(stdout, "source: %s (%d bytes)\n", source, len(text))
	if len(hits) == 0 {
		fmt.Fprintln(stdout, "hits: none, nothing would be masked")
		return 0
	}
	fmt.Fprintf(stdout, "hits: %d\nper rule: %s\n", len(hits), hitSummary(hits))
	flat := strings.NewReplacer("\r", " ", "\n", " ", "\t", " ")
	for i, m := range matches {
		fmt.Fprintf(stdout, "%4d. %s: %s<%s>%s\n", i+1, m.rule, flat.Replace(m.before), m.rule, flat.Replace(m.after))
	}
	return 0
}
