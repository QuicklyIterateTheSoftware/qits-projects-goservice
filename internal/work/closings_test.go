package work_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

// The wrapper-closings read (qits-3873): one row per VERIFIED ticket with a
// number, ordered by number, read off the wrapper's ledger row; a project
// with no wrapper is NO_REQUEST throughout; an unknown project a 404; a
// qits-release that cannot be read fails the read.
func TestWrapperClosings(t *testing.T) {
	f, _, rel := dispatching(t)
	var ids, qids []string
	for _, title := range []string{"One", "Two", "Three", "Four"} {
		tk := f.ticket(f.alpha, title)
		ids, qids = append(ids, str(tk, "id")), append(qids, str(tk, "qualifiedId"))
	}
	// The listing is oldest first: the oldest is the last by number, so the
	// order is the read's own.
	f.set(ids[0], "created_at", time.Now().Add(time.Hour))
	for _, i := range []int{0, 1, 2} {
		f.set(ids[i], "status", "VERIFIED")
	}
	f.set(ids[3], "status", "REFINED")
	epic := f.epic(f.alpha, "Not a ticket")
	f.set(str(epic, "id"), "status", "VERIFIED")

	// Nothing on the ledger yet: NO_REQUEST, every member null but the names.
	raw := f.raw(200, "/projects/alpha/wrapper-closings")
	want := `{"closings":[` +
		`{"ticket":"` + qids[0] + `","branch":"ticket/` + qids[0] + `","verdict":"NO_REQUEST","step":null,"requestId":null,"requestQualifiedId":null,"requestState":null,"approval":null,"version":null},` +
		`{"ticket":"` + qids[1] + `","branch":"ticket/` + qids[1] + `","verdict":"NO_REQUEST","step":null,"requestId":null,"requestQualifiedId":null,"requestState":null,"approval":null,"version":null},` +
		`{"ticket":"` + qids[2] + `","branch":"ticket/` + qids[2] + `","verdict":"NO_REQUEST","step":null,"requestId":null,"requestQualifiedId":null,"requestState":null,"approval":null,"version":null}]}`
	if strings.TrimSpace(raw) != want {
		t.Fatalf("no ledger rows:\n%s\nwant\n%s", raw, want)
	}
	if len(rel.asked) != 3 || rel.asked[0] != "row "+f.alpha+" wrap-a ticket/"+qids[0] {
		t.Fatalf("asked %q", rel.asked)
	}

	rq, rqid, version := "rq-2", "alpha-alpha-rr-1", "2026.1214.1"
	rel.rows = map[string]*app.WrapperRow{
		"ticket/" + qids[1]: {Step: "JOINED", RequestID: &rq, QualifiedID: &rqid,
			Request: &app.WrapperRequest{ID: rq, QualifiedID: rqid, State: "PENDING", ApprovalState: "NOT_REQUIRED"}},
		"ticket/" + qids[2]: {Step: "LIVE", RequestID: &rq, QualifiedID: &rqid, Version: &version},
	}
	var got struct {
		Closings []map[string]any `json:"closings"`
	}
	if err := json.Unmarshal([]byte(f.raw(200, "/projects/"+f.alpha+"/wrapper-closings")), &got); err != nil {
		t.Fatal(err)
	}
	verdicts := []string{}
	for _, c := range got.Closings {
		verdicts = append(verdicts, c["ticket"].(string)+" "+c["verdict"].(string))
	}
	if strings.Join(verdicts, ", ") != qids[0]+" NO_REQUEST, "+qids[1]+" IN_FLIGHT, "+qids[2]+" CLOSING" {
		t.Fatalf("verdicts %v", verdicts)
	}
	if c := got.Closings[1]; c["step"] != "JOINED" || c["requestId"] != rq || c["requestQualifiedId"] != rqid ||
		c["requestState"] != "PENDING" || c["approval"] != "NOT_REQUIRED" || c["version"] != nil {
		t.Fatalf("in flight: %v", c)
	}
	if c := got.Closings[2]; c["requestQualifiedId"] != rqid || c["requestState"] != nil || c["version"] != version {
		t.Fatalf("closing, its request unread: %v", c)
	}

	// No wrapper: NO_REQUEST, and qits-release is not asked.
	beta := f.ticket(f.beta, "Elsewhere")
	f.set(str(beta, "id"), "status", "VERIFIED")
	n := len(rel.asked)
	if raw := f.raw(200, "/projects/beta/wrapper-closings"); !strings.Contains(raw, `"verdict":"NO_REQUEST","step":null`) {
		t.Fatalf("no wrapper: %s", raw)
	}
	if len(rel.asked) != n {
		t.Fatalf("asked qits-release with no wrapper: %q", rel.asked[n:])
	}

	// A project with no VERIFIED ticket: an empty list.
	f.set(str(beta, "id"), "status", "DONE")
	if raw := f.raw(200, "/projects/beta/wrapper-closings"); strings.TrimSpace(raw) != `{"closings":[]}` {
		t.Fatalf("empty: %s", raw)
	}

	f.refused(404, "Project not found: nope", "GET", "/projects/nope/wrapper-closings", f.admin, nil)

	rel.err = errors.New("qits-release answered 500")
	if code, _ := f.call("GET", "/projects/alpha/wrapper-closings", f.admin, nil); code != 502 {
		t.Fatalf("a failing qits-release: %d", code)
	}
	rel.err = nil
	f.env.Deps.Releases = nil
	if code, _ := f.call("GET", "/projects/alpha/wrapper-closings", f.admin, nil); code != 503 {
		t.Fatalf("no qits-release wired: %d", code)
	}
}

// raw is the answer to a GET as admin, its status checked.
func (f *fixture) raw(want int, path string) string {
	f.t.Helper()
	code, raw := f.env.Call(f.t, "GET", api+path, f.admin, nil)
	if code != want {
		f.t.Fatalf("GET %s: %d %s", path, code, raw)
	}
	return string(raw)
}
