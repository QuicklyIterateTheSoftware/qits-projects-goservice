package guide_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/auth"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestRender(t *testing.T) {
	ws := guide.Variants[0]
	md := guide.Render(ws, "")
	// The Java service's answer, as its golden master records it.
	if h := guide.Hash(md); h != "4923bc3666730cf8" {
		t.Fatalf("workstation hash: %s", h)
	}
	if strings.Contains(md, "# Development flow") {
		t.Fatal("the workstation guide carries the flow")
	}
	if !strings.Contains(guide.Render(ws, " example.test "), "example.test") || strings.Contains(guide.Render(ws, "example.test"), "<domain>") {
		t.Fatal("the domain is not filled in")
	}
	for _, v := range guide.Variants[1:] {
		md := guide.Render(v, "")
		if !strings.HasSuffix(md, "\n") || !strings.Contains(md, "# Development flow") {
			t.Errorf("%s: no flow", v.Name)
		}
		if brief := strings.Contains(md, "## Your brief"); brief != (v.Name == "agent" || v.Name == "desk") {
			t.Errorf("%s: brief %v", v.Name, brief)
		}
	}
}

func TestHandlers(t *testing.T) {
	idp := testkit.NewIdp(t)
	d := &app.Deps{}
	mux := http.NewServeMux()
	for k, h := range guide.Handlers(d) {
		mux.Handle(k, idp.Validator().Middleware()(h))
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	get := func(path, bearer string) (int, map[string]any) {
		req, _ := http.NewRequest("GET", srv.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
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
		{"named", idp.Mint(t, "qits:agent"), "?for=%20Desk%20", "desk", false},
	} {
		code, out := get("/projects/api/guide"+c.path, c.bearer)
		if code != 200 || out["variant"] != c.want || out["detected"] != c.detect || out["hash"] == "" {
			t.Errorf("%s: %d %v %v", c.name, code, out["variant"], out["detected"])
		}
	}
	code, out := get("/projects/api/guide?for=robot", idp.Mint(t, auth.RoleSystem))
	if code != 400 || out["message"] != "Unknown guide variant: robot (known: workstation, agent, desk, refinement, project-agent)" {
		t.Fatalf("unknown: %d %v", code, out)
	}
	code, out = get("/projects/api/guide/variants", idp.Mint(t, "qits:agent"))
	if vs, _ := out["variants"].([]any); code != 200 || len(vs) != 5 {
		t.Fatalf("variants: %d %v", code, out)
	}
}
