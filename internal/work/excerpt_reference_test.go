package work

// The excerpt as it was computed before qits-5108, kept verbatim (renamed) so
// that TestExcerptMatchesReference can hold the faster one to the same output.

import (
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf16"

	"qits.wohlben.eu/qits-projects-goservice/internal/wording"
)

// leadRef is lead before qits-5108.
func leadRef(d *string) string {
	if d == nil {
		return ""
	}
	rs := []rune(*d)
	if len(rs) > 2000 {
		rs = rs[:2000]
	}
	return string(rs)
}

// The excerpt of a list row (Java DescriptionExcerpt): the description's
// first proseRef paragraph as plain text, at most 240 characters.

const excerptLimitRef = 240

var (
	excerptFenceRef    = regexp.MustCompile("^(`{3,}|~{3,})")
	excerptHeadingRef  = regexp.MustCompile(`^#{1,6}([ \t\n\x0B\f\r]|$)`)
	excerptListItemRef = regexp.MustCompile(`^(?:[-*+]|[0-9]+[.)])[ \t\x0B\f]+(.*)$`)
	excerptImageRef    = regexp.MustCompile(`!\[[^\]]*]\([^)]*\)`)
	excerptLinkRef     = regexp.MustCompile(`\[([^\]]*)]\([^)]*\)`)
	excerptSpaceRef    = regexp.MustCompile(`[ \t\n\x0B\f\r]+`)
	lineBreakRef       = regexp.MustCompile("\r\n|[\n\x0B\f\r\u0085  ]")
)

// excerptRef is the excerpt of markdown; nil when it holds no proseRef.
func excerptRef(markdown string) *string {
	if strings.TrimFunc(markdown, wording.IsJavaSpace) == "" {
		return nil
	}
	text := strings.TrimFunc(excerptSpaceRef.ReplaceAllString(inlineRef(firstParagraphRef(markdown)), " "), wording.IsJavaSpace)
	if text == "" {
		return nil
	}
	out := cutRef(text)
	return &out
}

func firstParagraphRef(markdown string) string {
	var para []string
	fence := ""
	for _, raw := range lineBreakRef.Split(markdown, -1) {
		line := strings.TrimFunc(raw, wording.IsJavaSpace)
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if m := excerptFenceRef.FindStringSubmatch(line); m != nil {
			if len(para) > 0 {
				break
			}
			fence = m[1]
			continue
		}
		for strings.HasPrefix(line, ">") {
			line = strings.TrimFunc(line[1:], wording.IsJavaSpace)
		}
		if line == "" || excerptHeadingRef.MatchString(line) || strings.HasPrefix(line, "|") || isRuleRef(line) {
			if len(para) > 0 {
				break
			}
			continue
		}
		if m := excerptListItemRef.FindStringSubmatch(line); m != nil {
			para = append(para, m[1])
		} else {
			para = append(para, line)
		}
	}
	return strings.Join(para, " ")
}

// isRuleRef: three or more of one of - * _, with only whitespace between.
func isRuleRef(line string) bool {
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

// inlineRef strips the inlineRef Markdown, keeping code spans' text untouched.
// Code spans are parked behind U+E000<n>U+E001 while the proseRef rules run, as
// in Java. Java trusts that no body holds those private-use characters; a
// body that does would make Java fail on a span that does not exist. Here
// they are removed from the input first, so every placeholder is our own.
func inlineRef(text string) string {
	rs := []rune(strings.Map(func(r rune) rune {
		if r == parkOpenRef || r == parkCloseRef {
			return -1
		}
		return r
	}, text))
	var spans []string
	var parked strings.Builder
	at := 0
	for i := 0; i < len(rs); {
		start, end, content, ok := codeSpanAtRef(rs, i)
		if !ok {
			i++
			continue
		}
		parked.WriteString(string(rs[at:start]))
		parked.WriteRune(parkOpenRef)
		parked.WriteString(strconv.Itoa(len(spans)))
		parked.WriteRune(parkCloseRef)
		spans = append(spans, content)
		at, i = end, end
	}
	parked.WriteString(string(rs[at:]))
	p := proseRef(parked.String())
	return parkedSpanRef.ReplaceAllStringFunc(p, func(m string) string {
		idx, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(m, string(parkOpenRef)), string(parkCloseRef)))
		if err != nil || idx < 0 || idx >= len(spans) {
			return m // not one of ours: left as it is
		}
		return spans[idx]
	})
}

// The placeholder's bounds (Java PARK_OPEN, PARK_CLOSE).
const (
	parkOpenRef  = ''
	parkCloseRef = ''
)

var parkedSpanRef = regexp.MustCompile(string(parkOpenRef) + "([0-9]+)" + string(parkCloseRef))

// codeSpanAtRef is Java's (`+)(.+?)\1 tried at i: the span's bounds and text.
func codeSpanAtRef(rs []rune, i int) (start, end int, content string, ok bool) {
	if rs[i] != '`' {
		return 0, 0, "", false
	}
	run := 0
	for i+run < len(rs) && rs[i+run] == '`' {
		run++
	}
	for n := run; n >= 1; n-- {
		for j := i + n + 1; j+n <= len(rs); j++ {
			if allTicksRef(rs[j : j+n]) {
				return i, j + n, string(rs[i+n : j]), true
			}
		}
	}
	return 0, 0, "", false
}

func allTicksRef(rs []rune) bool {
	for _, r := range rs {
		if r != '`' {
			return false
		}
	}
	return true
}

func proseRef(text string) string {
	linked := excerptLinkRef.ReplaceAllString(excerptImageRef.ReplaceAllString(text, ""), "$1")
	return emphasisCloseRef(emphasisOpenRef(linked))
}

func isMarkerRef(r rune) bool { return r == '*' || r == '_' }

func isWordRef(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || unicode.Is(unicode.Pc, r)
}

// markerRunRef is the length of the run of rs[i] at i, at most 3.
func markerRunRef(rs []rune, i int) int {
	n := 0
	for i+n < len(rs) && n < 3 && rs[i+n] == rs[i] {
		n++
	}
	return n
}

// emphasisOpenRef drops an emphasis marker no word precedes and proseRef follows.
func emphasisOpenRef(text string) string {
	rs := []rune(text)
	var out []rune
	for i := 0; i < len(rs); {
		r := rs[i]
		if isMarkerRef(r) && (i == 0 || (!isWordRef(rs[i-1]) && !isMarkerRef(rs[i-1]))) {
			n := markerRunRef(rs, i)
			if i+n < len(rs) && !unicode.IsSpace(rs[i+n]) && !isMarkerRef(rs[i+n]) {
				i += n
				continue
			}
		}
		out = append(out, r)
		i++
	}
	return string(out)
}

// emphasisCloseRef drops an emphasis marker proseRef precedes and no word follows.
func emphasisCloseRef(text string) string {
	rs := []rune(text)
	var out []rune
	for i := 0; i < len(rs); {
		r := rs[i]
		if isMarkerRef(r) && i > 0 && !unicode.IsSpace(rs[i-1]) && !isMarkerRef(rs[i-1]) {
			n := markerRunRef(rs, i)
			if i+n == len(rs) || (!isWordRef(rs[i+n]) && !isMarkerRef(rs[i+n])) {
				i += n
				continue
			}
		}
		out = append(out, r)
		i++
	}
	return string(out)
}

// cutRef shortens text to the last space at or before 240 UTF-16 units and
// adds an ellipsis.
func cutRef(text string) string {
	u := utf16.Encode([]rune(text))
	if len(u) <= excerptLimitRef {
		return text
	}
	end := -1
	for i := excerptLimitRef; i >= 0; i-- {
		if i < len(u) && u[i] == ' ' {
			end = i
			break
		}
	}
	if end <= 0 {
		end = excerptLimitRef
		if utf16.IsSurrogate(rune(u[excerptLimitRef-1])) && u[excerptLimitRef-1] < 0xDC00 {
			end = excerptLimitRef - 1
		}
	}
	return strings.TrimRightFunc(string(utf16.Decode(u[:end])), wording.IsJavaSpace) + "…"
}

// excerptPieces are what the generated descriptions are made of: markdown,
// every line break the excerpt knows, characters beyond ASCII and the BMP,
// the placeholder's own characters and bytes that are no UTF-8.
var excerptPieces = []string{
	"word", "prose", "and", "x", "42", " ", "  ", "\t", "\n", "\n\n", "\r\n", "\r", "\x0B", "\f", "\u0085", "\u2028", "\u2029", "\u00a0",
	"*", "**", "***", "_", "__", "*em*", "**strong**", "_a_", "snake_case", "a*b", " * ", "`", "``", "`code`", "``a`b``", "```\n", "~~~\n", "````",
	"[link](http://x.test)", "![img](a.png)", "[a]", "](", "(", ")", "[", "]", "!",
	"# ", "## Heading\n", "#nope", "> ", ">> quote", "- ", "* ", "+ ", "1. ", "2) ", "12.", "|", "| a | b |\n", "---\n", "***\n", "_ _ _\n", "- - -",
	"é", "ü", "日本語", "😀", "🧪🧪", "e\u0301", "\u0301", "‿", "١٢", "\uE000", "\uE001", "\uE0000\uE001", "\uE0007\uE001", "\xff", "\xe2\x82", "\xc3",
}

func generatedDescriptions(n int) []string {
	rng := rand.New(rand.NewPCG(5108, 1))
	out := make([]string, 0, n)
	for len(out) < n {
		var b strings.Builder
		pieces := 1 + rng.IntN(60)
		if rng.IntN(10) == 0 {
			pieces = 300 + rng.IntN(900) // past 240 units and past the 2000-character lead
		}
		for range pieces {
			b.WriteString(excerptPieces[rng.IntN(len(excerptPieces))])
		}
		out = append(out, b.String())
	}
	return out
}

// The excerpt and the lead answer what they answered before qits-5108, on
// fixed cases and on generated markdown.
func TestExcerptMatchesReference(t *testing.T) {
	fixed := []string{
		"", " ", "word", strings.Repeat("a", 240), strings.Repeat("a", 241), strings.Repeat("a ", 121), strings.Repeat("😀", 120), strings.Repeat("😀", 121),
		"x" + strings.Repeat("😀", 120), strings.Repeat("é", 2001), strings.Repeat("日本", 1500) + " tail", strings.Repeat("word ", 60) + "\xff",
		"## Context\n\nThe *service* answers `a b` and [a link](http://x) ![pic](p.png) **bold** _it_.\n\n## Plan\n- one\n",
		"```go\nfunc main() {}\n```\nAfter the fence.", "> quoted\n> more\n\nnext", "| table |\n\nprose", "1. first\n2) second\n",
		"`unclosed and ``double`` and ` lone", "``", "`", "a`b", "\uE000\uE001`x`", "trailing **", "** leading", "mid_word_snake",
	}
	all := append(fixed, generatedDescriptions(20000)...)
	for _, d := range all {
		d := d
		if got, want := lead(&d), leadRef(&d); got != want {
			t.Fatalf("lead(%q) = %q, was %q", d, got, want)
		}
		for _, in := range []string{d, leadRef(&d)} {
			got, want := Excerpt(in), excerptRef(in)
			if (got == nil) != (want == nil) || got != nil && *got != *want {
				t.Fatalf("Excerpt(%q) = %s, was %s", in, show(got), show(want))
			}
		}
		if got, want := cut(d), cutRef(d); got != want {
			t.Fatalf("cut(%q) = %q, was %q", d, got, want)
		}
		if v := validUTF8(d); emphasisOpen(v) != emphasisOpenRef(v) || emphasisClose(v) != emphasisCloseRef(v) {
			t.Fatalf("emphasis of %q differs", v)
		}
		if got, want := collapseSpace(d), excerptSpaceRef.ReplaceAllString(d, " "); got != want {
			t.Fatalf("collapseSpace(%q) = %q, was %q", d, got, want)
		}
	}
	if lead(nil) != "" {
		t.Fatal("lead(nil)")
	}
}

func FuzzExcerptMatchesReference(f *testing.F) {
	for _, d := range generatedDescriptions(200) {
		f.Add(d)
	}
	f.Fuzz(func(t *testing.T, d string) {
		got, want := Excerpt(lead(&d)), excerptRef(leadRef(&d))
		if (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Fatalf("Excerpt(%q) = %s, was %s", d, show(got), show(want))
		}
	})
}

func show(s *string) string {
	if s == nil {
		return "nil"
	}
	return strconv.Quote(*s)
}

// The excerpt of a description costs a few small allocations, not copies of
// it as runes.
func BenchmarkExcerpt(b *testing.B) {
	d := "## Context\n\n" + strings.Repeat("The service answers a long paragraph of prose so that the excerpt has words in it. ", 8) +
		"\n\n## Plan\n\n" + strings.Repeat("- a bullet that explains one step of the plan in some detail\n", 30)
	for _, c := range []struct {
		name string
		f    func(*string) *string
	}{{"now", func(d *string) *string { return Excerpt(lead(d)) }}, {"before", func(d *string) *string { return excerptRef(leadRef(d)) }}} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				c.f(&d)
			}
		})
	}
}
