package work_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
)

func pageIDs(list any) string {
	var out []string
	for _, p := range list.([]any) {
		m := p.(map[string]any)
		out = append(out, fmt.Sprintf("%s@%v", m["slug"], m["position"]))
	}
	return strings.Join(out, ",")
}

func TestDossierPages(t *testing.T) {
	f := setup(t)
	epic := f.epic("alpha", "Export")
	qid := epic["qualifiedId"].(string)
	d := "/work/" + qid + "/dossier"
	made := f.must(201, "POST", d, f.admin, map[string]any{"title": "Scope", "body": "In."})
	if made["slug"] != "scope" || made["position"] != 0.0 || made["version"] != 0.0 {
		t.Fatalf("%v", made)
	}
	f.must(201, "POST", d, f.admin, map[string]any{"title": "Scope"})
	f.must(201, "POST", d, f.admin, map[string]any{"title": "!!!"})
	list := f.must(200, "GET", d, f.admin, nil)["pages"]
	if got := pageIDs(list); !strings.HasPrefix(got, "scope@0,scope-2@1,page-") {
		t.Fatal(got)
	}
	if p := f.must(200, "GET", d+"/"+made["id"].(string), f.admin, nil); p["title"] != "Scope" {
		t.Fatalf("%v", p)
	}
	f.refused(404, "Dossier page not found: nope", "GET", d+"/nope", f.admin, nil)

	// A write carries the version it read.
	f.refused(400, "A write to a dossier page must carry its version.", "PUT", d+"/scope", f.admin, map[string]any{"body": "x"})
	f.refused(400, "A write to a dossier page must carry its version.", "PUT", d+"/scope", f.admin, nil)
	f.refused(400, "version must be a whole number", "PUT", d+"/scope", f.admin, map[string]any{"version": "x"})
	f.refused(400, "title is required", "PUT", d+"/scope", f.admin, map[string]any{"title": " ", "version": 0})
	put := f.must(200, "PUT", d+"/scope", f.admin, map[string]any{"title": "Scope now", "body": "New.", "version": 0})
	if put["version"] != 1.0 || put["slug"] != "scope" || put["title"] != "Scope now" {
		t.Fatalf("%v", put)
	}
	code, raw := f.env.Call(t, "PUT", api+d+"/scope", f.admin, map[string]any{"body": "y", "version": 0})
	if code != 409 || keys(raw)[0] != "message" || !strings.Contains(string(raw), `"current":{"id":"`+made["id"].(string)) ||
		!strings.Contains(string(raw), "This page was written since you read it (version 1, you sent 0).") {
		t.Fatalf("%d %s", code, raw)
	}

	// Moves.
	f.refused(400, "A position cannot be negative: -1", "POST", d+"/scope/move", f.admin, map[string]any{"position": -1})
	f.refused(400, "position must be a whole number", "POST", d+"/scope/move", f.admin, map[string]any{"position": 1.5})
	moved := f.must(200, "POST", d+"/scope/move", f.admin, map[string]any{"position": 9})
	if moved["position"] != 2.0 || moved["version"] != 2.0 {
		t.Fatalf("%v", moved)
	}
	if got := pageIDs(f.must(200, "GET", d, f.admin, nil)["pages"]); !strings.HasPrefix(got, "scope-2@0,page-") || !strings.HasSuffix(got, "scope@2") {
		t.Fatal(got)
	}
	f.must(200, "POST", d+"/scope/move", f.admin, nil)
	if got := pageIDs(f.must(200, "GET", d, f.admin, nil)["pages"]); !strings.HasPrefix(got, "scope@0,scope-2@1,page-") {
		t.Fatal(got)
	}
	// A move to where it is takes no version.
	if same := f.must(200, "POST", d+"/scope/move", f.admin, map[string]any{"position": 0}); same["version"] != 3.0 {
		t.Fatalf("%v", same)
	}

	// A delete closes the gap.
	if out := f.must(200, "DELETE", d+"/scope", f.admin, nil); out["success"] != true {
		t.Fatalf("%v", out)
	}
	if got := pageIDs(f.must(200, "GET", d, f.admin, nil)["pages"]); !strings.HasPrefix(got, "scope-2@0,page-") {
		t.Fatal(got)
	}
	audit := f.must(200, "GET", "/work/"+qid+"/audit", f.admin, nil)
	if !strings.Contains(fmt.Sprint(audit), "DOSSIER_PAGE") {
		t.Fatalf("%v", audit)
	}

	// The scope freezes past REPORTED.
	f.set(f.idOf(epic), "status", "REFINED")
	frozen := "The scope of epic " + f.name(f.idOf(epic)) + " is frozen: it is REFINED, and scope is editable only at REPORTED." +
		" Move the epic back to REPORTED to reopen its scope."
	f.refused(409, frozen, "POST", d, f.admin, map[string]any{"title": "Late"})
	f.refused(409, frozen, "PUT", d+"/scope-2", f.admin, map[string]any{"version": 0})
	f.refused(409, frozen, "POST", d+"/scope-2/move", f.admin, nil)
	f.refused(409, frozen, "DELETE", d+"/scope-2", f.admin, nil)
}

func TestDossierRefusals(t *testing.T) {
	f := setup(t)
	ticket := f.ticket("alpha", "Bug")
	d := "/work/" + ticket["qualifiedId"].(string) + "/dossier"
	f.must(201, "POST", d, f.admin, map[string]any{"title": "Repro", "body": "1."})
	// A ticket's dossier is written at any status; its pages hold no figure.
	f.set(f.idOf(ticket), "status", "DONE")
	f.must(200, "PUT", d+"/repro", f.admin, map[string]any{"body": "![x](/epics/e/dossier-assets/a/content)", "version": 0})

	code, raw := f.env.Call(t, "POST", api+d, f.admin, map[string]any{"title": " "})
	if code != 400 || !strings.Contains(string(raw), `"field":"create.request.title"`) {
		t.Fatalf("%d %s", code, raw)
	}
	f.refused(400, "The request body is not a JSON object.", "POST", d, f.admin, json.RawMessage(`[1]`))
	f.refused(404, "Entity not found: alpha-99", "GET", "/work/alpha-99/dossier", f.admin, nil)
	for _, m := range []string{"POST", "DELETE"} {
		path := "/work/alpha-99/dossier"
		if m == "DELETE" {
			path += "/x"
		}
		f.refused(404, "Entity not found: alpha-99", m, path, f.admin, map[string]any{"title": "x"})
	}
	f.refused(404, "Entity not found: alpha-99", "PUT", "/work/alpha-99/dossier/x", f.admin, map[string]any{"version": 0})
	f.refused(404, "Entity not found: alpha-99", "POST", "/work/alpha-99/dossier/x/move", f.admin, nil)
	f.refused(404, "Entity not found: alpha-99", "GET", "/work/alpha-99/dossier/x", f.admin, nil)
	f.refused(404, "Entity not found: alpha-99", "GET", "/work/alpha-99/dossier-assets", f.admin, nil)
	f.refused(404, "Entity not found: alpha-99", "POST", "/work/alpha-99/dossier-assets", f.admin, map[string]any{"sourceId": "s", "kind": "IMAGE"})
	f.refused(400, "The request body is not a JSON object.", "PUT", d+"/repro", f.admin, json.RawMessage(`1`))
	f.refused(400, "The request body is not a JSON object.", "POST", d+"/repro/move", f.admin, json.RawMessage(`1`))
	f.refused(400, "The request body is not a JSON object.", "POST", "/work/alpha-1/dossier-assets", f.admin, json.RawMessage(`1`))
	// A ticket's page is found by its id too.
	byID := f.must(200, "GET", d, f.admin, nil)["pages"].([]any)[0].(map[string]any)["id"].(string)
	if p := f.must(200, "GET", d+"/"+byID, f.admin, nil); p["slug"] != "repro" {
		t.Fatalf("%v", p)
	}
	epic := f.epic("alpha", "E")
	feature := f.child(epic["qualifiedId"].(string), "F", nil)
	f.refused(404, "A feature has no dossier: "+feature["qualifiedId"].(string), "GET", "/work/"+feature["qualifiedId"].(string)+"/dossier", f.admin, nil)
	other := f.env.Idp.MintClaims(t, map[string]any{"project": "p-beta"}, "qits:agent")
	f.refused(403, "An agent may write only the entities of its own project.", "POST", d, other, map[string]any{"title": "x"})
	f.refused(403, "An agent may write only the entities of its own project.", "DELETE", d+"/repro", other, nil)
	f.refused(404, "Dossier page not found: nope", "DELETE", d+"/nope", f.admin, nil)
	// A page of another owner is not found by its id.
	ep := f.must(201, "POST", "/work/"+epic["qualifiedId"].(string)+"/dossier", f.admin, map[string]any{"title": "Other"})
	f.refused(404, "Dossier page not found: "+ep["id"].(string), "GET", d+"/"+ep["id"].(string), f.admin, nil)
}

// figures is the refinement rooms of the tests: one sketch for one epic.
type figures struct{ epic, id, label string }

func (f *figures) Figure(_ context.Context, epicID, sourceID, _ string) (app.Figure, error) {
	if epicID == f.epic && sourceID == f.id {
		return app.Figure{ID: f.id, MimeType: "image/png", Label: f.label, Bytes: []byte("PNG")}, nil
	}
	return app.NoFigures{}.Figure(context.Background(), epicID, sourceID, "")
}

func TestDossierFigures(t *testing.T) {
	f := setup(t)
	fig := &figures{id: "sketch-1", label: "Flow [v2]"}
	f.env.Deps.Figures = fig
	epic := f.epic("alpha", "Export")
	fig.epic = f.idOf(epic)
	qid := epic["qualifiedId"].(string)
	a := "/work/" + qid + "/dossier-assets"
	inlined := f.must(200, "POST", a, f.admin, map[string]any{"sourceId": "sketch-1", "kind": "image"})
	url := "https://projects.qits.example.test/projects/api/work/alpha-1/dossier-assets/sketch-1/content"
	if inlined["id"] != "sketch-1" || inlined["kind"] != "IMAGE" || inlined["url"] != url || inlined["markdown"] != `![Flow \[v2\]](`+url+")" {
		t.Fatalf("%v", inlined)
	}
	// Inlining again answers the same copy.
	fig.label = ""
	if again := f.must(200, "POST", a, f.admin, map[string]any{"sourceId": "sketch-1", "kind": "IMAGE"}); again["label"] != "Flow [v2]" ||
		again["url"] != url || again["markdown"] != inlined["markdown"] {
		t.Fatalf("%v", again)
	}
	code, raw := f.env.Call(t, "POST", api+a, f.admin, map[string]any{"sourceId": "sketch-1"})
	if code != 400 || !strings.Contains(string(raw), `"field":"inline.request.kind"`) {
		t.Fatalf("%d %s", code, raw)
	}
	f.refused(400, "A figure is either an IMAGE (from the Sketch tab) or a DESIGN.", "POST", a, f.admin, map[string]any{"sourceId": "s", "kind": "x"})
	f.refused(404, "No refinement is open for epic "+fig.epic, "POST", a, f.admin, map[string]any{"sourceId": "s", "kind": "DESIGN"})
	other := f.env.Idp.MintClaims(t, map[string]any{"project": "p-beta"}, "qits:agent")
	f.refused(403, "An agent may write only the entities of its own project.", "POST", a, other, map[string]any{"sourceId": "s", "kind": "IMAGE"})
	ticket := f.ticket("alpha", "Bug")
	f.refused(404, "A ticket's dossier inlines no figures: "+ticket["qualifiedId"].(string), "GET",
		"/work/"+ticket["qualifiedId"].(string)+"/dossier-assets", f.admin, nil)

	// A page references the figure; the list names the page.
	d := "/work/" + qid + "/dossier"
	page := f.must(201, "POST", d, f.admin, map[string]any{"title": "Flow", "body": "![f](" + url + ") ![g](/epics/other/dossier-assets/sketch-1/content) ![h](/epics/" + fig.epic + "/dossier-assets/ghost/content)"})
	list := f.must(200, "GET", a, f.admin, nil)["assets"].([]any)
	if len(list) != 1 || fmt.Sprint(list[0].(map[string]any)["pageIds"]) != "["+page["id"].(string)+"]" {
		t.Fatalf("%v", list)
	}
	// The content, sandboxed.
	res := get(t, f, api+a+"/sketch-1/content")
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || string(body) != "PNG" || res.Header.Get("Content-Type") != "image/png" ||
		res.Header.Get("Content-Security-Policy") != "sandbox; default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'" ||
		res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("Cache-Control") != "private, max-age=3600" {
		t.Fatalf("%d %v %s", res.StatusCode, res.Header, body)
	}
	f.refused(404, "No such figure: nope", "GET", a+"/nope/content", f.admin, nil)
	f.refused(404, "Entity not found: nope", "GET", "/work/nope/dossier-assets/x/content", f.admin, nil)
	// Another epic's figure is absent here, and is not copied over it.
	second := f.epic("alpha", "Second")
	fig.epic = f.idOf(second)
	f.refused(404, "No such figure: sketch-1", "GET", "/work/"+second["qualifiedId"].(string)+"/dossier-assets/sketch-1/content", f.admin, nil)
	f.refused(404, "No such figure: sketch-1", "POST", "/work/"+second["qualifiedId"].(string)+"/dossier-assets", f.admin,
		map[string]any{"sourceId": "sketch-1", "kind": "IMAGE"})

	// A page of the second epic names the first epic's figure under its own epic's URL, and an
	// unknown id. Neither is linked: a page references only its own epic's figures, so the first
	// epic's listing names only its own page, the second epic's stays empty and serving the
	// figure through the second epic stays a 404.
	d2 := "/work/" + second["qualifiedId"].(string) + "/dossier"
	foreign := f.must(201, "POST", d2, f.admin, map[string]any{"title": "Borrowed",
		"body": "![x](/epics/" + f.idOf(second) + "/dossier-assets/sketch-1/content) ![y](/epics/" + f.idOf(second) + "/dossier-assets/unknown/content)"})
	list = f.must(200, "GET", a, f.admin, nil)["assets"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["id"] != "sketch-1" || fmt.Sprint(list[0].(map[string]any)["pageIds"]) != "["+page["id"].(string)+"]" {
		t.Fatalf("a borrowed reference is linked: %v (borrowed page %v)", list, foreign["id"])
	}
	if l := f.must(200, "GET", "/work/"+second["qualifiedId"].(string)+"/dossier-assets", f.admin, nil)["assets"].([]any); len(l) != 0 {
		t.Fatalf("%v", l)
	}
	f.refused(404, "No such figure: sketch-1", "GET", "/work/"+second["qualifiedId"].(string)+"/dossier-assets/sketch-1/content", f.admin, nil)

	// Rewriting the body without the reference deletes the figure, although the borrowed page
	// still names it: that page never pinned it.
	f.must(200, "PUT", d+"/flow", f.admin, map[string]any{"body": "gone", "version": 0})
	if list := f.must(200, "GET", a, f.admin, nil)["assets"].([]any); len(list) != 0 {
		t.Fatalf("a borrowed reference pins the figure: %v", list)
	}
	f.must(200, "DELETE", d2+"/borrowed", f.admin, nil)
}

func get(t *testing.T, f *fixture, path string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("GET", f.env.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+f.admin)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}
