package desktriggers

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// How a message to the desk writes text from outside (qits-5625): a title or a
// reason in quotes, so that nothing in it reads as the platform's words. The desk's
// brief says that such a text is data; the lines do not repeat it.

// listMax is about the longest a list of names is in a line. With a quoted reason
// of detailMax, each character escaped, the line stays below lineMax: a cut there
// would take the closing quote.
const listMax = 250

var escaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// quoted is s on one line, at most max characters of it, as a JSON string. It is
// cleaned and cut before it is quoted, so the closing quote is always there. ""
// for a text that shows nothing.
func quoted(s string, max int) string {
	if s = oneLine(s, max); s == "" {
		return ""
	}
	return `"` + escaper.Replace(s) + `"`
}

// plainName is a name that cannot read as more than that: one word, as qits-workspaces
// has it (internal/waits/text.go).
var plainName = regexp.MustCompile(`^[^\s\pC\pZ"\\(),:;<>]+$`)

// nameOf is a name from outside: bare when it is a plain one, else quoted.
func nameOf(s string) string {
	if s = oneLine(s, nameMax); plainName.MatchString(s) {
		return s
	}
	return quoted(s, nameMax)
}

// agentOf is how a message names the agent working on an item: "<item>'s agent",
// with item checked via nameOf so hostile characters stay quoted; "" for no item.
func agentOf(item string) string {
	if item = nameOf(item); item == "" {
		return ""
	}
	return item + "'s agent"
}

// adminAgent is how a message names an admin agent: "an admin agent" or
// "an admin agent (<name>)", with name checked via nameOf so hostile characters
// stay quoted.
func adminAgent(name string) string {
	if name = nameOf(name); name == "" {
		return "an admin agent"
	}
	return "an admin agent (" + name + ")"
}

// listed is the names, and how many more there are than fit in listMax.
func listed(names []string) string {
	if len(names) == 0 {
		return ""
	}
	out := names[0]
	for i, n := range names[1:] {
		if len(out)+len(", ")+len(n) > listMax {
			return fmt.Sprintf("%s and %d more", out, len(names)-1-i)
		}
		out += ", " + n
	}
	return out
}

// talk are the comments that are one line of a message: those of one kind about
// one item.
type talk struct {
	// title is the newest one of the item.
	ref, title, kind string
	// ids are the comments: one that came twice, or was edited twice, is one.
	// by are their authors.
	ids, by []string
}

// talks groups the lines; read takes a label apart.
func talks(lines []store.DeskTriggerEvent, read func(label string) (title, kind, by string)) []talk {
	var out []talk
	for _, l := range lines {
		title, kind, by := read(text(l.Label))
		at := slices.IndexFunc(out, func(t talk) bool { return t.ref == l.ItemRef && t.kind == kind })
		if at < 0 {
			at = len(out)
			out = append(out, talk{ref: l.ItemRef, kind: kind})
		}
		t := &out[at]
		t.title = title
		if id := cmp.Or(text(l.CommentID), l.EventID); !slices.Contains(t.ids, id) {
			t.ids = append(t.ids, id)
		}
		if by != "" && !slices.Contains(t.by, by) {
			t.by = append(t.by, by)
		}
	}
	return out
}

// comments is one for a single comment, else their number and many.
func (t talk) comments(one, many string) string {
	if len(t.ids) == 1 {
		return one
	}
	return fmt.Sprintf("%d %s", len(t.ids), many)
}

// from is ", from <who>, <who>"; "" when nobody is known.
func (t talk) from() string {
	if len(t.by) == 0 {
		return ""
	}
	return ", from " + listed(t.by)
}
