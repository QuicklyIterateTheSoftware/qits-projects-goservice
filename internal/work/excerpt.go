package work

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"

	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
)

// The excerpt of a list row (Java DescriptionExcerpt): the description's
// first prose paragraph as plain text, at most 240 characters.

const excerptLimit = 240

var (
	excerptFence    = regexp.MustCompile("^(`{3,}|~{3,})")
	excerptHeading  = regexp.MustCompile(`^#{1,6}([ \t\n\x0B\f\r]|$)`)
	excerptListItem = regexp.MustCompile(`^(?:[-*+]|[0-9]+[.)])[ \t\x0B\f]+(.*)$`)
	excerptImage    = regexp.MustCompile(`!\[[^\]]*]\([^)]*\)`)
	excerptLink     = regexp.MustCompile(`\[([^\]]*)]\([^)]*\)`)
	excerptSpace    = regexp.MustCompile(`[ \t\n\x0B\f\r]+`)
	lineBreak       = regexp.MustCompile("\r\n|[\n\x0B\f\r\u0085  ]")
)

// Excerpt is the excerpt of markdown; nil when it holds no prose.
func Excerpt(markdown string) *string {
	if strings.TrimFunc(markdown, wording.IsJavaSpace) == "" {
		return nil
	}
	text := strings.TrimFunc(excerptSpace.ReplaceAllString(inline(firstParagraph(markdown)), " "), wording.IsJavaSpace)
	if text == "" {
		return nil
	}
	out := cut(text)
	return &out
}

func firstParagraph(markdown string) string {
	var para []string
	fence := ""
	for _, raw := range lineBreak.Split(markdown, -1) {
		line := strings.TrimFunc(raw, wording.IsJavaSpace)
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if m := excerptFence.FindStringSubmatch(line); m != nil {
			if len(para) > 0 {
				break
			}
			fence = m[1]
			continue
		}
		for strings.HasPrefix(line, ">") {
			line = strings.TrimFunc(line[1:], wording.IsJavaSpace)
		}
		if line == "" || excerptHeading.MatchString(line) || strings.HasPrefix(line, "|") || isRule(line) {
			if len(para) > 0 {
				break
			}
			continue
		}
		if m := excerptListItem.FindStringSubmatch(line); m != nil {
			para = append(para, m[1])
		} else {
			para = append(para, line)
		}
	}
	return strings.Join(para, " ")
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
func inline(text string) string {
	rs := []rune(strings.Map(func(r rune) rune {
		if r == parkOpen || r == parkClose {
			return -1
		}
		return r
	}, text))
	var spans []string
	var parked strings.Builder
	at := 0
	for i := 0; i < len(rs); {
		start, end, content, ok := codeSpanAt(rs, i)
		if !ok {
			i++
			continue
		}
		parked.WriteString(string(rs[at:start]))
		parked.WriteRune(parkOpen)
		parked.WriteString(strconv.Itoa(len(spans)))
		parked.WriteRune(parkClose)
		spans = append(spans, content)
		at, i = end, end
	}
	parked.WriteString(string(rs[at:]))
	p := prose(parked.String())
	return parkedSpan.ReplaceAllStringFunc(p, func(m string) string {
		idx, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(m, string(parkOpen)), string(parkClose)))
		if err != nil || idx < 0 || idx >= len(spans) {
			return m // not one of ours: left as it is
		}
		return spans[idx]
	})
}

// The placeholder's bounds (Java PARK_OPEN, PARK_CLOSE).
const (
	parkOpen  = ''
	parkClose = ''
)

var parkedSpan = regexp.MustCompile(string(parkOpen) + "([0-9]+)" + string(parkClose))

// codeSpanAt is Java's (`+)(.+?)\1 tried at i: the span's bounds and text.
func codeSpanAt(rs []rune, i int) (start, end int, content string, ok bool) {
	if rs[i] != '`' {
		return 0, 0, "", false
	}
	run := 0
	for i+run < len(rs) && rs[i+run] == '`' {
		run++
	}
	for n := run; n >= 1; n-- {
		for j := i + n + 1; j+n <= len(rs); j++ {
			if allTicks(rs[j : j+n]) {
				return i, j + n, string(rs[i+n : j]), true
			}
		}
	}
	return 0, 0, "", false
}

func allTicks(rs []rune) bool {
	for _, r := range rs {
		if r != '`' {
			return false
		}
	}
	return true
}

func prose(text string) string {
	linked := excerptLink.ReplaceAllString(excerptImage.ReplaceAllString(text, ""), "$1")
	return emphasisClose(emphasisOpen(linked))
}

func isMarker(r rune) bool { return r == '*' || r == '_' }

func isWord(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || unicode.Is(unicode.Pc, r)
}

// markerRun is the length of the run of rs[i] at i, at most 3.
func markerRun(rs []rune, i int) int {
	n := 0
	for i+n < len(rs) && n < 3 && rs[i+n] == rs[i] {
		n++
	}
	return n
}

// emphasisOpen drops an emphasis marker no word precedes and prose follows.
func emphasisOpen(text string) string {
	rs := []rune(text)
	var out []rune
	for i := 0; i < len(rs); {
		r := rs[i]
		if isMarker(r) && (i == 0 || (!isWord(rs[i-1]) && !isMarker(rs[i-1]))) {
			n := markerRun(rs, i)
			if i+n < len(rs) && !unicode.IsSpace(rs[i+n]) && !isMarker(rs[i+n]) {
				i += n
				continue
			}
		}
		out = append(out, r)
		i++
	}
	return string(out)
}

// emphasisClose drops an emphasis marker prose precedes and no word follows.
func emphasisClose(text string) string {
	rs := []rune(text)
	var out []rune
	for i := 0; i < len(rs); {
		r := rs[i]
		if isMarker(r) && i > 0 && !unicode.IsSpace(rs[i-1]) && !isMarker(rs[i-1]) {
			n := markerRun(rs, i)
			if i+n == len(rs) || (!isWord(rs[i+n]) && !isMarker(rs[i+n])) {
				i += n
				continue
			}
		}
		out = append(out, r)
		i++
	}
	return string(out)
}

// cut shortens text to the last space at or before 240 UTF-16 units and
// adds an ellipsis.
func cut(text string) string {
	u := utf16.Encode([]rune(text))
	if len(u) <= excerptLimit {
		return text
	}
	end := -1
	for i := excerptLimit; i >= 0; i-- {
		if i < len(u) && u[i] == ' ' {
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
	return strings.TrimRightFunc(string(utf16.Decode(u[:end])), wording.IsJavaSpace) + "…"
}
