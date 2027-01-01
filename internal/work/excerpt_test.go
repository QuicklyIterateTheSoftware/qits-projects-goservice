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
	reason, by, on := "held", "dev", "ci"
	openNeed := needRef("n1", "DONE", "Dep", "TICKET", "REPORTED", 7, "alpha")
	metNeed := needRef("n2", "REFINED", "Met", "TICKET", "REFINED", 8, "alpha")
	impNeed := needRef("n3", "DONE", "Dropped", "TICKET", "DROPPED", 9, "alpha")
	cases := []struct {
		name      string
		e         store.Entity
		needs     []need
		source    string
		sources   string
		reason    string
		blockedBy string
	}{
		{"none", store.Entity{}, nil, "", "", "", ""},
		{"explicit", store.Entity{Blocked: true, BlockedReason: &reason, BlockedBy: &by}, nil, "EXPLICIT", "EXPLICIT", "held", "dev"},
		{"agent_waiting", store.Entity{AgentWaitingSince: &long}, nil, "AGENT_WAITING", "AGENT_WAITING", AgentWaitingReason, ""},
		{"debounce", store.Entity{AgentWaitingSince: &short}, nil, "", "", "", ""},
		{"waiting_on_named", store.Entity{AgentWaitingSince: &long, AgentWaitingOn: &on}, nil, "", "", "", ""},
		{"both", store.Entity{Blocked: true, BlockedReason: &reason, BlockedBy: &by, AgentWaitingSince: &long}, nil, "BOTH", "EXPLICIT,AGENT_WAITING", "held", "dev"},
		{"unmet_open", store.Entity{Archetype: "TICKET", Status: "REPORTED"}, []need{openNeed}, "UNMET_NEEDS", "UNMET_NEEDS", "Waiting on unmet needs: alpha-7 at DONE (now REPORTED)", ""},
		{"unmet_impossible", store.Entity{Archetype: "TICKET", Status: "REFINED"}, []need{impNeed}, "UNMET_NEEDS", "UNMET_NEEDS", "Waiting on unmet needs: alpha-9 at DONE (it can no longer be met: the ticket was dropped)", ""},
		{"met_only", store.Entity{Archetype: "TICKET", Status: "REPORTED"}, []need{metNeed}, "", "", "", ""},
		{"met_and_open", store.Entity{Archetype: "TICKET", Status: "REPORTED"}, []need{metNeed, openNeed}, "UNMET_NEEDS", "UNMET_NEEDS", "Waiting on unmet needs: alpha-7 at DONE (now REPORTED)", ""},
		{"closed_done", store.Entity{Archetype: "TICKET", Status: "DONE"}, []need{openNeed}, "", "", "", ""},
		{"closed_dropped", store.Entity{Archetype: "TICKET", Status: "DROPPED"}, []need{openNeed}, "", "", "", ""},
		{"explicit_and_unmet", store.Entity{Archetype: "TICKET", Status: "REPORTED", Blocked: true, BlockedReason: &reason, BlockedBy: &by}, []need{openNeed}, "EXPLICIT", "EXPLICIT,UNMET_NEEDS", "held", "dev"},
		{"waiting_and_unmet", store.Entity{Archetype: "TICKET", Status: "IMPLEMENTING", AgentWaitingSince: &long}, []need{openNeed}, "AGENT_WAITING", "AGENT_WAITING,UNMET_NEEDS", AgentWaitingReason, ""},
		{"all_three", store.Entity{Archetype: "TICKET", Status: "IMPLEMENTING", Blocked: true, BlockedReason: &reason, BlockedBy: &by, AgentWaitingSince: &long}, []need{openNeed}, "BOTH", "EXPLICIT,AGENT_WAITING,UNMET_NEEDS", "held", "dev"},
		{"feature_unblockable", store.Entity{Archetype: "FEATURE", Status: "REPORTED", Blocked: true}, []need{openNeed}, "", "", "", ""},
		{"task_unblockable", store.Entity{Archetype: "TASK", Status: "REPORTED"}, []need{openNeed}, "", "", "", ""},
		{"issue_unblockable", store.Entity{Archetype: "ISSUE", Status: "OPEN"}, []need{openNeed}, "", "", "", ""},
	}
	for _, c := range cases {
		b := blockOf(c.e, now, c.needs)
		if deref(b.source) != c.source || b.blocked != (c.source != "") || strings.Join(b.sources, ",") != c.sources || deref(b.reason) != c.reason || deref(b.blockedBy) != c.blockedBy {
			t.Errorf("%s: got blocked=%v source=%q sources=%v reason=%q blockedBy=%q", c.name, b.blocked, deref(b.source), b.sources, deref(b.reason), deref(b.blockedBy))
		}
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
