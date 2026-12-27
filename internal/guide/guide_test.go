package guide_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/auth"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentdefaults"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

func TestMain(m *testing.M) { testkit.Main(m) }

var bg = context.Background()

func TestRender(t *testing.T) {
	env := testkit.Start(t)
	s := agentconfig.Service{D: env.Deps}
	render := func(v guide.Variant, domain string) string {
		t.Helper()
		md, err := guide.Render(bg, s, v, domain, false)
		if err != nil {
			t.Fatal(err)
		}
		return md
	}
	ws := guide.Variants[0]
	md := render(ws, "")
	// The Java service's answer as its golden master records it was b105ea5defd1ced6; qits-3967
	// moved the workstation guide off the removed `qits ci` commands; qits-4042 told the main
	// session to stop subagents that only wait; qits-5418 took --project off the desk's commands;
	// qits-5423 has each phase done by a new subagent, and one desk.
	if h := guide.Hash(md); h != "a78aa463ae1f6fde" {
		t.Fatalf("workstation hash: %s", h)
	}
	if strings.Contains(md, "# Development flow") {
		t.Fatal("the workstation guide carries the flow")
	}
	if !strings.Contains(render(ws, " example.test "), "example.test") || strings.Contains(render(ws, "example.test"), "<domain>") {
		t.Fatal("the domain is not filled in")
	}
	for _, v := range guide.Variants[1:] {
		md := render(v, "")
		if !strings.HasSuffix(md, "\n") || !strings.Contains(md, "# Development flow") {
			t.Errorf("%s: no flow", v.Name)
		}
		// The room's holder, project.work, ships both prompts blank, so it carries no brief.
		if brief := strings.Contains(md, "## Your brief"); brief != (v.Name == "agent" || v.Name == "desk") {
			t.Errorf("%s: brief %v", v.Name, brief)
		}
	}
	// The brief is the holder's live prompt, the parts are the stored guide rows.
	desk := agentdefaults.Shipped(agentdefaults.ProjectDelivery)
	desk.SystemPrompt = "  Deliver.  "
	if _, err := s.Save(bg, agentdefaults.ProjectDelivery, desk, nil); err != nil {
		t.Fatal(err)
	}
	flow := agentdefaults.Shipped(agentdefaults.FlowKey)
	flow.SystemPrompt = " "
	if _, err := s.Save(bg, agentdefaults.FlowKey, flow, nil); err != nil {
		t.Fatal(err)
	}
	part := agentdefaults.Shipped(agentdefaults.GuideKey("desk"))
	part.SystemPrompt = "# Desk"
	if _, err := s.Save(bg, agentdefaults.GuideKey("desk"), part, nil); err != nil {
		t.Fatal(err)
	}
	if md := render(guide.Variants[2], ""); md != "# Desk\n\n## Your brief\n\nDeliver.\n" {
		t.Fatalf("%q", md)
	}
	// A blank system prompt falls back to the initial prompt; both blank is no brief.
	desk.SystemPrompt, desk.InitialPrompt = "", ""
	if _, err := s.Save(bg, agentdefaults.ProjectDelivery, desk, nil); err != nil {
		t.Fatal(err)
	}
	if md := render(guide.Variants[2], ""); md != "# Desk\n" {
		t.Fatalf("%q", md)
	}
}

func TestADatabaseThatFailsIsAnError(t *testing.T) {
	env := testkit.Start(t)
	s := agentconfig.Service{D: env.Deps}
	env.Deps.DB.Close()
	for _, v := range guide.Variants {
		if _, err := guide.Render(bg, s, v, "", false); err == nil {
			t.Fatal(v.Name)
		}
	}
	if guide.RenderHash(bg, env.Deps, "desk") != "" {
		t.Fatal("a guide that cannot be rendered has a hash")
	}
	if code, _ := env.Call(t, "GET", "/projects/api/guide", env.Idp.Mint(t, "qits:admin"), nil); code != 500 {
		t.Fatal(code)
	}
}

func TestHandlers(t *testing.T) {
	env := testkit.Start(t)
	idp := env.Idp
	get := func(path, bearer string) (int, map[string]any) {
		code, raw := env.Call(t, "GET", path, bearer, nil)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return code, out
	}
	for _, c := range []struct {
		name   string
		bearer string
		path   string
		want   string
		detect bool
	}{
		{"person", idp.Mint(t, "qits:admin"), "", "workstation", true},
		{"desk", idp.Mint(t, "qits:desk"), "", "desk", true},
		{"room", idp.MintClaims(t, map[string]any{"entity": "qits-1"}, "qits:agent"), "", "refinement", true},
		{"project agent", idp.MintClaims(t, map[string]any{"context_kind": "project-agent"}, "qits:agent"), "", "project-agent", true},
		{"agent", idp.Mint(t, "qits:agent"), "", "agent", true},
		{"admin agent", idp.Mint(t, "qits:admin-agent"), "", "agent", true},
		{"ad-hoc agent", idp.Mint(t, "qits:agent"), "?for=adhoc", "adhoc", false},
		{"named", idp.Mint(t, "qits:agent"), "?for=%20Desk%20", "desk", false},
	} {
		code, out := get("/projects/api/guide"+c.path, c.bearer)
		if code != 200 || out["variant"] != c.want || out["detected"] != c.detect || out["hash"] == "" {
			t.Errorf("%s: %d %v %v", c.name, code, out["variant"], out["detected"])
		}
	}
	code, out := get("/projects/api/guide?for=robot", idp.Mint(t, auth.RoleSystem))
	if code != 400 || out["message"] != "Unknown guide variant: robot (known: workstation, agent, desk, refinement, project-agent, adhoc)" {
		t.Fatalf("unknown: %d %v", code, out)
	}
	code, out = get("/projects/api/guide/variants", idp.Mint(t, "qits:agent"))
	if vs, _ := out["variants"].([]any); code != 200 || len(vs) != 6 {
		t.Fatalf("variants: %d %v", code, out)
	}
}

// Only an ad-hoc agent whose own token holds the role reads about it (qits-5065).
func TestTheAdminRole(t *testing.T) {
	env := testkit.Start(t)
	get := func(variant string, roles ...string) (md, hash string) {
		t.Helper()
		code, raw := env.Call(t, "GET", "/projects/api/guide?for="+variant, env.Idp.Mint(t, roles...), nil)
		var out struct{ Markdown, Hash string }
		if err := json.Unmarshal(raw, &out); code != 200 || err != nil {
			t.Fatal(code, err)
		}
		return out.Markdown, out.Hash
	}
	const title = "\n\n## Your admin role\n\n"
	md, hash := get("adhoc", "qits:agent", "qits:admin-agent")
	if strings.Count(md, title) != 1 || strings.Index(md, title) > strings.Index(md, "# Development flow") || hash != guide.Hash(md) {
		t.Errorf("%s %s", hash, md)
	}
	plain, other := get("adhoc", "qits:agent")
	if strings.Contains(plain, title) || other == hash || strings.Replace(md, "\n\n"+agentdefaults.AdhocAdmin, "", 1) != plain {
		t.Error("the guide of a normal ad-hoc agent is not the same without that part")
	}
	if person, _ := get("adhoc", "qits:admin"); person != plain {
		t.Error("a person reads it as their own role")
	}
	if md, _ := get("agent", "qits:agent", "qits:admin-agent"); strings.Contains(md, title) {
		t.Error("it is in another guide")
	}
}

func TestRenderHash(t *testing.T) {
	env := testkit.Start(t)
	md, err := guide.Render(bg, agentconfig.Service{D: env.Deps}, guide.Variants[2], "", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := guide.RenderHash(bg, env.Deps, "desk"); got != guide.Hash(md) || got == "" {
		t.Fatal(got)
	}
	if guide.RenderHash(bg, env.Deps, "none") != "" {
		t.Fatal("an unknown variant has a hash")
	}
}

func TestThePointer(t *testing.T) {
	for got, want := range map[string]string{
		guide.Pointer("abc"): "Run qits help guide first (guide-hash abc; read it again only when the hash is new).",
		guide.Pointer(""):    "Run qits help guide first.",
		guide.Mark("abc"):    "guide abc",
		guide.Mark(""):       "",
	} {
		if got != want {
			t.Errorf("%q, not %q", got, want)
		}
	}
}

// qits-5423: a worker's token is that of the agent of one item, so qits-workspaces says which it is.
func TestAWorkerReadsTheGuideOfAgentsWithManyItems(t *testing.T) {
	env := testkit.Start(t)
	h := env.Deps.Assignees.Agents.(*testkit.Holders)
	h.AddAgent(workspaces.LiveAgent{Name: "worker-1", Kind: workspaces.KindWorker})
	guideOf := func(agent string) (int, any) {
		token := env.Idp.MintClaims(t, map[string]any{"context_kind": "workspace", "agent": testkit.HolderID(agent)}, "qits:agent")
		code, raw := env.Call(t, "GET", "/projects/api/guide", token, nil)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return code, out["variant"]
	}
	for agent, want := range map[string]string{"worker-1": "project-agent", "ada": "agent", "unknown": "agent"} {
		if code, v := guideOf(agent); code != 200 || v != want {
			t.Errorf("%s: %d %v", agent, code, v)
		}
	}
	h.Fail(nil, errors.New("down"))
	if code, v := guideOf("ada"); code != 200 || v != "agent" {
		t.Errorf("without the queue: %d %v", code, v)
	}
	if _, err := env.Deps.DB.Exec(bg, "insert into work_queue_setting (mode, per_worker, new_worker_at, workers_per_workspace, changed_by, changed_by_name, changed_at) values ('ON', 10, 5, 1, 'x', 'x', now())"); err != nil {
		t.Fatal(err)
	}
	if code, _ := guideOf("worker-1"); code != 503 {
		t.Errorf("the kind is not known: %d", code)
	}
}

// The desk writes no code, so its guide goes without the parts of the flow about that.
func TestTheDeskReadsNothingAboutWritingGo(t *testing.T) {
	env := testkit.Start(t)
	for _, v := range guide.Variants[1:] {
		md, err := guide.Render(bg, agentconfig.Service{D: env.Deps}, v, "", false)
		if err != nil {
			t.Fatal(err)
		}
		for _, title := range []string{"Go repositories", "Go services on Postgres", "See what a program you start does",
			"Calls to the outside go through the egress proxy"} {
			if got := strings.Contains(md, "\n## "+title+"\n"); got == (v.Name == "desk") {
				t.Errorf("%s: %q: %v", v.Name, title, got)
			}
		}
		if !strings.Contains(md, "\n## The gate\n") || !strings.Contains(md, "\n## Transition when the phase is done\n") {
			t.Errorf("%s: the flow is cut", v.Name)
		}
	}
}
