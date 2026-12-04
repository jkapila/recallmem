package main

import (
	"flag"
	"fmt"
	"io"
	"time"
)

// cmdInject prints engram's compact context for the session's project to
// stdout. If engram is down or has nothing, it prints nothing.
func cmdInject(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("inject", flag.ContinueOnError)
	fs.SetOutput(stderr)
	agent := fs.String("agent", "", "claude or codex")
	if fs.Parse(args) != nil {
		return 0
	}
	if err := validAgent(*agent); err != nil {
		fmt.Fprintln(stderr, "recallmem inject:", err)
		return 0
	}
	h, err := readHook(stdin)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem inject:", err)
		return 0
	}
	eng := newEngram(3 * time.Second)
	project, err := eng.projectFor(h.CWD)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem inject:", err)
		return 0
	}
	ctx, err := eng.contextFor(project)
	if err != nil {
		fmt.Fprintln(stderr, "recallmem inject:", err)
		return 0
	}
	if ctx != "" {
		fmt.Fprint(stdout, ctx)
	}
	return 0
}
