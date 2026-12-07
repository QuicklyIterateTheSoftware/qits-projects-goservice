package lifecycle

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"slices"
	"testing"

	goldenmasters "qits.wohlben.eu/qits-projects-golden-masters"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
)

// Golden reads a Java golden master and compacts it.
func golden(t *testing.T, path string) string {
	t.Helper()
	raw, err := fs.ReadFile(goldenmasters.FS, "golden-masters/"+path)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestRegistryMatchesTheGoldenMaster(t *testing.T) {
	got, err := ojson.Marshal(Describe())
	if err != nil {
		t.Fatal(err)
	}
	want := golden(t, "the-archetype-registry/listWorkArchetypes.json")
	if string(got) != want {
		t.Fatalf("registry differs:\n got %s\nwant %s", got, want)
	}
}

func TestWordHelpers(t *testing.T) {
	if w, ok := ParseTag(" reserved-for-human "); !ok || w != ReservedForHuman {
		t.Fatal(w, ok)
	}
	if _, ok := ParseTag("x"); ok {
		t.Fatal("x is no tag")
	}
	if got := OrderTags([]string{Condition, ReservedForHuman, Condition}); !slices.Equal(got, Tags) {
		t.Fatal(got)
	}
	if w, ok := ParseOutcome("wont_do"); !ok || w != "WONT_DO" {
		t.Fatal(w, ok)
	}
	if _, ok := ParseOutcome(" "); ok {
		t.Fatal("blank is no outcome")
	}
	if !OutcomeNamesSuccessor("DUPLICATE") || OutcomeNamesSuccessor("INVALID") {
		t.Fatal("successor outcomes")
	}
	if Noun(Epic) != "Epic" || Noun("") != "" || Article(Epic) != "an" || Article(Task) != "a" || Article("") != "a" {
		t.Fatal("nouns")
	}
	if ParentKind(Task) != Feature || ParentKind(Feature) != Epic || ParentKind(Ticket) != "" {
		t.Fatal("parents")
	}
	if ChildKind(Epic) != Feature || ChildKind(Feature) != Task || ChildKind(Task) != "" {
		t.Fatal("children")
	}
	if FreezeOwner(Task) != Epic || FreezeOwner(Ticket) != "" {
		t.Fatal("owners")
	}
	if !RunsNoPhase(Issue) || RunsNoPhase(Ticket) || !HasNeeds(Task) || HasNeeds(Issue) || !HasErrorIssue(Ticket) {
		t.Fatal("kinds")
	}
	if Initial(Issue) != Open || Initial(Epic) != Reported || !IsTerminal(Done) || IsTerminal(Dropped) {
		t.Fatal("states")
	}
	if Finality(Done) != "DONE is final and has no exits — a follow-up is a new ticket or epic, which may refer to the done one" {
		t.Fatal(Finality(Done))
	}
	if !IsStatus(Open) || IsStatus("X") || !IsLegalStatus(Issue, Open) || IsLegalStatus(Epic, Open) {
		t.Fatal("legal")
	}
	if !IsNeedable(Done) || IsNeedable(Open) {
		t.Fatal("needable")
	}
	if PhaseStartedBy(Reported) != PhaseRefine || StartedStatusOf(ReadyForDev) != Implementing || EndOf("x") != "" {
		t.Fatal("phases")
	}
	if PhaseRunFrom(Epic, "") != nil || PhaseRunFrom(Epic, Done) != nil || PhaseRunFrom(Task, Reported) != nil {
		t.Fatal("no phase")
	}
}

func TestNeedReached(t *testing.T) {
	for _, c := range []struct {
		current, wanted string
		want            bool
	}{
		{Verified, Implemented, true}, {Implemented, Verified, false}, {Dropped, Dropped, true},
		{Dropped, Done, false}, {Done, Dropped, false}, {"", Done, false}, {Open, Reported, false},
	} {
		if got := NeedReached(c.current, c.wanted); got != c.want {
			t.Errorf("%s/%s: %v", c.current, c.wanted, got)
		}
	}
}

func TestValidate(t *testing.T) {
	got := Validate(Ticket, map[string]bool{PropTitle: true, PropRelatedTo: true}, "OPEN", true)
	want := []string{
		"a TICKET requires status, and none was given",
		"a TICKET requires ticket type, and none was given",
		"a TICKET requires impetus, and none was given",
		"a TICKET has no related to",
		"a TICKET has no status OPEN — it is not a word of the entity lifecycle (REPORTED, REFINED, READY_FOR_DEV, IMPLEMENTING, IMPLEMENTED, VERIFYING, VERIFIED, DONE, DROPPED)",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	ok := Validate(Ticket, map[string]bool{PropTitle: true, PropTicketType: true, PropStatus: true, PropSupersededBy: true}, Dropped, false)
	if len(ok) != 0 {
		t.Fatal(ok)
	}
}

func TestGates(t *testing.T) {
	if g := GatesOn(Ticket, Implemented, Verified); !slices.Equal(g, []string{GateQualityChecks}) {
		t.Fatal(g)
	}
	if g := GatesOn(Epic, Refined, ReadyForDev); !slices.Equal(g, []string{GateAcceptanceCriteria, GatePersonApproval}) {
		t.Fatal(g)
	}
	if g := GatesOn(Feature, Dropped, Verified); len(g) != 0 {
		t.Fatal(g)
	}
	if _, ok := MoveOf(Task, Reported, Done); ok {
		t.Fatal("a task does not close")
	}
	if MovesFrom(Issue, Reported) != nil || MovesFrom(Epic, Open) != nil {
		t.Fatal("cross moves")
	}
}
