package work

import (
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// The cases of Java DescriptionExcerptTest.
func TestExcerpt(t *testing.T) {
	for _, blank := range []string{"", "  \n\t\n", "| column | meaning |\n|--------|---------|\n| id     | the row |\n", "# Title\n\n```\ncode\n```\n## Another\n"} {
		if got := Excerpt(blank); got != nil {
			t.Errorf("%q: %q", blank, *got)
		}
	}
	for in, want := range map[string]string{
		"## Root cause\n\nThe listing answers no description,\nso a card shows only the title.\n\n## Fix\nAnswer an excerpt.\n":                             "The listing answers no description, so a card shows only the title.",
		"```\nGET /invoices/export\n\nlooks like prose, is not\n```\nThe export is slow.\n":                                                                 "The export is slow.",
		"~~~java\nint x = 1;\n~~~\n\nAfter the tildes.\n":                                                                                                   "After the tildes.",
		"---\n***\n___\n\n> The accountants\n> asked for it twice.\n":                                                                                       "The accountants asked for it twice.",
		"## What\n- a **CSV export** of a date range\n1. a *PDF export* of one invoice\n":                                                                   "a CSV export of a date range a PDF export of one invoice",
		"See ![diagram](flow.png)[the guide](https://example.org/guide): run `qits work list` and keep snake_case_name as it is, in **bold** and _italic_.": "See the guide: run qits work list and keep snake_case_name as it is, in bold and italic.",
		"a `*star*` stays in code and 2 * 3 stays in prose":                                                                                                 "a *star* stays in code and 2 * 3 stays in prose",
		"a **`DROPPED` status** (the impetus) and one more step, **`tags.sweep`**. It is **`ng test --watch=false`, truncated**.":                           "a DROPPED status (the impetus) and one more step, tags.sweep. It is ng test --watch=false, truncated.",
		"keep `**bold**` and `__init__` inside code":                                                                                                        "keep **bold** and __init__ inside code",
		"First para\n\n```\nnot reached\n```":                                                                                                               "First para",
	} {
		got := Excerpt(in)
		if got == nil || *got != want {
			t.Errorf("%q:\n got %v\nwant %q", in, got, want)
		}
	}
	sentence := "Accounting copies every invoice into their tool by hand. "
	got := *Excerpt(strings.Repeat(sentence, 10))
	kept := strings.TrimSuffix(got, "…")
	if !strings.HasSuffix(got, "…") || len(kept) > excerptLimit || !strings.HasPrefix(strings.Repeat(sentence, 10), kept) ||
		strings.Repeat(sentence, 10)[len(kept)] != ' ' {
		t.Fatalf("cut: %q", got)
	}
	fits := strings.Repeat("x", excerptLimit)
	if got := *Excerpt(fits); got != fits {
		t.Fatalf("fits: %q", got)
	}
	if got := *Excerpt(strings.Repeat("y", excerptLimit+5)); got != strings.Repeat("y", excerptLimit)+"…" {
		t.Fatalf("no space: %q", got)
	}
}

func TestBlockOf(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	long, short := now.Add(-2*time.Minute), now.Add(-time.Second)
	reason, on := "held", "ci"
	cases := []struct {
		e      store.Entity
		source string
	}{
		{store.Entity{}, ""},
		{store.Entity{Blocked: true, BlockedReason: &reason}, "EXPLICIT"},
		{store.Entity{AgentWaitingSince: &long}, "AGENT_WAITING"},
		{store.Entity{AgentWaitingSince: &short}, ""},
		{store.Entity{AgentWaitingSince: &long, AgentWaitingOn: &on}, ""},
		{store.Entity{Blocked: true, AgentWaitingSince: &long}, "BOTH"},
	}
	for i, c := range cases {
		b := blockOf(c.e, now)
		if deref(b.source) != c.source || b.blocked != (c.source != "") {
			t.Errorf("%d: %+v", i, b)
		}
	}
	if b := blockOf(cases[2].e, now); deref(b.reason) != AgentWaitingReason {
		t.Fatalf("reason: %v", b.reason)
	}
}

func TestSlugs(t *testing.T) {
	long := strings.Repeat("ab-", 30)
	if s := slugify(long, "0190ABCDEF", "EPIC"); len(s) > maxSlugLength || strings.HasSuffix(s, "-") {
		t.Fatalf("long: %q", s)
	}
	if s := slugify("¿?", "0190ABCDEF", "TICKET"); s != "ticket-0190abcd" {
		t.Fatalf("empty: %q", s)
	}
	base := strings.Repeat("x", maxSlugLength)
	if s := uniqueSlug(base, []string{base}); s != strings.Repeat("x", maxSlugLength-2)+"-2" {
		t.Fatalf("unique: %q", s)
	}
}
