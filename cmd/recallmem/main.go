// Command recallmem gives coding agents a memory of the project. It summarizes
// finished sessions into engram and injects the summaries at session start.
package main

import (
	"os"

	"github.com/jkapila/recallmem/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
