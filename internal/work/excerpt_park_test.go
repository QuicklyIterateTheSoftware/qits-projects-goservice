package work

import "testing"

// A body that holds the placeholder's private-use characters must not reach
// a span that does not exist (a stored panic before).
func TestExcerptIgnoresPlaceholderShapedInput(t *testing.T) {
	for in, want := range map[string]string{
		"in range 0 and `code`":         "in range 0 and code",
		"out of range 7 and `code`":     "out of range 7 and code",
		"huge 999999999999999999999999": "huge 999999999999999999999999",
		"only  and  stray":              "only and stray",
		"adjacent `a``b` and ``c `d` e``":            "adjacent ab and c `d` e",
		"two `x` `y` spans":                          "two x y spans",
	} {
		got := Excerpt(in)
		if got == nil || *got != want {
			t.Errorf("%q: %v", in, got)
		}
	}
	// A placeholder the prose rules leave that is not ours stays as it is.
	if got := inline("x"); got != "x" {
		t.Fatal(got)
	}
}
