// Package wording holds the rules on plain text that more than one API shares,
// in Java's words and with Java's idea of whitespace.
package wording

import (
	"fmt"
	"strings"
)

// WhitespaceLimit is the whitespace a one-line statement stays under (Java
// AcceptanceCriteria.WHITESPACE_LIMIT).
const WhitespaceLimit = 20

// IsJavaSpace is Java Character.isWhitespace.
func IsJavaSpace(r rune) bool {
	switch r {
	case ' ', ' ', ' ':
		return false
	case '\t', '\n', '\u000b', '\f', '\r', '\u001c', '\u001d', '\u001e', '\u001f', ' ',
		' ', ' ', ' ', ' ', '　':
		return true
	}
	return r >= ' ' && r <= ' '
}

// Strip is Java String.strip: s without leading and trailing whitespace.
func Strip(s string) string { return strings.TrimFunc(s, IsJavaSpace) }

// Trim is Java String.trim: s without leading and trailing characters up to
// U+0020, control characters included.
func Trim(s string) string { return strings.TrimFunc(s, func(r rune) bool { return r <= ' ' }) }

// Blank is Java String.isBlank; nil is blank too.
func Blank(s *string) bool { return s == nil || Strip(*s) == "" }

// LineRefusal is why item is not one short line, with noun naming what the
// line is (Java AcceptanceCriteria.refusal); "" when it is one.
func LineRefusal(item, noun string) string {
	if Strip(item) == "" {
		return "is blank"
	}
	if strings.ContainsAny(item, "\n\r") {
		return "contains a line break; one " + noun + " is one line"
	}
	if dots := strings.Count(item, "."); dots > 1 {
		return fmt.Sprintf("has %d '.' characters; at most one, so one %s is one sentence", dots, noun)
	}
	ws := 0
	for _, r := range item {
		if IsJavaSpace(r) {
			ws++
		}
	}
	if ws >= WhitespaceLimit {
		return fmt.Sprintf("has %d whitespace characters; fewer than %d keeps it short", ws, WhitespaceLimit)
	}
	return ""
}
