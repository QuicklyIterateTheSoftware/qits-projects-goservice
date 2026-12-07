package wording

import (
	"strings"
	"testing"
)

func TestIsJavaSpace(t *testing.T) {
	for _, r := range []rune{' ', '\t', '\n', '\u000b', '\f', '\r', '\u001c', ' ', ' ', ' ', ' ', ' ', ' ', ' ', '　'} {
		if !IsJavaSpace(r) {
			t.Errorf("%U is Java whitespace", r)
		}
	}
	for _, r := range []rune{'x', ' ', ' ', ' ', '​'} {
		if IsJavaSpace(r) {
			t.Errorf("%U is not Java whitespace", r)
		}
	}
}

func TestStripAndBlank(t *testing.T) {
	if got := Strip("  a b \t"); got != "a b" {
		t.Fatalf("%q", got)
	}
	blank, word := "　 ", " x"
	if !Blank(nil) || !Blank(&blank) || Blank(&word) {
		t.Fatal("blank is nil or only whitespace")
	}
}

func TestTrim(t *testing.T) {
	// Java's trim drops control characters and spaces, not other whitespace.
	if got := Trim("\x00\t a b \x1f\r\n"); got != "a b" {
		t.Fatalf("%q", got)
	}
	if got := Trim("\u00a0a\u2003"); got != "\u00a0a\u2003" {
		t.Fatalf("%q", got)
	}
}

func TestLineRefusal(t *testing.T) {
	cases := map[string]string{
		"One line.":                       "",
		"  ":                              "is blank",
		"two\nlines":                      "contains a line break; one title is one line",
		"a\rb":                            "contains a line break; one title is one line",
		"One. Two. Three":                 "has 2 '.' characters; at most one, so one title is one sentence",
		strings.Repeat("w ", 20):          "has 20 whitespace characters; fewer than 20 keeps it short",
		strings.Repeat("w ", 19) + "last": "",
	}
	for item, want := range cases {
		if got := LineRefusal(item, "title"); got != want {
			t.Errorf("%q: %q, want %q", item, got, want)
		}
	}
}
