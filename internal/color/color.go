// Package color holds the ANSI codes RecallMem uses and the rule for when to emit them.
package color

import (
	"io"
	"os"
)

const (
	Reset   = "\x1b[0m"
	Bold    = "\x1b[1m"
	Dim     = "\x1b[2m"
	Red     = "\x1b[31m"
	Green   = "\x1b[32m"
	Yellow  = "\x1b[33m"
	Magenta = "\x1b[35m"
)

// Paint wraps text in code when on is set. Pad text before painting so columns align.
func Paint(on bool, code, text string) string {
	if !on || text == "" {
		return text
	}
	return code + text + Reset
}

// Enabled reports whether CLI output to w may carry colour: a terminal, NO_COLOR empty,
// TERM not "dumb". Pipes, buffers and agents get plain text.
func Enabled(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
