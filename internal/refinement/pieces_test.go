package refinement_test

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/refinement"
)

// A 1x1 PNG, and the head of a JPEG.
var (
	png, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")
	jpeg   = []byte{0xFF, 0xD8, 0xFF, 0xE0, 1, 2, 3}
)

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func TestDesigns(t *testing.T) {
	f := setup(t)
	qid := f.item("alpha", "EPIC", "e", "REPORTED")
	f.open(qid)
	base := "/refinements/1/designs"
	if list := f.must(200, "GET", base, f.admin, nil)["designs"].([]any); len(list) != 0 {
		t.Fatal(list)
	}
	f.refused(400, "A design needs a title.", "POST", base, f.admin, map[string]any{"title": " ", "html": "<p>"})
	f.refused(400, "A design needs a title.", "POST", base, f.admin, nil)
	f.refused(400, "A design needs its HTML.", "POST", base, f.admin, map[string]any{"title": "t", "html": "\n"})
	f.refused(400, "A design needs its HTML.", "POST", base, f.admin, map[string]any{"title": "t"})
	f.refused(413, "The design is larger than 4194304 bytes.", "POST", base, f.admin,
		map[string]any{"title": "t", "html": strings.Repeat("é", refinement.DesignMaxBytes/2+1)})
	f.refused(400, "The request body is not valid JSON: json: cannot unmarshal string into Go value of type refinement.newDesign",
		"POST", base, f.admin, `"x"`)

	html := "<!doctype html><p>é</p>"
	added := f.must(201, "POST", base, f.admin, map[string]any{"title": "Flow", "html": html, "sourceRoute": "/work", "truncated": true})
	if added["htmlBytes"] != float64(len(html)) || added["html"] != nil || added["version"] != 0.0 || added["createdBy"] != "dev" ||
		added["sourceRoute"] != "/work" || added["truncated"] != true || added["inUse"] != false {
		t.Fatal(added)
	}
	id := added["id"].(string)
	got := f.must(200, "GET", base+"/"+id, f.admin, nil)
	if got["html"] != html {
		t.Fatal("one design carries its HTML", got)
	}
	f.refused(404, "No such design", "GET", base+"/nope", f.admin, nil)

	f.refused(400, "A design needs a title.", "PUT", base+"/"+id, f.admin, map[string]any{"version": 0})
	f.refused(400, "A design needs its HTML.", "PUT", base+"/"+id, f.admin, map[string]any{"title": "t", "html": "", "version": 0})
	f.refused(404, "No such design", "PUT", base+"/nope", f.admin, map[string]any{"title": "t", "version": 0})
	f.refused(400, "A write to an existing design must carry its version.", "PUT", base+"/"+id, f.admin, map[string]any{"title": "t"})
	f.refused(400, "The request body is not valid JSON: unexpected end of JSON input", "PUT", base+"/"+id, f.admin, `{`)
	stale := f.refused(409, "This design was written since you read it (version 0, you sent 3).", "PUT", base+"/"+id, f.admin,
		map[string]any{"title": "t", "version": 3})
	if cur := stale["current"].(map[string]any); cur["html"] != html || cur["version"] != 0.0 || cur["title"] != "Flow" {
		t.Fatal("a stale write carries the design as it stands", stale)
	}
	renamed := f.must(200, "PUT", base+"/"+id, f.admin, map[string]any{"title": "Renamed", "version": 0, "truncated": false})
	if renamed["title"] != "Renamed" || renamed["version"] != 1.0 || renamed["truncated"] != true || renamed["sourceRoute"] != "/work" {
		t.Fatal("no html: the document, its size and its truncation stay", renamed)
	}
	rewritten := f.must(200, "PUT", base+"/"+id, f.admin, map[string]any{"title": "Renamed", "html": "<b>", "version": 1})
	if rewritten["htmlBytes"] != 3.0 || rewritten["truncated"] != false || rewritten["version"] != 2.0 {
		t.Fatal(rewritten)
	}
	if got := f.must(200, "GET", base+"/"+id, f.admin, nil); got["html"] != "<b>" {
		t.Fatal(got)
	}

	// Inlined into the epic's dossier, the design is in use.
	f.must(200, "POST", "/work/"+qid+"/dossier-assets", f.admin, map[string]any{"sourceId": id, "kind": "DESIGN"})
	list := f.must(200, "GET", base, f.admin, nil)["designs"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["inUse"] != true || list[0].(map[string]any)["html"] != nil {
		t.Fatal(list)
	}

	f.must(204, "DELETE", base+"/"+id, f.admin, nil)
	f.refused(404, "No such design", "DELETE", base+"/"+id, f.admin, nil)

	nameless := f.env.Idp.MintClaims(t, map[string]any{"sub": ""}, "qits:admin")
	if code, out := f.call("POST", base, nameless, map[string]any{"title": "t", "html": "<p>"}); code == 201 && out["createdBy"] != "unknown" {
		t.Fatal("a caller without a name writes as unknown", out)
	}
}

func TestPromptDraft(t *testing.T) {
	f := setup(t)
	f.open(f.item("alpha", "TICKET", "t", "REPORTED"))
	base := "/refinements/1/prompt-draft"
	f.refused(404, "No draft", "GET", base, f.admin, nil)
	f.refused(400, "A draft needs content.", "PUT", base, f.admin, map[string]any{"serializedPrompt": "x"})
	f.refused(413, "The draft is larger than 2097152 bytes.", "PUT", base, f.admin,
		map[string]any{"content": "{}", "serializedPrompt": strings.Repeat("x", refinement.DraftMaxBytes-1)})
	for _, bad := range []string{"{", "{} {}", "nope", "{'a':1}"} {
		f.refused(400, "The draft content is not well-formed JSON.", "PUT", base, f.admin, map[string]any{"content": bad})
	}
	f.refused(400, "The request body is not valid JSON: invalid character 'x' looking for beginning of value", "PUT", base, f.admin, `x`)
	saved := f.must(200, "PUT", base, f.admin, map[string]any{"content": " ", "serializedPrompt": "Do it."})["draft"].(map[string]any)
	if saved["promptVersion"] != 1.0 || saved["content"] != " " || saved["serializedPrompt"] != "Do it." || saved["lastRunAt"] != nil {
		t.Fatal("an empty document is Jackson's missing node, and passes", saved)
	}
	saved = f.must(200, "PUT", base, f.admin, map[string]any{"content": `{"type":"doc"}`})["draft"].(map[string]any)
	if saved["promptVersion"] != 2.0 || saved["serializedPrompt"] != nil {
		t.Fatal(saved)
	}
	if got := f.must(200, "GET", base, f.admin, nil)["draft"].(map[string]any); got["content"] != `{"type":"doc"}` {
		t.Fatal(got)
	}
	f.must(204, "DELETE", base, f.admin, nil)
	f.must(204, "DELETE", base, f.admin, nil)
	f.refused(404, "No draft", "GET", base, f.admin, nil)
}

func TestPromptAttachments(t *testing.T) {
	f := setup(t)
	qid := f.item("alpha", "EPIC", "e", "REPORTED")
	f.open(qid)
	base := "/refinements/1/prompt-attachments"
	add := func(body map[string]any) map[string]any { return f.must(201, "POST", base, f.admin, body) }
	img := func(data, source string) map[string]any {
		return map[string]any{"label": "Flow", "source": source, "dataBase64": data, "mimeType": "text/plain"}
	}
	f.refused(400, "The attachment carries no data.", "POST", base, f.admin, img(" ", "SKETCH"))
	f.refused(400, "The attachment carries no data.", "POST", base, f.admin, nil)
	for _, bad := range []string{"QQ=", "Q", "QU\nJD", "Q!==", "QQ===", "QUJD\r\n"} {
		f.refused(400, "The attachment data is not valid base64.", "POST", base, f.admin, img(bad, "SKETCH"))
	}
	f.refused(413, "The image is larger than 2097152 bytes.", "POST", base, f.admin,
		img(b64(append(png, make([]byte, refinement.AttachmentMaxBytes)...)), "SKETCH"))
	f.refused(400, "Only PNG and JPEG images can be attached.", "POST", base, f.admin, img(b64([]byte("GIF89a....")), "SKETCH"))
	f.refused(400, "Only PNG and JPEG images can be attached.", "POST", base, f.admin, img(b64([]byte{0xFF}), "SKETCH"))
	f.refused(400, "The attachment source must be SKETCH or PASTE.", "POST", base, f.admin, img(b64(png), "sketch"))
	f.refused(400, "The attachment source must be SKETCH or PASTE.", "POST", base, f.admin, map[string]any{"label": "x", "dataBase64": b64(png)})
	// A missing or blank label is refused before anything is stored (qits-3441).
	f.refused(400, "The attachment carries no label.", "POST", base, f.admin, map[string]any{"source": "SKETCH", "dataBase64": b64(png)})
	for _, blank := range []string{"", "  "} {
		f.refused(400, "The attachment carries no label.", "POST", base, f.admin,
			map[string]any{"label": blank, "source": "SKETCH", "dataBase64": b64(png)})
	}
	if got := f.must(200, "GET", base, f.admin, nil)["attachments"].([]any); len(got) != 0 {
		t.Fatal("a refused add stores nothing", got)
	}
	f.refused(400, "The request body is not valid JSON: unexpected end of JSON input", "POST", base, f.admin, `{`)

	sketch := add(img(b64(png), "SKETCH"))
	if sketch["mimeType"] != "image/png" || sketch["dataBase64"] != nil || sketch["source"] != "SKETCH" || sketch["inUse"] != false {
		t.Fatal("the type is read from the bytes, never from the body", sketch)
	}
	paste := add(img(strings.TrimRight(b64(jpeg), "="), "PASTE"))
	if paste["mimeType"] != "image/jpeg" {
		t.Fatal("padding is optional", paste)
	}
	id := sketch["id"].(string)

	res, err := http.Get(f.env.URL + api + base + "/" + id + "/content")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatal("the content needs a bearer", res.StatusCode)
	}
	req, _ := http.NewRequest("GET", f.env.URL+api+base+"/"+id+"/content", nil)
	req.Header.Set("Authorization", "Bearer "+f.admin)
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || string(body) != string(png) || res.Header.Get("Content-Type") != "image/png" ||
		res.Header.Get("Cache-Control") != "no-cache" {
		t.Fatal(res.StatusCode, res.Header)
	}
	if got := res.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options is %q", got)
	}
	if got := res.Header.Get("Content-Security-Policy"); got != "sandbox; default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'" {
		t.Errorf("Content-Security-Policy is %q", got)
	}
	f.refused(404, "No such attachment", "GET", base+"/nope/content", f.admin, nil)

	f.must(200, "POST", "/work/"+qid+"/dossier-assets", f.admin, map[string]any{"sourceId": id, "kind": "IMAGE"})
	list := f.must(200, "GET", base, f.admin, nil)["attachments"].([]any)
	if len(list) != 2 || list[0].(map[string]any)["inUse"] != true || list[0].(map[string]any)["dataBase64"] != b64(png) ||
		list[1].(map[string]any)["inUse"] != false {
		t.Fatal("the list carries the bytes and what the dossier holds", list)
	}

	f.refused(404, "No such attachment", "PUT", base+"/nope", f.admin, img(b64(png), "nonsense"))
	f.refused(400, "Only PNG and JPEG images can be attached.", "PUT", base+"/"+id, f.admin, img(b64([]byte("x")), "SKETCH"))
	f.refused(400, "The attachment source must be SKETCH or PASTE.", "PUT", base+"/"+id, f.admin, img(b64(png), "nonsense"))
	f.refused(400, "The attachment carries no label.", "PUT", base+"/"+id, f.admin, map[string]any{"source": "PASTE", "dataBase64": b64(png)})
	f.refused(400, "The attachment carries no label.", "PUT", base+"/"+id, f.admin, map[string]any{"label": " ", "source": "PASTE", "dataBase64": b64(png)})
	f.refused(400, "The request body is not valid JSON: unexpected end of JSON input", "PUT", base+"/"+id, f.admin, `{`)
	replaced := f.must(200, "PUT", base+"/"+id, f.admin, map[string]any{"label": "Flow, revised", "source": "PASTE", "dataBase64": b64(jpeg)})
	if replaced["id"] != id || replaced["createdAt"] != sketch["createdAt"] || replaced["mimeType"] != "image/jpeg" ||
		replaced["label"] != "Flow, revised" || replaced["source"] != "PASTE" {
		t.Fatal("a replace keeps the id and the creation time", replaced, sketch)
	}
	f.must(204, "DELETE", base+"/"+id, f.admin, nil)
	f.refused(404, "No such attachment", "DELETE", base+"/"+id, f.admin, nil)
}

func TestFigures(t *testing.T) {
	f := setup(t)
	figures := f.env.Deps.Sources()
	if _, err := figures.Figure(bg, "e", "x", "IMAGE"); err == nil || err.Error() != "No refinement is open for epic e" {
		t.Fatal(err)
	}
	qid := f.item("alpha", "EPIC", "e", "REPORTED")
	f.open(qid)
	sketch := f.must(201, "POST", "/refinements/1/prompt-attachments", f.admin,
		map[string]any{"label": "Flow", "source": "SKETCH", "dataBase64": b64(png)})["id"].(string)
	design := f.must(201, "POST", "/refinements/1/designs", f.admin, map[string]any{"title": "Page", "html": "<p>"})["id"].(string)
	if fig, err := figures.Figure(bg, "e", sketch, "IMAGE"); err != nil || fig.MimeType != "image/png" || fig.Label != "Flow" ||
		string(fig.Bytes) != string(png) {
		t.Fatal(fig, err)
	}
	if fig, err := figures.Figure(bg, "e", design, "DESIGN"); err != nil || fig.MimeType != "text/html" || fig.Label != "Page" ||
		string(fig.Bytes) != "<p>" {
		t.Fatal(fig, err)
	}
	if _, err := figures.Figure(bg, "e", design, "IMAGE"); err == nil || err.Error() != "No such attachment" {
		t.Fatal(err)
	}
	if _, err := figures.Figure(bg, "e", sketch, "DESIGN"); err == nil || err.Error() != "No such design" {
		t.Fatal(err)
	}
	f.env.Deps.DB.Close()
	if _, err := figures.Figure(bg, "e", sketch, "IMAGE"); err == nil {
		t.Fatal("a database that does not answer")
	}
}

// A figure a dossier page still names stays in use in the room (inUse) when
// another page lets it go, without a reference too, and the room's own
// delete takes the source alone: the dossier keeps its copy (qits-5256).
func TestAFigureAPageNamesStaysInUse(t *testing.T) {
	f := setup(t)
	qid := f.item("alpha", "EPIC", "e", "REPORTED")
	f.open(qid)
	design := f.must(201, "POST", "/refinements/1/designs", f.admin, map[string]any{"title": "Page", "html": "<p>"})["id"].(string)
	item := "/work/" + qid
	f.must(200, "POST", item+"/dossier-assets", f.admin, map[string]any{"sourceId": design, "kind": "DESIGN"})
	f.must(201, "POST", item+"/dossier", f.admin, map[string]any{"title": "One", "body": "/epics/e/dossier-assets/" + design + "/content"})
	f.must(201, "POST", item+"/dossier", f.admin,
		map[string]any{"title": "Two", "body": "https://projects.example.test/projects/api" + item + "/dossier-assets/" + design + "/content"})
	if _, err := f.env.Deps.DB.Exec(bg, "delete from dossier_page_asset using dossier_page where page_id = id and slug = 'two'"); err != nil {
		t.Fatal(err)
	}
	inUse := func() any {
		return f.must(200, "GET", "/refinements/1/designs", f.admin, nil)["designs"].([]any)[0].(map[string]any)["inUse"]
	}
	f.must(200, "DELETE", item+"/dossier/one", f.admin, nil)
	if inUse() != true {
		t.Fatal("the figure a page names is not in use")
	}
	f.must(204, "DELETE", "/refinements/1/designs/"+design, f.admin, nil)
	if list := f.must(200, "GET", item+"/dossier-assets", f.admin, nil)["assets"].([]any); len(list) != 1 {
		t.Fatal("the room's delete took the dossier's copy", list)
	}
	f.must(200, "DELETE", item+"/dossier/two", f.admin, nil)
	if list := f.must(200, "GET", item+"/dossier-assets", f.admin, nil)["assets"].([]any); len(list) != 0 {
		t.Fatal("no page names the figure any more", list)
	}
}

// A room's hints stream to its watchers, and each debounced hint that names
// a part of the room announces RefinementRoomChanged.
func TestRoomEvents(t *testing.T) {
	f := setup(t)
	f.open(f.item("alpha", "TICKET", "t", "REPORTED"))
	req, _ := http.NewRequest("GET", f.env.URL+api+"/refinements/1/events", nil)
	req.Header.Set("Authorization", "Bearer "+f.admin)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal(res.StatusCode, res.Header)
	}
	lines := bufio.NewScanner(res.Body)
	want := map[string]string{"data:process": "SESSION", "data:designs": "DESIGNS", "data:prompt-draft": "DRAFT",
		"data:prompt-attachments": "IMAGES"}
	time.Sleep(20 * time.Millisecond) // past the open's debounce window
	f.must(200, "POST", "/refinements/1/stop", f.admin, nil)
	f.must(201, "POST", "/refinements/1/designs", f.admin, map[string]any{"title": "t", "html": "<p>"})
	f.must(200, "PUT", "/refinements/1/prompt-draft", f.admin, map[string]any{"content": "{}"})
	f.must(201, "POST", "/refinements/1/prompt-attachments", f.admin, map[string]any{"label": "l", "source": "PASTE", "dataBase64": b64(png)})
	seen := map[string]bool{}
	for len(seen) < len(want) && lines.Scan() {
		if _, ok := want[lines.Text()]; ok {
			seen[lines.Text()] = true
		}
	}
	if len(seen) != len(want) {
		t.Fatal(seen)
	}
	kinds := map[string]bool{}
	for deadline := time.Now().Add(5 * time.Second); len(kinds) < 5 && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		for _, e := range f.events(0) {
			kinds[e["kind"].(string)] = true
		}
	}
	for _, k := range []string{"ROOM", "SESSION", "DESIGNS", "DRAFT", "IMAGES"} {
		if !kinds[k] {
			t.Errorf("no %s announced: %v", k, kinds)
		}
	}
	// A topic that names no part of the room, a key that is no room, and a room that is gone announce nothing.
	before := len(f.events(0))
	hub := f.env.Deps.RoomHints
	hub.Hint("1", "git-status")
	hub.Hint("x", "process")
	hub.Hint("99", "process")
	time.Sleep(50 * time.Millisecond)
	if after := len(f.events(0)); after != before {
		t.Fatal(fmt.Sprint(before, " ", after))
	}
}

// An agent whose token names no project reads every room and writes the
// designs of the items it holds (qits-5427).
func TestDesignsOfAnAgentWithoutAProject(t *testing.T) {
	f := setup(t)
	const id = "0196a000-0000-7000-8000-0000000000aa"
	epic := f.item("alpha", "EPIC", "e", "REPORTED")
	f.open(epic)
	free := func(kind string, claims map[string]any) string {
		claims["context_kind"] = kind
		return f.env.Idp.MintClaims(t, claims, "qits:agent")
	}
	agent := free("workspace", map[string]any{"agent": id})
	base, body := "/refinements/1/designs", map[string]any{"title": "t", "html": "<p>"}
	f.must(200, "GET", base, agent, nil)
	f.must(200, "GET", "/work/"+epic+"/refinement", agent, nil)
	f.must(403, "GET", "/work/"+epic+"/refinement", free("ci-run", map[string]any{"agent": id}), nil)
	f.refused(403, "An agent may change only the items it holds; "+epic+" is held by nobody. Take it first.", "POST", base, agent, body)
	room := free("refinement", map[string]any{"entity": epic})
	design := f.must(201, "POST", base, room, body)["id"].(string)
	f.refused(403, "An agent may change only the items it holds; "+epic+" is held by nobody. Take it first.", "PUT", base+"/"+design, agent,
		map[string]any{"title": "u", "version": 0})
	if _, err := f.env.Deps.DB.Exec(bg, "update entity set assignee = 'fox', assignee_type = 'AGENT', assignee_id = $1 where id = 'e'", id); err != nil {
		t.Fatal(err)
	}
	f.must(200, "PUT", base+"/"+design, agent, map[string]any{"title": "u", "version": 0})
	f.must(201, "POST", base, agent, body)
}
