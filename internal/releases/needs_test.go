package releases

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
)

func TestNeededRequest(t *testing.T) {
	const at = "GET /release/api/repositories/-/release-requests/a-rr-1"
	for name, c := range map[string]struct {
		status int
		body   string
		want   *app.NeededRequest
		fails  bool
	}{
		"obsolete": {200, `{"request":{"qualifiedId":"a-rr-1","state":"OBSOLETE","detail":"d","supersededByQualifiedId":"a-rr-2","sources":[{"name":"main"},{"name":"b"}]}}`,
			&app.NeededRequest{QualifiedID: "a-rr-1", State: "OBSOLETE", Detail: "d", SupersededBy: "a-rr-2", Branches: []string{"main", "b"}}, false},
		"nulls":           {200, `{"request":{"qualifiedId":"a-rr-1","state":"PENDING","detail":null,"supersededByQualifiedId":null}}`, &app.NeededRequest{QualifiedID: "a-rr-1", State: "PENDING"}, false},
		"unknown":         {404, `{"code":"NO_SUCH_RELEASE_REQUEST"}`, nil, false},
		"a proxy's 404":   {404, `not found`, nil, true},
		"another refusal": {403, `{}`, nil, true},
		"no JSON":         {200, `<html>`, nil, true},
		"no state":        {200, `{"request":{"qualifiedId":"a-rr-1"}}`, nil, true},
	} {
		_, client := newRecorder(map[string]func(http.ResponseWriter, *http.Request){at: say(c.status, c.body)})
		got, err := client.NeededRequest(context.Background(), "a-rr-1")
		if (err != nil) != c.fails || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

func TestNeededBranch(t *testing.T) {
	b := app.NeededBranch{ProjectID: "p", ProjectSlug: "alpha", RepositoryID: "r", Repository: "app", Branch: "ticket/x"}
	gh := branchesErr{rows: map[string][]githost.Branch{"app": {{Name: "main"}}}}
	here := branchesErr{rows: map[string][]githost.Branch{"app": {{Name: "ticket/x"}}}}
	down := branchesErr{errs: map[string]error{"app": errors.New("down")}}
	other := `{"repoId":"other","step":"LIVE","version":"1"},`
	for name, c := range map[string]struct {
		rows  string
		gh    branchesErr
		want  app.BranchStanding
		fails bool
	}{
		"never carried":             {other + `{"repoId":"x","step":"LIVE"}`, gh, app.BranchStanding{}, false},
		"live":                      {other + `{"repoId":"r","step":"LIVE","version":"1","qualifiedId":"a-rr-1"}`, down, app.BranchStanding{Step: "LIVE", Request: "a-rr-1"}, false},
		"joined and gone":           {`{"repoId":"r","step":"JOINED","qualifiedId":"a-rr-1"}`, gh, app.BranchStanding{Step: "JOINED", Request: "a-rr-1"}, false},
		"pushed":                    {`{"repoId":"r","step":"PUSHED"}`, here, app.BranchStanding{Step: "PUSHED"}, false},
		"pushed and deleted":        {`{"repoId":"r","step":"PUSHED"}`, gh, app.BranchStanding{Step: "PUSHED", Dropped: true}, false},
		"failed after a release":    {`{"repoId":"r","step":"FAILED","version":"1"}`, gh, app.BranchStanding{Step: "FAILED"}, false},
		"the git host is not there": {`{"repoId":"r","step":"FAILED"}`, down, app.BranchStanding{}, true},
	} {
		_, client := newRecorder(map[string]func(http.ResponseWriter, *http.Request){
			"GET /release/api/branch-deliveries": say(200, `{"deliveries":[`+c.rows+`]}`)})
		client.Githost = c.gh
		got, err := client.NeededBranch(context.Background(), b)
		if (err != nil) != c.fails || got != c.want {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}
