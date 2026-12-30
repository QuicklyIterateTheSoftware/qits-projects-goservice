package work_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/imagetype"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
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
	if made["slug"] != "scope" || made["position"] != 0.0 || made["version"] != 0.0 ||
		made["size"] != 3.0 || made["large"] != false || made["attachmentId"] == "" {
		t.Fatalf("%v", made)
	}
	attID := made["attachmentId"].(string)
	// Backing attachment is visible in attachments API and cannot be deleted directly (409).
	attMeta := f.must(200, "GET", "/work/"+qid+"/attachments/"+attID, f.admin, nil)
	if attMeta["filename"] != "scope.md" || attMeta["mimeType"] != "text/markdown" || attMeta["size"] != 3.0 {
		t.Fatalf("backing attachment: %v", attMeta)
	}
	f.refused(409, "This attachment backs a dossier page; delete the dossier page instead.",
		"DELETE", "/work/"+qid+"/attachments/"+attID, f.admin, nil)
	f.must(201, "POST", d, f.admin, map[string]any{"title": "Scope"})
	f.must(201, "POST", d, f.admin, map[string]any{"title": "!!!"})
	list := f.must(200, "GET", d, f.admin, nil)["pages"]
	if got := pageIDs(list); !strings.HasPrefix(got, "scope@0,scope-2@1,page-") {
		t.Fatal(got)
	}
	// includeBody=false omits body while returning size, large, and attachmentId.
	metaList := f.must(200, "GET", d+"?includeBody=false", f.admin, nil)["pages"].([]any)
	firstMeta := metaList[0].(map[string]any)
	if _, hasBody := firstMeta["body"]; hasBody || firstMeta["size"] != 3.0 || firstMeta["large"] != false || firstMeta["attachmentId"] != attID {
		t.Fatalf("includeBody=false: %v", firstMeta)
	}
	if p := f.must(200, "GET", d+"/"+made["id"].(string), f.admin, nil); p["title"] != "Scope" || p["body"] != "In." || p["attachmentId"] != attID {
		t.Fatalf("%v", p)
	}
	f.refused(404, "Dossier page not found: nope", "GET", d+"/nope", f.admin, nil)

	// A write carries the version it read.
	f.refused(400, "A write to a dossier page must carry its version.", "PUT", d+"/scope", f.admin, map[string]any{"body": "x"})
	f.refused(400, "A write to a dossier page must carry its version.", "PUT", d+"/scope", f.admin, nil)
	f.refused(400, "version must be a whole number", "PUT", d+"/scope", f.admin, map[string]any{"version": "x"})
	f.refused(400, "title is required", "PUT", d+"/scope", f.admin, map[string]any{"title": " ", "version": 0})
	put := f.must(200, "PUT", d+"/scope", f.admin, map[string]any{"title": "Scope now", "body": "New.", "version": 0})
	if put["version"] != 1.0 || put["slug"] != "scope" || put["title"] != "Scope now" || put["size"] != 4.0 || put["attachmentId"] != attID {
		t.Fatalf("%v", put)
	}
	// Updating body keeps attachmentId stable and updates entity_attachment in place.
	_, rawContent := f.rawGet("/work/"+qid+"/attachments/"+attID+"/content", f.admin)
	if string(rawContent) != "New." {
		t.Fatalf("attachment content = %q, want New.", rawContent)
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

	// A delete closes the gap and removes the backing attachment.
	if out := f.must(200, "DELETE", d+"/scope", f.admin, nil); out["success"] != true {
		t.Fatalf("%v", out)
	}
	if code, _ := f.call("GET", "/work/"+qid+"/attachments/"+attID, f.admin, nil); code != 404 {
		t.Fatalf("backing attachment still present after page delete: %d", code)
	}
	// Large page (> 64 KiB) sets large=true.
	bigBody := strings.Repeat("x", work.AttachmentLargeBytes+1)
	bigPage := f.must(201, "POST", d, f.admin, map[string]any{"title": "Big", "body": bigBody})
	if bigPage["large"] != true || int(bigPage["size"].(float64)) != len(bigBody) {
		t.Fatalf("large page: %v", bigPage)
	}
	f.must(200, "DELETE", d+"/big", f.admin, nil)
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

// figures is the refinement rooms of the tests: one sketch or design for one item.
type figures struct {
	epic, id, label, mime string
	data                  []byte
}

func (f *figures) Figure(_ context.Context, epicID, sourceID, kind string) (app.Figure, error) {
	if epicID == f.epic && sourceID == f.id {
		mime := f.mime
		if mime == "" {
			mime = "image/png"
		}
		data := f.data
		if data == nil {
			data = tinyPNG
		}
		return app.Figure{ID: f.id, MimeType: mime, Label: f.label, Bytes: data}, nil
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
	url := "https://projects.qits.example.test/projects/api/work/alpha-1/attachments/sketch-1/content"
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

	// A feature has no dossier, so dossier-assets refuses with 404.
	feature := f.child(qid, "F", nil)
	f.refused(404, "A feature has no dossier: "+feature["qualifiedId"].(string), "GET",
		"/work/"+feature["qualifiedId"].(string)+"/dossier-assets", f.admin, nil)

	// Tickets also support inlining and listing figures (qits-5883).
	ticket := f.ticket("alpha", "Bug")
	tQid := ticket["qualifiedId"].(string)
	tFig := &figures{epic: f.idOf(ticket), id: "design-1", label: "Mockup", mime: "text/html", data: []byte("<p>hi</p>")}
	f.env.Deps.Figures = tFig
	tInlined := f.must(200, "POST", "/work/"+tQid+"/dossier-assets", f.admin, map[string]any{"sourceId": "design-1", "kind": "DESIGN"})
	tURL := "https://projects.qits.example.test/projects/api/work/" + tQid + "/attachments/design-1/content"
	if tInlined["url"] != tURL || tInlined["kind"] != "DESIGN" {
		t.Fatalf("ticket inline: %v", tInlined)
	}
	// Non-raster HTML figure serves as sandboxed download via compatibility alias.
	resHTML := get(t, f, api+"/work/"+tQid+"/dossier-assets/design-1/content")
	htmlBody, _ := io.ReadAll(resHTML.Body)
	resHTML.Body.Close()
	if resHTML.StatusCode != 200 || string(htmlBody) != "<p>hi</p>" ||
		!strings.HasPrefix(resHTML.Header.Get("Content-Disposition"), "attachment;") ||
		resHTML.Header.Get("Content-Security-Policy") != "sandbox; default-src 'none'" ||
		resHTML.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("HTML figure alias: %d %v %s", resHTML.StatusCode, resHTML.Header, htmlBody)
	}
	// Restore epic figures fake.
	f.env.Deps.Figures = fig

	// Upload a regular attachment to the epic and link both the figure and the regular attachment.
	regAtt := f.must(201, "POST", "/work/"+qid+"/attachments", f.admin, map[string]any{
		"filename": "notes.txt", "mimeType": "text/plain",
		"dataBase64": base64.StdEncoding.EncodeToString([]byte("keep me")),
	})
	regID := regAtt["id"].(string)
	regURL := "/projects/api/work/" + qid + "/attachments/" + regID + "/content"

	// A page references the figure and the regular attachment; the list names the page.
	d := "/work/" + qid + "/dossier"
	page := f.must(201, "POST", d, f.admin, map[string]any{
		"title": "Flow",
		"body":  "![f](" + url + ") ![g](/epics/other/dossier-assets/sketch-1/content) ![h](/epics/" + fig.epic + "/dossier-assets/ghost/content) [notes](" + regURL + ")",
	})
	list := f.must(200, "GET", a, f.admin, nil)["assets"].([]any)
	if len(list) != 1 || fmt.Sprint(list[0].(map[string]any)["pageIds"]) != "["+page["id"].(string)+"]" {
		t.Fatalf("%v", list)
	}
	// The content via compatibility alias, sandboxed inline for raster PNG.
	res := get(t, f, api+a+"/sketch-1/content")
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !bytes.Equal(body, tinyPNG) || res.Header.Get("Content-Type") != "image/png" ||
		res.Header.Get("Content-Security-Policy") != imagetype.SandboxCSP ||
		res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("Cache-Control") != "private, max-age=300" ||
		!strings.HasPrefix(res.Header.Get("Content-Disposition"), "inline;") {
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

	// Rewriting the body without the references deletes the inlined figure,
	// while the regular attachment (dossier_kind IS NULL) is NEVER auto-deleted.
	f.must(200, "PUT", d+"/flow", f.admin, map[string]any{"body": "gone", "version": 0})
	if list := f.must(200, "GET", a, f.admin, nil)["assets"].([]any); len(list) != 0 {
		t.Fatalf("a borrowed reference pins the figure: %v", list)
	}
	if kept := f.must(200, "GET", "/work/"+qid+"/attachments/"+regID, f.admin, nil); kept["filename"] != "notes.txt" {
		t.Fatalf("regular attachment was auto-deleted: %v", kept)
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
