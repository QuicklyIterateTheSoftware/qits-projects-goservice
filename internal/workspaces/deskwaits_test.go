package workspaces_test

import (
	"net/http"
	"reflect"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

func TestDeskWaits(t *testing.T) {
	f := &fake{}
	reply := answer(200, `{"waits":[
		{"id":"w1","label":"rr done","selection":{"event":"ReleaseRequestStateChanged","when":[]},"subjectKind":"RELEASE_REQUEST","subjectRef":"0a",
			"subjectQualifiedId":"a-rr-1","targetStates":["FINALIZED"],"createdAt":"2026-12-27T09:00:00Z","expiresAt":"2026-12-27T17:00:00Z"},
		{"id":"w2","label":"run","selection":"stored as text","subjectKind":"RUN","subjectRef":"7","subjectQualifiedId":null,"createdAt":"2026-12-27T09:00:00Z"},
		{"id":"w3","label":"timer","selection":null,"subjectKind":"TIMER","subjectRef":null,"targetStates":null,"createdAt":"2026-12-27T09:00:00Z","expiresAt":null}]}`)
	c := f.client(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /workspaces/api/desks/alpha/waits": func(w http.ResponseWriter, r *http.Request) { reply(w, r) },
	})
	nine := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	five := nine.Add(8 * time.Hour)
	want := []workspaces.DeskWait{
		{ID: "w1", Label: "rr done", Event: "ReleaseRequestStateChanged", SubjectKind: "RELEASE_REQUEST", Subject: "a-rr-1",
			TargetStates: []string{"FINALIZED"}, CreatedAt: nine, ExpiresAt: &five},
		{ID: "w2", Label: "run", SubjectKind: "RUN", Subject: "7", CreatedAt: nine},
		{ID: "w3", Label: "timer", SubjectKind: "TIMER", CreatedAt: nine}}
	if got, err := c.DeskWaits(t.Context(), "alpha"); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v, %v", got, err)
	}
	if f.seen[0] != "/workspaces/api/desks/alpha/waits?state=OPEN " {
		t.Fatalf("asked %q", f.seen[0])
	}
	reply = answer(200, `{"waits":[]}`)
	if got, err := c.DeskWaits(t.Context(), "alpha"); err != nil || got == nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	for body, status := range map[string]int{`{}`: 200, `{"waits":null}`: 200, `nope`: 200, `{"waits":[{"label":"x"}]}`: 200, `down`: 503} {
		reply = answer(status, body)
		if got, err := c.DeskWaits(t.Context(), "alpha"); err == nil {
			t.Errorf("%d %s reads %+v", status, body, got)
		}
	}
	if _, err := (&workspaces.Client{BaseURL: "http://127.0.0.1:1", HTTP: http.DefaultClient}).DeskWaits(t.Context(), "alpha"); err == nil {
		t.Fatal("no answer is no error")
	}
}

// What says whether an agent has a turn.
func TestLiveAgentsTurns(t *testing.T) {
	c := (&fake{}).client(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /workspaces/api/agents": answer(200, `{"agents":[{"agentId":"a1","entityId":"alpha-7","runState":"RUNNING","activity":"BUSY","waitingSince":null,"waitingOn":null},
			{"agentId":"a2","kind":"STANDING","name":"developer","runState":"RUNNING","activity":"WAITING","waitingSince":"2026-12-27T09:00:00Z","waitingOn":"a-rr-1 to end"},
			{"agentId":"a3","runState":"STOPPED","activity":null}]}`)})
	got, err := c.LiveAgents(t.Context(), "")
	if err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
	if a := got[0]; a.RunState != "RUNNING" || a.Activity != "BUSY" || a.WaitingSince != nil || a.WaitingOn != "" {
		t.Errorf("%+v", a)
	}
	if a := got[1]; a.Kind != "STANDING" || a.Activity != "WAITING" || a.WaitingSince == nil || a.WaitingSince.Hour() != 9 || a.WaitingOn != "a-rr-1 to end" {
		t.Errorf("%+v", a)
	}
	if a := got[2]; a.RunState != "STOPPED" || a.Activity != "" {
		t.Errorf("%+v", a)
	}
}
