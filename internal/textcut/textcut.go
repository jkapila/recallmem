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

// HeadTail cuts s to about n bytes by keeping its start and its end around a marker.
// Below 2*len(marker) bytes it keeps only the start.
func HeadTail(s string, n int) string {
	const marker = "\n[...cut...]\n"
	if len(s) <= n {
		return s
	}
	if n < 2*len(marker) {
		return TruncateBytes(s, n)
	}
	keep := n - len(marker)
	head := TruncateBytes(s, keep/2)
	tail := s[len(s)-(keep-len(head)):]
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	return head + marker + tail
}
