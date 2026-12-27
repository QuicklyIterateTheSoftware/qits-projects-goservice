package desktriggers_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// needed is a fake qits-release that knows requests by any of their names; it
// hangs, or fails with err.
type needed struct {
	app.NoReleases
	known map[string]app.NeededRequest
	err   error
	hangs bool
	asked int
}

func (n *needed) NeededRequest(ctx context.Context, ref string) (*app.NeededRequest, error) {
	n.asked++
	if n.hangs {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if r, ok := n.known[ref]; ok {
		return &r, n.err
	}
	return nil, n.err
}

const entityID = "0194c0de-0000-7000-8000-000000000001"

// waiting is a fixture with two projects, item other-4 and a qits-release that
// knows other-rr-7.
func waiting(t *testing.T) (*fixture, *needed) {
	f := setup(t)
	f.project("p1", "qits")
	f.project("p2", "other")
	f.exec(`insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, created_at, updated_at)
		values ($1, 'p2', 'TICKET', 4, 'T', 't', 'p2', 'IMPLEMENTING', now(), now())`, entityID)
	r := app.NeededRequest{QualifiedID: "other-rr-7", ProjectSlug: "other", State: "PENDING"}
	rel := &needed{known: map[string]app.NeededRequest{"other-rr-7": r, "0194c0de-0000-7000-8000-000000000007": r,
		"gone-rr-1": {QualifiedID: "gone-rr-1", ProjectSlug: "gone", State: "PENDING"}, "bare-rr-1": {QualifiedID: "bare-rr-1", State: "PENDING"}}}
	f.env.Deps.Releases = rel
	return f, rel
}

// closed is a DeskWaitClosed of the desk of qits.
func closed(subject map[string]any) map[string]any {
	out := map[string]any{"waitId": "w-1", "projectId": "p1", "label": "it moves", "state": "MATCHED", "turn": "Line one.\nLine two."}
	for k, v := range subject {
		out[k] = v
	}
	return out
}

// one is the one line that the desk of qits has. Whatever the wait was about,
// what the desk reads of it is as stored.
func (f *fixture) one() store.DeskTriggerEvent {
	f.t.Helper()
	all := f.lines(f.only("p1").ID)
	if len(all) != 1 {
		f.t.Fatalf("%d lines", len(all))
	}
	l := all[0]
	if l.ItemRef != "w-1" || text(l.ItemID) != "w-1" || text(l.Label) != "Line one.\nLine two." || text(l.Cause) != `wait "it moves" MATCHED` ||
		text(l.ProjectID) != "p1" {
		f.t.Fatalf("stored: %+v", l)
	}
	if got := f.source("wait").Render(all); len(got) != 1 || got[0] != "Line one.\n  Line two." {
		f.t.Fatalf("the desk reads %q", got)
	}
	return l
}

// Each subject of a wait, as a person is shown it: its ref and its project.
func TestTheSubjectOfAWait(t *testing.T) {
	subject := func(kind, ref, qualified any) map[string]any {
		return map[string]any{"subjectKind": kind, "subjectRef": ref, "subjectQualifiedId": qualified}
	}
	for name, c := range map[string]struct {
		subject    map[string]any
		ref, about string
		logged     bool
	}{
		"a work item":                 {subject("WORK_ITEM", entityID, "other-4"), "other-4", "p2", false},
		"a work item by its id":       {subject("WORK_ITEM", entityID, nil), "other-4", "p2", false},
		"a work item not resolved":    {subject("WORK_ITEM", "other-4", nil), "other-4", "p2", false},
		"comments":                    {subject("COMMENTS", entityID, "other-4"), "other-4", "p2", false},
		"an unknown item":             {subject("WORK_ITEM", "x", "other-99"), "work item other-99", "", true},
		"an item of no project":       {subject("COMMENTS", "nope-1", nil), "work item nope-1", "", true},
		"an item's branch":            {subject("BRANCH", "ticket/other-4-more", nil), "other-4", "p2", false},
		"an unknown item's branch":    {subject("BRANCH", "epic/other-99", nil), "work item other-99", "", true},
		"another branch":              {subject("BRANCH", "maintenance/x-1", nil), "branch maintenance/x-1", "", false},
		"a run":                       {subject("CI_RUN", "4711", nil), "step run 4711", "", false},
		"a request":                   {subject("RELEASE_REQUEST", "x", "other-rr-7"), "other-rr-7", "p2", false},
		"a request not resolved":      {subject("RELEASE_REQUEST", "other-rr-7", nil), "other-rr-7", "p2", false},
		"a request by its id":         {subject("RELEASE_REQUEST", "0194c0de-0000-7000-8000-000000000007", nil), "other-rr-7", "p2", false},
		"an unknown request":          {subject("RELEASE_REQUEST", "other-rr-8", nil), "release request other-rr-8", "", true},
		"a request, project unknown":  {subject("RELEASE_REQUEST", "gone-rr-1", nil), "release request gone-rr-1", "", true},
		"a request without a project": {subject("RELEASE_REQUEST", "bare-rr-1", nil), "release request bare-rr-1", "", true},
		"no request's name":           {subject("RELEASE_REQUEST", "../a\nb", nil), "release request ../a b", "", true},
		"a timer":                     {subject("TIMER", nil, nil), "", "", false},
		"another selection":           {subject("OTHER", nil, nil), "", "", false},
		"a kind of a later version":   {subject("PLANET", "mars", nil), "", "", false},
		"a kind without a ref":        {subject("WORK_ITEM", nil, nil), "", "", false},
		"an event of before":          {nil, "", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := waiting(t)
			f.on("DeskWaitClosed", closed(c.subject))
			l := f.one()
			want := desktriggers.Shown{Ref: c.ref, ProjectID: c.about, Label: "it moves: matched"}
			if got := desktriggers.ShownWait(l); got != want {
				t.Errorf("%+v, not %+v", got, want)
			}
			if (l.ShownRef == nil) != (c.ref == "") || (l.ShownProjectID == nil) != (c.about == "") {
				t.Errorf("an empty value is stored: %+v", l)
			}
			if logged := strings.Contains(f.log.String(), "could not be found"); logged != c.logged {
				t.Errorf("logged: %v\n%s", logged, f.log)
			}
			if len(f.windows("p2")) != 0 {
				t.Error("the desk of the subject's project is told")
			}
		})
	}
}

// A read that fails or hangs costs the link and never the turn; an event that
// comes again adds no line and asks nobody.
func TestASubjectThatCannotBeRead(t *testing.T) {
	request := closed(map[string]any{"subjectKind": "RELEASE_REQUEST", "subjectQualifiedId": "other-rr-7"})
	for name, rel := range map[string]*needed{"failing": {err: errBoom}, "hanging": {hangs: true}} {
		t.Run(name, func(t *testing.T) {
			f, _ := waiting(t)
			f.env.Deps.Releases = rel
			began := time.Now()
			f.on("DeskWaitClosed", request)
			if took := time.Since(began); took > 10*time.Second {
				t.Fatal(took)
			}
			f.on("DeskWaitClosed", request)
			want := desktriggers.Shown{Ref: "release request other-rr-7", Label: "it moves: matched"}
			if got := desktriggers.ShownWait(f.one()); got != want || rel.asked != 1 {
				t.Fatalf("%+v, asked %d times", got, rel.asked)
			}
		})
	}
	t.Run("database", func(t *testing.T) {
		f, _ := waiting(t)
		f.exec("alter table entity rename to entity_away")
		f.on("DeskWaitClosed", closed(map[string]any{"subjectKind": "WORK_ITEM", "subjectQualifiedId": "other-4"}))
		if got := desktriggers.ShownWait(f.one()); got.Ref != "work item other-4" || got.ProjectID != "" {
			t.Fatalf("%+v", got)
		}
	})
}

// The label is the wait's own on one line, cut, and how it ended.
func TestTheShownLabelOfAWait(t *testing.T) {
	for want, c := range map[string][2]string{
		"a b: matched":                         {" a\n\tb ", "MATCHED"},
		"a: timed out":                         {"a", "TIMED_OUT"},
		"a: given up now":                      {"a", "GIVEN_UP_NOW"},
		"a: closed":                            {"a", ""},
		"wait matched":                         {" \n", "MATCHED"},
		strings.Repeat("ä", 120) + ": matched": {strings.Repeat("ä", 120), "MATCHED"},
		strings.Repeat("ä", 119) + "…: timed out": {strings.Repeat("ä", 121), "TIMED_OUT"},
	} {
		f, _ := waiting(t)
		f.on("DeskWaitClosed", map[string]any{"waitId": "w-1", "projectId": "p1", "label": c[0], "state": c[1]})
		if got := desktriggers.ShownWait(f.lines(f.only("p1").ID)[0]).Label; got != want {
			t.Errorf("%q, not %q", got, want)
		}
	}
}

// A line stored before has the first line of its turn, cut the same way.
func TestAWaitStoredBeforeIsShownByItsTurn(t *testing.T) {
	for turn, want := range map[string]string{
		"Your wait \"ci\" matched.\nMore.":                                   "Your wait \"ci\" matched.",
		"Wait closed: qrels-rr-450 is FINALIZED. Your label: \"it is live\"": "Wait closed: qrels-rr-450 is FINALIZED. Your label: \"it is live\"",
		"\n\n Go\ton. \nMore.":                                               "Go on.",
		strings.Repeat("x", 121):                                             strings.Repeat("x", 119) + "…",
		"":                                                                   "",
	} {
		if got := desktriggers.ShownWait(store.DeskTriggerEvent{ItemRef: "w-1", Label: &turn}); got != (desktriggers.Shown{Label: want}) {
			t.Errorf("%+v, not %q", got, want)
		}
	}
	if got := desktriggers.ShownWait(store.DeskTriggerEvent{}); got != (desktriggers.Shown{}) {
		t.Errorf("%+v", got)
	}
}

// A broken wait of an agent of one project about an item of another is of the
// item's project; one about no known item stays the agent's project's.
func TestABrokenWaitIsOfItsItemsProject(t *testing.T) {
	f, _ := waiting(t)
	for i, item := range []string{"other-4", "other-99"} {
		f.on("AgentWaitClosed", map[string]any{"agentId": "agent-1", "workQualifiedId": item, "projectSlug": "qits",
			"waitId": fmt.Sprint("w-", i), "state": "BROKEN", "label": "ci"})
	}
	got := map[string]string{}
	for _, l := range f.lines(f.only("p1").ID) {
		got[l.ItemRef] = text(l.ProjectID)
	}
	if fmt.Sprint(got) != "map[agent agent-1:p1 other-4:p2]" {
		t.Fatal(got)
	}
	f.taking()
	f.pass(time.Minute)
	f.typed(1, "- Wait of an agent broke: other-4 [project other], \"ci\"", "!agent agent-1 [project")
}
