package work

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
)

// The excerpt of a list row (Java DescriptionExcerpt): the description's
// first prose paragraph as plain text, at most 240 characters.
//
// Every list row of a ticket or an epic pays for one, so it works on the bytes
// of the string, copies only when it changes something and leaves a regular
// expression to the lines that can match it. Its answer is the one it gave as
// rune slices; excerpt_reference_test.go holds it to that.

const excerptLimit = 240

var (
	excerptFence    = regexp.MustCompile("^(`{3,}|~{3,})")
	excerptHeading  = regexp.MustCompile(`^#{1,6}([ \t\n\x0B\f\r]|$)`)
	excerptListItem = regexp.MustCompile(`^(?:[-*+]|[0-9]+[.)])[ \t\x0B\f]+(.*)$`)
)

// Excerpt is the excerpt of markdown; nil when it holds no prose.
func Excerpt(markdown string) *string {
	if strings.TrimFunc(markdown, wording.IsJavaSpace) == "" {
		return nil
	}
	text := strings.TrimFunc(collapseSpace(inline(firstParagraph(markdown))), wording.IsJavaSpace)
	if text == "" {
		return nil
	}
	out := cut(text)
	return &out
}

func firstParagraph(markdown string) string {
	var para []string
	fence := ""
	for rest, more := markdown, true; more; {
		var raw string
		raw, rest, more = nextLine(rest)
		line := strings.TrimFunc(raw, wording.IsJavaSpace)
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if line != "" && (line[0] == '`' || line[0] == '~') {
			if m := excerptFence.FindStringSubmatch(line); m != nil {
				if len(para) > 0 {
					break
				}
				fence = m[1]
				continue
			}
		}
		for strings.HasPrefix(line, ">") {
			line = strings.TrimFunc(line[1:], wording.IsJavaSpace)
		}
		if line == "" || (line[0] == '#' && excerptHeading.MatchString(line)) || line[0] == '|' || isRule(line) {
			if len(para) > 0 {
				break
			}
			continue
		}
		if c := line[0]; c == '-' || c == '*' || c == '+' || ('0' <= c && c <= '9') {
			if m := excerptListItem.FindStringSubmatch(line); m != nil {
				para = append(para, m[1])
				continue
			}
		}
		para = append(para, line)
	}
	return strings.Join(para, " ")
}

// nextLine is the text up to the first line break of s (\r\n, or one of
// \n \v \f \r U+0085 U+2028 U+2029), and what follows it; more is false for
// the last line.
func nextLine(s string) (line, rest string, more bool) {
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case c == '\r':
			if i+1 < len(s) && s[i+1] == '\n' {
				return s[:i], s[i+2:], true
			}
			return s[:i], s[i+1:], true
		case c == '\n' || c == '\x0B' || c == '\f':
			return s[:i], s[i+1:], true
		case c < utf8.RuneSelf:
			i++
		default:
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == '\u0085' || r == '\u2028' || r == '\u2029' {
				return s[:i], s[i+size:], true
			}
			i += size
		}
	}
	return s, "", false
}

// isRule: three or more of one of - * _, with only whitespace between.
func isRule(line string) bool {
	if line == "" || !strings.ContainsRune("-*_", rune(line[0])) {
		return false
	}
	c, n := rune(line[0]), 0
	for _, r := range line[1:] {
		switch {
		case r == c:
			n++
		case strings.ContainsRune(" \t\n\x0B\f\r", r):
		default:
			return false
		}
	}
	return n >= 2
}

// inline strips the inline Markdown, keeping code spans' text untouched.
// Code spans are parked behind U+E000<n>U+E001 while the prose rules run, as
// in Java. Java trusts that no body holds those private-use characters; a
// body that does would make Java fail on a span that does not exist. Here
// they are removed from the input first, so every placeholder is our own.
// Text that is not UTF-8 is read as []rune reads it.
func inline(text string) string {
	text = validUTF8(text)
	if strings.ContainsRune(text, parkOpen) || strings.ContainsRune(text, parkClose) {
		text = strings.Map(func(r rune) rune {
			if r == parkOpen || r == parkClose {
				return -1
			}
			return r
		}, text)
	}
	i := strings.IndexByte(text, '`')
	if i < 0 {
		return prose(text)
	}
	var spans []string
	var parked strings.Builder
	parked.Grow(len(text) + 8)
	at := 0
	for i >= 0 {
		start, end, content, ok := codeSpanAt(text, i)
		if !ok {
			i++
		} else {
			parked.WriteString(text[at:start])
			parked.WriteRune(parkOpen)
			parked.WriteString(strconv.Itoa(len(spans)))
			parked.WriteRune(parkClose)
			spans = append(spans, content)
			at, i = end, end
		}
		next := strings.IndexByte(text[i:], '`')
		if next < 0 {
			break
		}
		i += next
	}
	if len(spans) == 0 {
		return prose(text)
	}
	parked.WriteString(text[at:])
	p := prose(parked.String())
	return unpark(p, spans)
}

// unpark puts the code spans back: each U+E000<n>U+E001 whose n is a span's
// index becomes its text; one that is not ours is left as it is.
func unpark(text string, spans []string) string {
	var out strings.Builder
	at, i := 0, 0
	for {
		k := strings.IndexRune(text[i:], parkOpen)
		if k < 0 {
			break
		}
		start := i + k
		digits := start + utf8.RuneLen(parkOpen)
		j := digits
		for j < len(text) && '0' <= text[j] && text[j] <= '9' {
			j++
		}
		if j == digits || !strings.HasPrefix(text[j:], string(parkClose)) {
			i = digits
			continue
		}
		end := j + utf8.RuneLen(parkClose)
		if at == 0 {
			out.Grow(len(text))
		}
		out.WriteString(text[at:start])
		if idx, err := strconv.Atoi(text[digits:j]); err == nil && idx >= 0 && idx < len(spans) {
			out.WriteString(spans[idx])
		} else {
			out.WriteString(text[start:end]) // not one of ours
		}
		at, i = end, end
	}
	if at == 0 {
		return text
	}
	out.WriteString(text[at:])
	return out.String()
}

// validUTF8 is s, or s as []rune reads it when it is not UTF-8: each byte
// that is no character becomes U+FFFD.
func validUTF8(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return string([]rune(s))
}

// The placeholder's bounds (Java PARK_OPEN, PARK_CLOSE).
const (
	parkOpen  = ''
	parkClose = ''
)

// codeSpanAt is Java's (`+)(.+?)\1 tried at byte i of s: the span's bounds
// and text. A tick is one byte, and never part of another character, so a
// run of ticks found in the bytes is the one found in the characters.
func codeSpanAt(s string, i int) (start, end int, content string, ok bool) {
	if s[i] != '`' {
		return 0, 0, "", false
	}
	run := 0
	for i+run < len(s) && s[i+run] == '`' {
		run++
	}
	for n := run; n >= 1; n-- {
		if i+n >= len(s) {
			continue
		}
		_, first := utf8.DecodeRuneInString(s[i+n:]) // the span holds at least one character
		from := i + n + first
		if from+n > len(s) {
			continue
		}
		if j := strings.Index(s[from:], ticks(n)); j >= 0 {
			return i, from + j + n, s[i+n : from+j], true
		}
	}
	return 0, 0, "", false
}

const someTicks = "````````````````"

func ticks(n int) string {
	if n <= len(someTicks) {
		return someTicks[:n]
	}
	return strings.Repeat("`", n)
}

func prose(text string) string {
	return emphasisClose(emphasisOpen(unlink(dropImages(text))))
}

// dropImages removes each image, !\[[^\]]*]\([^)]*\).
func dropImages(text string) string { return replaceBracketed(text, "![", false) }

// unlink replaces each link, \[([^\]]*)]\([^)]*\), with its text.
func unlink(text string) string { return replaceBracketed(text, "[", true) }

// replaceBracketed replaces each leftmost match of open, then anything but ]
// up to a ], then (, anything but ) and ) — with what is between open and ]
// when keep, with nothing otherwise.
func replaceBracketed(text, open string, keep bool) string {
	var out strings.Builder
	at, i := 0, 0
	for {
		k := strings.Index(text[i:], open)
		if k < 0 {
			break
		}
		start := i + k
		inner := start + len(open)
		closing := strings.IndexByte(text[inner:], ']')
		if closing < 0 {
			break // no later start has a ] after it either
		}
		c := inner + closing
		if c+1 >= len(text) || text[c+1] != '(' {
			i = start + 1
			continue
		}
		paren := strings.IndexByte(text[c+2:], ')')
		if paren < 0 {
			break // a later start reaches this ] or one further on: no ) after either
		}
		end := c + 2 + paren + 1
		if at == 0 {
			out.Grow(len(text))
		}
		out.WriteString(text[at:start])
		if keep {
			out.WriteString(text[inner:c])
		}
		at, i = end, end
	}
	if at == 0 {
		return text
	}
	out.WriteString(text[at:])
	return out.String()
}

func isMarker(r rune) bool { return r == '*' || r == '_' }

func isWord(r rune) bool {
	if r < utf8.RuneSelf {
		return 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '_'
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || unicode.Is(unicode.Pc, r)
}

// markerRun is the length of the run of s[i] at i, at most 3.
func markerRun(s string, i int) int {
	n := 0
	for i+n < len(s) && n < 3 && s[i+n] == s[i] {
		n++
	}
	return n
}

// emphasisOpen drops an emphasis marker no word precedes and prose follows.
// text is UTF-8.
func emphasisOpen(text string) string {
	return dropMarkers(text, func(i, n int) bool {
		if i > 0 {
			if before, _ := utf8.DecodeLastRuneInString(text[:i]); isWord(before) || isMarker(before) {
				return false
			}
		}
		if i+n == len(text) {
			return false
		}
		after, _ := utf8.DecodeRuneInString(text[i+n:])
		return !unicode.IsSpace(after) && !isMarker(after)
	})
}

// emphasisClose drops an emphasis marker prose precedes and no word follows.
// text is UTF-8.
func emphasisClose(text string) string {
	return dropMarkers(text, func(i, n int) bool {
		if i == 0 {
			return false
		}
		if before, _ := utf8.DecodeLastRuneInString(text[:i]); unicode.IsSpace(before) || isMarker(before) {
			return false
		}
		if i+n == len(text) {
			return true
		}
		after, _ := utf8.DecodeRuneInString(text[i+n:])
		return !isWord(after) && !isMarker(after)
	})
}

// dropMarkers is text without each run of markers drop says to drop: drop is
// asked at every marker, with the length of the run that starts there (at
// most 3); a run dropped is skipped whole, a marker kept is passed by one.
func dropMarkers(text string, drop func(i, n int) bool) string {
	i := strings.IndexAny(text, "*_")
	if i < 0 {
		return text
	}
	var out strings.Builder
	at := 0
	for i >= 0 {
		if n := markerRun(text, i); drop(i, n) {
			if at == 0 {
				out.Grow(len(text))
			}
			out.WriteString(text[at:i])
			at = i + n
			i += n
		} else {
			i++
		}
		next := strings.IndexAny(text[i:], "*_")
		if next < 0 {
			break
		}
		i += next
	}
	if at == 0 {
		return text
	}
	out.WriteString(text[at:])
	return out.String()
}

// collapseSpace is text with each run of [ \t\n\v\f\r] made one space.
func collapseSpace(text string) string {
	space := func(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\x0B' || c == '\f' || c == '\r' }
	first := -1
	for i := 0; i < len(text); i++ {
		if space(text[i]) && (text[i] != ' ' || i+1 < len(text) && space(text[i+1])) {
			first = i
			break
		}
	}
	if first < 0 {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	out.WriteString(text[:first])
	for i := first; i < len(text); {
		if !space(text[i]) {
			out.WriteByte(text[i])
			i++
			continue
		}
		out.WriteByte(' ')
		for i < len(text) && space(text[i]) {
			i++
		}
	}
	return out.String()
}

// cut shortens text to the last space at or before 240 UTF-16 units and
// adds an ellipsis. Only the first 241 units are looked at.
func cut(text string) string {
	if len(text) <= excerptLimit { // a byte is at least one unit
		return text
	}
	whole := text
	text = validUTF8(text)
	var u [excerptLimit + 1]uint16
	var at [excerptLimit + 1]int // the byte unit k starts at; -1 in a pair
	k := 0
	for i, r := range text {
		if k > excerptLimit {
			break
		}
		if r >= 0x10000 {
			hi, lo := utf16.EncodeRune(r)
			u[k], at[k] = uint16(hi), i
			if k+1 <= excerptLimit {
				u[k+1], at[k+1] = uint16(lo), -1
			}
			k += 2
		} else {
			u[k], at[k] = uint16(r), i
			k++
		}
	}
	if k <= excerptLimit {
		return whole
	}
	end := -1
	for i := excerptLimit; i >= 0; i-- {
		if u[i] == ' ' {
			end = i
			break
		}
	}
	if end <= 0 {
		end = excerptLimit
		if utf16.IsSurrogate(rune(u[excerptLimit-1])) && u[excerptLimit-1] < 0xDC00 {
			end = excerptLimit - 1
		}
	}
	return strings.TrimRightFunc(text[:at[end]], wording.IsJavaSpace) + "…"
}
