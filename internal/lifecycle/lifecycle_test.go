package lifecycle

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
)

// Golden reads one of this service's golden masters and compacts it.
func golden(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "golden-masters", filepath.FromSlash(path)))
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
	if w, ok := ParseTag(" reserved-for-human "); !ok || w != apigen.WorkTagReservedForHuman.String() {
		t.Fatal(w, ok)
	}
	if _, ok := ParseTag("x"); ok {
		t.Fatal("x is no tag")
	}
	if got := OrderTags([]string{apigen.WorkTagCondition.String(), apigen.WorkTagReservedForHuman.String(), apigen.WorkTagCondition.String()}); !slices.Equal(got, Tags) {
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
	if Noun(apigen.ArchetypeEpic.String()) != "Epic" || Noun("") != "" || Article(apigen.ArchetypeEpic.String()) != "an" || Article(apigen.ArchetypeTask.String()) != "a" || Article("") != "a" {
		t.Fatal("nouns")
	}
	if ParentKind(apigen.ArchetypeTask.String()) != apigen.ArchetypeFeature.String() || ParentKind(apigen.ArchetypeFeature.String()) != apigen.ArchetypeEpic.String() || ParentKind(apigen.ArchetypeTicket.String()) != "" {
		t.Fatal("parents")
	}
	if ChildKind(apigen.ArchetypeEpic.String()) != apigen.ArchetypeFeature.String() || ChildKind(apigen.ArchetypeFeature.String()) != apigen.ArchetypeTask.String() || ChildKind(apigen.ArchetypeTask.String()) != "" {
		t.Fatal("children")
	}
	if FreezeOwner(apigen.ArchetypeTask.String()) != apigen.ArchetypeEpic.String() || FreezeOwner(apigen.ArchetypeTicket.String()) != "" {
		t.Fatal("owners")
	}
	if !RunsNoPhase(apigen.ArchetypeIssue.String()) || RunsNoPhase(apigen.ArchetypeTicket.String()) || !HasNeeds(apigen.ArchetypeTask.String()) || HasNeeds(apigen.ArchetypeIssue.String()) || !HasErrorIssue(apigen.ArchetypeTicket.String()) {
		t.Fatal("kinds")
	}
	if Initial(apigen.ArchetypeIssue.String()) != Open || Initial(apigen.ArchetypeEpic.String()) != Reported || !IsTerminal(Done) || IsTerminal(Dropped) {
		t.Fatal("states")
	}
	if Finality(Done) != "DONE is final and has no exits — a follow-up is a new ticket or epic, which may refer to the done one" {
		t.Fatal(Finality(Done))
	}
	if !IsStatus(Open) || IsStatus("X") || !IsLegalStatus(apigen.ArchetypeIssue.String(), Open) || IsLegalStatus(apigen.ArchetypeEpic.String(), Open) {
		t.Fatal("legal")
	}
	if !slices.Contains(NeedableAt(apigen.ArchetypeTicket.String()), Done) || slices.Contains(NeedableAt(apigen.ArchetypeTicket.String()), Resolved) ||
		!slices.Equal(NeedableAt(apigen.ArchetypeIssue.String()), []string{Resolved}) {
		t.Fatal("needable")
	}
	if PhaseStartedBy(Reported) != PhaseRefine || StartedStatusOf(ReadyForDev) != Implementing || EndOf("x") != "" {
		t.Fatal("phases")
	}
	if PhaseRunFrom(apigen.ArchetypeEpic.String(), "") != nil || PhaseRunFrom(apigen.ArchetypeEpic.String(), Done) != nil || PhaseRunFrom(apigen.ArchetypeTask.String(), Reported) != nil {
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
		{Resolved, Resolved, true}, {Open, Resolved, false}, {Obsolete, Resolved, false}, {Done, Resolved, false}, {Resolved, Done, false},
	} {
		if got := NeedReached(c.current, c.wanted); got != c.want {
			t.Errorf("%s/%s: %v", c.current, c.wanted, got)
		}
	}
}

func TestNeedImpossible(t *testing.T) {
	for _, c := range []struct {
		archetype, current, wanted string
		want                       bool
	}{
		{apigen.ArchetypeIssue.String(), Obsolete, Resolved, true},
		{apigen.ArchetypeIssue.String(), Obsolete, "", true},
		{apigen.ArchetypeIssue.String(), Open, Resolved, false},
		{apigen.ArchetypeIssue.String(), Resolved, Resolved, false},
		{apigen.ArchetypeTicket.String(), Dropped, Done, true},
		{apigen.ArchetypeTicket.String(), Dropped, Reported, true},
		{apigen.ArchetypeEpic.String(), Dropped, Verified, true},
		{apigen.ArchetypeFeature.String(), Dropped, Implemented, true},
		{apigen.ArchetypeTask.String(), Dropped, ReadyForDev, true},
		{apigen.ArchetypeTicket.String(), Dropped, Dropped, false},
		{apigen.ArchetypeTicket.String(), Dropped, "", false},
		{apigen.ArchetypeTicket.String(), Done, Dropped, false},
		{apigen.ArchetypeTicket.String(), Reported, Done, false},
		{apigen.ArchetypeTicket.String(), "", Done, false},
	} {
		if got := NeedImpossible(c.archetype, c.current, c.wanted); got != c.want {
			t.Errorf("%s %s/%s: %v, want %v", c.archetype, c.current, c.wanted, got, c.want)
		}
	}
}

func TestValidate(t *testing.T) {
	got := Validate(apigen.ArchetypeTicket.String(), map[apigen.EntityProperty]bool{apigen.EntityPropertyTitle: true, apigen.EntityPropertyRelatedTo: true}, "OPEN", true)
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
	ok := Validate(apigen.ArchetypeTicket.String(), map[apigen.EntityProperty]bool{apigen.EntityPropertyTitle: true, apigen.EntityPropertyTicketType: true, apigen.EntityPropertyStatus: true, apigen.EntityPropertySupersededBy: true}, Dropped, false)
	if len(ok) != 0 {
		t.Fatal(ok)
	}
}

func TestGates(t *testing.T) {
	if g := GatesOn(apigen.ArchetypeTicket.String(), Implemented, Verified); !slices.Equal(g, []string{GateQualityChecks}) {
		t.Fatal(g)
	}
	if g := GatesOn(apigen.ArchetypeEpic.String(), Refined, ReadyForDev); !slices.Equal(g, []string{GateAcceptanceCriteria, GatePersonApproval}) {
		t.Fatal(g)
	}
	if g := GatesOn(apigen.ArchetypeFeature.String(), Dropped, Verified); len(g) != 0 {
		t.Fatal(g)
	}
	if _, ok := MoveOf(apigen.ArchetypeTask.String(), Reported, Done); ok {
		t.Fatal("a task does not close")
	}
	if MovesFrom(apigen.ArchetypeIssue.String(), Reported) != nil || MovesFrom(apigen.ArchetypeEpic.String(), Open) != nil {
		t.Fatal("cross moves")
	}
}
