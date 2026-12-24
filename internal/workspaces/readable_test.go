package workspaces_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// logged has c write its log into the buffer.
func logged(c *workspaces.Client) *bytes.Buffer {
	var b bytes.Buffer
	c.Log = slog.New(slog.NewTextHandler(&b, nil))
	return &b
}

// An agent is known by the qualified id of its item and by the projects and
// names of its repositories, and by no technical id: what is not known stays
// not known, and is not the same as gone.
func TestAgentsAreReadByTheirReadableNames(t *testing.T) {
	c := (&fake{}).client(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /workspaces/api/agent-dispatches/references": answer(200, `{"entries":[
			{"agent":{"agentId":"both","workId":"u-1","entityId":"x-1","repositoryId":"r-1","repositoryName":"x-x","repositoryProjectSlug":"x",
				"branches":[{"branch":"b-1","repositoryId":"r-2","repositoryName":"api","repositoryProjectSlug":"y"},
					{"branch":"b-2","repositoryId":"r-gone","repositoryGone":true},{"branch":"b-3","repositoryId":"r-unknown"}]}},
			{"agent":{"agentId":"readable","entityId":" X-1 ","repositoryName":"x-x"}},
			{"agent":{"agentId":"null","workId":"u-1","entityId":null,"repositoryId":"r-1"}},
			{"agent":{"agentId":"other","workId":"u-1","entityId":"x-2","repositoryGone":true}},
			{"agent":{"agentId":"nobody"}},
			{"agent":{"workId":"u-1","entityId":"x-1"}}]}`),
		"GET /workspaces/api/agents/null": answer(200, `{"agentId":"null","workId":"u-1","entityId":null}`),
	})
	log, ctx := logged(c), context.Background()
	got, err := c.ReadAgents(ctx, byID("u-1"))
	if err != nil || len(got) != 5 {
		t.Fatalf("%+v %v", got, err)
	}
	type repository = workspaces.Repository
	if a := got[0]; a.Item != "x-1" || a.Repository != (repository{ProjectSlug: "x", Name: "x-x"}) || len(a.Branches) != 3 ||
		a.Branches[0].Repository != (repository{ProjectSlug: "y", Name: "api"}) || a.Branches[1].Repository != (repository{Gone: true}) ||
		a.Branches[2].Repository != (repository{}) {
		t.Errorf("%+v", a)
	}
	if a := got[1]; a.Item != "X-1" || a.Repository != (repository{Name: "x-x"}) {
		t.Errorf("from before the slug: %+v", a)
	}
	if a := got[2]; a.Item != "" || a.EntityID != nil || a.Repository != (repository{}) {
		t.Errorf("with technical ids alone: %+v", a)
	}
	if a := got[3]; a.Repository != (repository{Gone: true}) {
		t.Errorf("gone: %+v", a)
	}

	item := workspaces.Item{ID: "u-1", QualifiedID: "x-1"}
	var names []string
	for _, a := range workspaces.ByItem(c.Log, got, workspaces.Item{ID: "u-9", QualifiedID: "x-9"}, item)["u-1"] {
		names = append(names, a.AgentID)
	}
	if strings.Join(names, " ") != "both readable" {
		t.Errorf("the item's agents: %v", names)
	}
	if n := strings.Count(log.String(), "works on none of the items"); n != 3 {
		t.Errorf("%d agents of no asked item were said:\n%s", n, log)
	}

	if on, err := workspaces.OnItem(nil, got, item); len(on) != 2 || err == nil || !strings.Contains(err.Error(), "3 agents for work item x-1") {
		t.Errorf("%+v %v", on, err)
	}
	if on, err := workspaces.OnItem(nil, got[:2], item); len(on) != 2 || err != nil {
		t.Errorf("%+v %v", on, err)
	}

	// An item whose qualified id could not be read has no agent told to be its
	// own, which is an error and not "no agent".
	if on, err := workspaces.OnItem(nil, got[:2], workspaces.Item{ID: "u-1"}); len(on) != 0 || err == nil {
		t.Errorf("%+v %v", on, err)
	}
	if got := c.WorkOf(ctx, "null"); got != "" {
		t.Error(got)
	}
	if n := strings.Count(log.String(), "without an id"); n != 1 {
		t.Errorf("an agent without an id is said %d times", n)
	}
}

// An item without a qualified id is nobody's by an empty name.
func TestItemIs(t *testing.T) {
	for _, c := range []struct {
		item  workspaces.Item
		named string
		want  bool
	}{
		{workspaces.Item{ID: "u", QualifiedID: "x-1"}, "x-1", true},
		{workspaces.Item{ID: "u", QualifiedID: "x-1"}, "X-1", true},
		{workspaces.Item{ID: "u", QualifiedID: "x-1"}, "u", false},
		{workspaces.Item{ID: "u", QualifiedID: "x-1"}, "x-11", false},
		{workspaces.Item{ID: "u", QualifiedID: "x-1"}, "", false},
		{workspaces.Item{ID: "u"}, "", false},
		{workspaces.Item{ID: "u"}, "x-1", false},
		{workspaces.Item{}, "", false},
	} {
		if got := c.item.Is(c.named); got != c.want {
			t.Errorf("%+v is %q: %v", c.item, c.named, got)
		}
	}
}

// Each item is asked for by one name and once, so its agents come once, and no
// request names more items than qits-workspaces takes.
func TestItemsAreAskedForByTheirQualifiedIDs(t *testing.T) {
	var asked [][]string
	c := (&fake{}).client(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /workspaces/api/agent-dispatches/references": func(w http.ResponseWriter, r *http.Request) {
			asked = append(asked, r.URL.Query()["workId"])
			answer(200, `{"entries":[]}`)(w, r)
		},
	})
	ctx := context.Background()
	first := workspaces.Item{ID: "u-1", QualifiedID: "x-1"}
	if _, err := c.ReadAgents(ctx, []workspaces.Item{first, {ID: "u-12", QualifiedID: "x-12"}, first, {ID: "u-1"},
		{ID: "u-ci", QualifiedID: "x-ci-1"}, {ID: "u-9"}, {}}); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || strings.Join(asked[0], " ") != "x-1 x-12 x-ci-1 u-9" {
		t.Fatalf("asked %v", asked)
	}
	asked = nil
	var many []workspaces.Item
	for i := range 120 {
		many = append(many, workspaces.Item{ID: fmt.Sprintf("u-%d", i), QualifiedID: fmt.Sprintf("x-%d", i)})
	}
	if _, err := c.ReadAgents(ctx, append(many, many...)); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 3 || len(asked[0]) != 50 || len(asked[1]) != 50 || len(asked[2]) != 20 {
		t.Fatalf("%d requests", len(asked))
	}
}

// A turn names the item by its qualified id. qits-workspaces says 404 for an
// item it cannot find: that is not the answer that no agent works on it.
func TestATurnNamesTheItem(t *testing.T) {
	f := &fake{}
	reply := answer(200, `{"agentId":"a","delivered":true}`)
	c := f.client(t, map[string]func(http.ResponseWriter, *http.Request){
		"POST /workspaces/api/agent-dispatches/delivery": func(w http.ResponseWriter, r *http.Request) { reply(w, r) },
	})
	item := workspaces.Item{ID: "u-1", QualifiedID: "x-1"}
	if got := c.Turn(context.Background(), item, "go"); !got.Spoken() || !strings.HasSuffix(f.seen[0], `{"workId":"x-1","text":"go","compactFirst":false}`) {
		t.Fatalf("%+v, sent %v", got, f.seen)
	}
	for _, status := range []int{400, 404, 409, 503} {
		reply = answer(status, `{"message":"Work item not found: x-1"}`)
		if got := c.Turn(context.Background(), item, "go"); got.Outcome != workspaces.CouldNot {
			t.Errorf("%d reads as %+v", status, got)
		}
	}
}
