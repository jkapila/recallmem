// Package textcut shortens strings.
package textcut

import (
	"unicode/utf8"
)

func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// TruncateBytes cuts s to at most n bytes without splitting a UTF-8 character.
func TruncateBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
