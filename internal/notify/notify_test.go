package notify

import "testing"

func TestWrapNotification(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "whitespace only", in: "  \t\n  ", want: ""},
		{name: "single line", in: "(dev just commented on qits-1)", want: "<q.n>(dev just commented on qits-1)</q.n>"},
		{name: "single line trimmed", in: "  hello  ", want: "<q.n>hello</q.n>"},
		{name: "multi line", in: "Desk trigger w1\n- item 1", want: "<q.n>\nDesk trigger w1\n- item 1\n</q.n>"},
		{name: "multi line trimmed", in: "\n  line1\nline2  \n", want: "<q.n>\nline1\nline2\n</q.n>"},
		{name: "already wrapped single line", in: "<q.n>hello</q.n>", want: "<q.n>hello</q.n>"},
		{name: "already wrapped multi line", in: "<q.n>\nline1\nline2\n</q.n>", want: "<q.n>\nline1\nline2\n</q.n>"},
		{name: "already wrapped with outer whitespace", in: "  <q.n>hello</q.n>\n", want: "<q.n>hello</q.n>"},
		{name: "already wrapped multiple blocks", in: "<q.n>first</q.n>\n\n<q.n>second</q.n>", want: "<q.n>first</q.n>\n\n<q.n>second</q.n>"},
		{name: "already wrapped prose mentioning tags", in: "<q.n>\nBlocks within <q.n>...</q.n> are notifications.\n</q.n>", want: "<q.n>\nBlocks within <q.n>...</q.n> are notifications.\n</q.n>"},
		{name: "unwrapped text between blocks", in: "<q.n>a</q.n> middle <q.n>b</q.n>", want: "<q.n><q.n>a</q.n> middle <q.n>b</q.n></q.n>"},
		{name: "unwrapped prefix", in: "prefix <q.n>a</q.n>", want: "<q.n>prefix <q.n>a</q.n></q.n>"},
		{name: "unwrapped suffix", in: "<q.n>a</q.n> suffix", want: "<q.n><q.n>a</q.n> suffix</q.n>"},
		{name: "unclosed open tag", in: "<q.n>a", want: "<q.n><q.n>a</q.n>"},
		{name: "stray close tag", in: "a</q.n>", want: "<q.n>a</q.n></q.n>"},
		{name: "extra close tag", in: "<q.n>a</q.n></q.n>", want: "<q.n><q.n>a</q.n></q.n></q.n>"},
		{name: "unbalanced nested open tag", in: "<q.n>a <q.n>b</q.n>", want: "<q.n><q.n>a <q.n>b</q.n></q.n>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := WrapNotification(tc.in); got != tc.want {
				t.Fatalf("WrapNotification(%q) = %q, want %q", tc.in, got, tc.want)
			}
			// Idempotency for balanced inputs: wrapping a wrapped result again is a no-op
			// when the inner content has no unbalanced tags.
		})
	}
	// Idempotency check on normal single-line and multi-line notifications.
	for _, raw := range []string{
		"hello",
		"line1\nline2",
		"Blocks within <q.n>...</q.n> are qits notifications.",
	} {
		once := WrapNotification(raw)
		twice := WrapNotification(once)
		if once != twice {
			t.Fatalf("not idempotent for %q: once=%q twice=%q", raw, once, twice)
		}
	}
}
