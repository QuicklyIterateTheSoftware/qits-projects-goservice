package work

import (
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// What a ticket's DONE says, per way its release ended (Java
// TicketWrapperDone.sentence).
func TestTheEndedSentences(t *testing.T) {
	const b = "ticket/qits-1"
	for _, c := range []struct {
		e    app.WrapperEnding
		want string
	}{
		{app.WrapperEnding{Ending: "FINALIZED", QualifiedID: "r-1"}, "The wrapper release request `r-1` carrying `ticket/qits-1` is **FINALIZED**. The platform moves this ticket to **DONE**."},
		{app.WrapperEnding{Ending: "EMPTY", QualifiedID: "r-1"}, "The wrapper release request `r-1` carrying `ticket/qits-1` was withdrawn because its fold adds nothing to main: there is nothing left to release. The platform moves this ticket to **DONE**."},
		{app.WrapperEnding{Ending: "DELETED_MERGED", QualifiedID: "r-1", DeletedSha: "0123456789abcdef"}, "The wrapper branch `ticket/qits-1` was deleted at `0123456789ab`, which main already contains (wrapper release request `r-1`): nothing of it is left to add. The platform moves this ticket to **DONE**."},
		{app.WrapperEnding{Ending: "DELETED_MERGED", QualifiedID: "r-1", DeletedSha: "abc"}, "The wrapper branch `ticket/qits-1` was deleted at `abc`, which main already contains (wrapper release request `r-1`): nothing of it is left to add. The platform moves this ticket to **DONE**."},
		{app.WrapperEnding{Ending: "DELETED_MERGED", QualifiedID: "r-1"}, "The wrapper branch `ticket/qits-1` was deleted, and the last fold of it, in the wrapper release request `r-1`, is already contained in main: nothing of it is left to add. The platform moves this ticket to **DONE**."},
		{app.WrapperEnding{Ending: "NO_BRANCH"}, "The platform looked for branches named `ticket/qits-1` and `external/qits-1`, also with a suffix, in all projects: none is left to release. The wrapper repository has no `ticket/qits-1`, and none of its release requests carried one. The platform moves this ticket to **DONE**."},
	} {
		if got := endedSentence(b, c.e); got != c.want {
			t.Fatalf("%s:\n%s\nwant\n%s", c.e.Ending, got, c.want)
		}
	}
}

// A drop with nobody named reads "an unnamed caller".
func TestTheStopTurnNamesNobody(t *testing.T) {
	got := stopTurn("qits-1", " ", store.Entity{}, "")
	if !strings.HasPrefix(got, "<q.n>`qits-1` was moved to DROPPED by an unnamed caller, with no outcome recorded. Stop work on it now.") ||
		!strings.HasSuffix(got, "</q.n>") {
		t.Fatal(got)
	}
}
