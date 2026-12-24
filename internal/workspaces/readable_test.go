package workspaces_test

import (
	"bytes"
	"context"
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

// An agent is known by the qualified id of its item and by the names of its
// repositories. A row that lacks one is known by the technical id, and each
// agent and each repository without a name is said once.
func TestAgentsAreReadByTheirReadableNames(t *testing.T) {
	c := (&fake{}).client(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /workspaces/api/agent-dispatches/references": answer(200, `{"entries":[
			{"agent":{"agentId":"both","workId":"u-1","entityId":"x-1","repositoryId":"r-1","repositoryName":"x-x",
				"branches":[{"branch":"ticket/x-1","repositoryId":"r-2","repositoryName":"api"},{"branch":"ticket/x-1","repositoryId":"r-gone"}]}},
			{"agent":{"agentId":"readable","entityId":"x-1","repositoryName":"x-x","branches":[{"branch":"b","repositoryName":"api"}]}},
			{"agent":{"agentId":"null","workId":"u-1","entityId":null,"repositoryId":"r-1","repositoryName":"x-x"}},
			{"agent":{"agentId":"other","workId":"u-1","entityId":"x-2"}},
			{"agent":{"agentId":"nobody"}},
			{"agent":{"workId":"u-1","entityId":"x-1"}}]}`),
		"GET /workspaces/api/agents":      answer(200, `{"agents":[{"agentId":"null","workId":"u-1","entityId":null},{"agentId":"fox","workId":"","entityId":null,"name":"fox"}]}`),
		"GET /workspaces/api/agents/null": answer(200, `{"agentId":"null","workId":"u-1","entityId":null}`),
	})
	log, ctx := logged(c), context.Background()
	got, err := c.ReadAgents(ctx, []string{"u-1"})
	if err != nil || len(got) != 5 {
		t.Fatalf("%+v %v", got, err)
	}
	if a := got[0]; a.Item != "x-1" || a.Repository != (workspaces.Repository{Name: "x-x", ID: "r-1"}) ||
		a.Branches[0].Repository.Name != "api" || a.Branches[1].Repository != (workspaces.Repository{ID: "r-gone"}) {
		t.Errorf("%+v", a)
	}
	if a := got[1]; a.Item != "x-1" || a.Repository.Name != "x-x" || a.Branches[0].Repository.Name != "api" {
		t.Errorf("without technical ids: %+v", a)
	}
	if a := got[2]; a.Item != "u-1" || a.EntityID != nil {
		t.Errorf("without an entityId: %+v", a)
	}

	item := workspaces.Item{ID: "u-1", QualifiedID: "x-1"}
	var names []string
	for _, a := range workspaces.ByItem(c.Log, got, workspaces.Item{ID: "u-9", QualifiedID: "x-9"}, item)["u-1"] {
		names = append(names, a.AgentID)
	}
	if strings.Join(names, " ") != "both readable null" {
		t.Errorf("the item's agents: %v", names)
	}
	if n := strings.Count(log.String(), "works on none of the items"); n != 2 {
		t.Errorf("%d agents of no asked item were said:\n%s", n, log)
	}

	if on, err := workspaces.OnItem(nil, got, item); len(on) != 3 || err == nil || !strings.Contains(err.Error(), "2 agents for work item x-1") {
		t.Errorf("%+v %v", on, err)
	}
	if on, err := workspaces.OnItem(nil, got[:3], item); len(on) != 3 || err != nil {
		t.Errorf("%+v %v", on, err)
	}

	// The next reads say nothing again.
	if _, err := c.ReadAgents(ctx, []string{"u-1"}); err != nil {
		t.Fatal(err)
	}
	live, err := c.LiveAgents(ctx, "x")
	if err != nil || len(live) != 2 || live[0].Item != "u-1" || live[1].Item != "" {
		t.Fatalf("%+v %v", live, err)
	}
	if a, err := c.AgentByID(ctx, "null"); err != nil || a.Item != "u-1" {
		t.Fatalf("%+v %v", a, err)
	}
	if got := c.WorkOf(ctx, "null"); got != "u-1" {
		t.Fatal(got)
	}
	for said, want := range map[string]int{"names no qualified id": 1, "names no repository name": 1, "without an id": 2} {
		if n := strings.Count(log.String(), said); n != want {
			t.Errorf("%q is said %d times, not %d:\n%s", said, n, want, log)
		}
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
		{workspaces.Item{ID: "u", QualifiedID: "x-1"}, "u", true},
		{workspaces.Item{ID: "u", QualifiedID: "x-1"}, "x-11", false},
		{workspaces.Item{ID: "u", QualifiedID: "x-1"}, "", false},
		{workspaces.Item{ID: "u"}, "", false},
		{workspaces.Item{}, "", false},
	} {
		if got := c.item.Is(c.named); got != c.want {
			t.Errorf("%+v is %q: %v", c.item, c.named, got)
		}
	}
}
