package images_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/images"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestMain(m *testing.M) { testkit.Main(m) }

var bg = context.Background()

// The heads of the four types the store takes; the bytes after them are not
// looked at.
var (
	pngBytes, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")
	jpegBytes   = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0x10, 'J', 'F', 'I', 'F'}
	gifBytes    = []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;")
	webpBytes   = []byte("RIFF\x1a\x00\x00\x00WEBPVP8L\x0d\x00\x00\x00/\x00\x00\x00\x10\x07\x10\x11\x11\x88\x88\xfe\x07\x00")
)

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

const (
	agentA = "0194f3c2-0000-7000-8000-00000000000a"
	agentB = "0194f3c2-0000-7000-8000-00000000000b"
)

type fixture struct {
	t     *testing.T
	env   *testkit.Env
	q     *store.Queries
	admin string
	// Agents and desks of alpha and of beta.
	alphaA, alphaB, betaAgent, alphaDesk, betaDesk string
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, env: testkit.Start(t)}
	f.q = store.New(f.env.Deps.DB)
	for _, p := range []string{"alpha", "beta"} {
		if err := f.q.InsertProject(bg, store.InsertProjectParams{ID: "p-" + p, Name: p, Slug: p}); err != nil {
			t.Fatal(err)
		}
	}
	idp := f.env.Idp
	f.admin = idp.Person(t, "qits:admin")
	f.alphaA = idp.MintClaims(t, map[string]any{"project": "p-alpha", "agent": agentA, "sub": "agent-a"}, "qits:agent")
	f.alphaB = idp.MintClaims(t, map[string]any{"project": "p-alpha", "agent": agentB, "sub": "agent-b"}, "qits:agent")
	f.betaAgent = idp.MintClaims(t, map[string]any{"project": "p-beta", "sub": "agent-beta"}, "qits:agent")
	f.alphaDesk = idp.MintClaims(t, map[string]any{"project": "p-alpha", "sub": "desk-alpha"}, "qits:desk")
	f.betaDesk = idp.MintClaims(t, map[string]any{"project": "p-beta", "sub": "desk-beta"}, "qits:desk")
	return f
}

func (f *fixture) call(method, path, bearer string, body any) (int, map[string]any) {
	f.t.Helper()
	status, raw := f.env.Call(f.t, method, "/projects/api"+path, bearer, body)
	out := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return status, out
}

func (f *fixture) must(want int, method, path, bearer string, body any) map[string]any {
	f.t.Helper()
	status, out := f.call(method, path, bearer, body)
	if status != want {
		f.t.Fatalf("%s %s: %d, want %d: %v", method, path, status, want, out)
	}
	return out
}

// refused asks for a refusal of status whose message contains words.
func (f *fixture) refused(status int, words, method, path, bearer string, body any) {
	f.t.Helper()
	out := f.must(status, method, path, bearer, body)
	if msg, _ := out["message"].(string); !strings.Contains(msg, words) {
		f.t.Fatalf("%s %s: %q does not say %q", method, path, msg, words)
	}
}

func (f *fixture) upload(project, bearer string, data []byte, label any) map[string]any {
	f.t.Helper()
	body := map[string]any{"dataBase64": b64(data)}
	if label != nil {
		body["label"] = label
	}
	return f.must(201, "POST", "/projects/"+project+"/images", bearer, body)
}

// content GETs an image's bytes with bearer (none when "").
func (f *fixture) content(id, bearer string) *http.Response {
	f.t.Helper()
	req, _ := http.NewRequest("GET", f.env.URL+"/projects/api/images/"+id+"/content", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	res, err := http.DefaultTransport.RoundTrip(req) // no transparent gzip: what the server sends
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { res.Body.Close() })
	return res
}

// Each of the four types is stored, answered with its URL and Markdown line,
// and served back under its own type, sandboxed.
func TestEveryTypeRoundTrips(t *testing.T) {
	f := setup(t)
	for _, c := range []struct {
		mime string
		data []byte
	}{{"image/png", pngBytes}, {"image/jpeg", jpegBytes}, {"image/gif", gifBytes}, {"image/webp", webpBytes}} {
		t.Run(c.mime, func(t *testing.T) {
			added := f.upload("alpha", f.alphaA, c.data, "Login page "+c.mime)
			id := added["id"].(string)
			path := "/projects/api/images/" + id + "/content"
			url := testkit.PublicURL + path
			if added["mimeType"] != c.mime || added["size"] != float64(len(c.data)) ||
				added["projectSlug"] != "alpha" || added["label"] != "Login page "+c.mime || added["path"] != path || added["url"] != url ||
				added["markdown"] != "![Login page "+c.mime+"]("+url+")" || added["createdAt"] == nil {
				t.Fatal(added)
			}
			got := f.must(200, "GET", "/images/"+id, f.alphaA, nil)
			if !equalJSON(got, added) {
				t.Fatalf("the metadata %v is not the upload's answer %v", got, added)
			}
			res := f.content(id, f.alphaA)
			body, _ := io.ReadAll(res.Body)
			h := res.Header
			if res.StatusCode != 200 || !bytes.Equal(body, c.data) || h.Get("Content-Type") != c.mime ||
				h.Get("X-Content-Type-Options") != "nosniff" ||
				h.Get("Content-Security-Policy") != "sandbox; default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'" ||
				h.Get("Content-Disposition") != "inline" || h.Get("Cache-Control") != "private, max-age=300" ||
				h.Get("Content-Encoding") != "" {
				t.Fatalf("%d %v %q", res.StatusCode, h, body)
			}
		})
	}
}

func equalJSON(a, b map[string]any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// The type is read from the bytes alone: SVG, text and a text file named as a
// PNG are refused, naming the types the store takes.
func TestOnlyImagesAreStored(t *testing.T) {
	f := setup(t)
	for name, c := range map[string]struct {
		data  []byte
		label string
	}{
		"svg":           {[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), "logo.svg"},
		"text":          {[]byte("just some text"), "notes"},
		"text as a png": {[]byte("not a png at all"), "screenshot.png"},
		"empty":         {[]byte{}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			body := map[string]any{"dataBase64": b64(c.data), "label": c.label}
			words := "PNG, JPEG, GIF and WebP"
			if len(c.data) == 0 {
				words = "no data"
			}
			f.refused(400, words, "POST", "/projects/alpha/images", f.alphaA, body)
		})
	}
	f.refused(400, "not valid base64", "POST", "/projects/alpha/images", f.alphaA, map[string]any{"dataBase64": "iVBO\nRw0K"})
	f.refused(400, "one line", "POST", "/projects/alpha/images", f.alphaA, map[string]any{"dataBase64": b64(pngBytes), "label": "a\nb"})
	f.refused(413, "5 MiB", "POST", "/projects/alpha/images", f.alphaA,
		map[string]any{"dataBase64": b64(append(append([]byte{}, pngBytes...), make([]byte, images.MaxBytes)...))})
	exactly := append(append([]byte{}, pngBytes...), make([]byte, images.MaxBytes-len(pngBytes))...)
	if added := f.upload("alpha", f.alphaA, exactly, nil); added["size"] != float64(images.MaxBytes) {
		t.Fatal("5 MiB itself is taken", added)
	}
	var n int
	if err := f.env.Deps.DB.QueryRow(bg, "select count(*) from image").Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d images stored, %v", n, err)
	}
}

// A blank label is none, the Markdown line then says "image"; a label is
// trimmed and escaped in the line. Padding is optional, as in a prompt image.
func TestLabels(t *testing.T) {
	f := setup(t)
	for _, label := range []any{nil, "", "   "} {
		added := f.upload("alpha", f.alphaA, pngBytes, label)
		if added["label"] != nil || !strings.HasPrefix(added["markdown"].(string), "![image](https://") {
			t.Fatal(label, added)
		}
	}
	added := f.upload("alpha", f.alphaA, pngBytes, "  The [old] login\\page ")
	if added["label"] != "The [old] login\\page" ||
		added["markdown"] != `![The \[old\] login\\page](`+added["url"].(string)+")" {
		t.Fatal(added)
	}
	unpadded := strings.TrimRight(b64(pngBytes), "=")
	f.must(201, "POST", "/projects/alpha/images", f.alphaA, map[string]any{"dataBase64": unpadded})
	// The project is named by its slug, its name or its id.
	for _, named := range []string{"alpha", "p-alpha"} {
		if added := f.upload(named, f.admin, pngBytes, nil); added["projectSlug"] != "alpha" {
			t.Fatal(named, added)
		}
	}
	f.refused(404, "Project not found", "POST", "/projects/nope/images", f.admin, map[string]any{"dataBase64": b64(pngBytes)})
}

// A caller bound to a project uploads to it alone (403 elsewhere) and reads
// nothing of another project's images: the 404 of an unknown id. No bearer
// reads nothing at all.
func TestProjectBoundCallers(t *testing.T) {
	f := setup(t)
	f.refused(403, "own project", "POST", "/projects/alpha/images", f.betaAgent, map[string]any{"dataBase64": b64(pngBytes)})
	f.refused(403, "own project", "POST", "/projects/alpha/images", f.betaDesk, map[string]any{"dataBase64": b64(pngBytes)})
	id := f.upload("alpha", f.alphaDesk, pngBytes, nil)["id"].(string)
	for _, who := range []string{f.alphaA, f.alphaB, f.alphaDesk, f.admin} {
		f.must(200, "GET", "/images/"+id, who, nil)
		if res := f.content(id, who); res.StatusCode != 200 {
			t.Fatal(res.StatusCode)
		}
	}
	for _, who := range []string{f.betaAgent, f.betaDesk} {
		f.refused(404, "No such image", "GET", "/images/"+id, who, nil)
		if res := f.content(id, who); res.StatusCode != 404 {
			t.Fatal("another project's content", res.StatusCode)
		}
		f.refused(404, "No such image", "DELETE", "/images/"+id, who, nil)
	}
	f.refused(404, "No such image", "GET", "/images/nope", f.admin, nil)
	if res := f.content("nope", f.admin); res.StatusCode != 404 {
		t.Fatal(res.StatusCode)
	}
	if res := f.content(id, ""); res.StatusCode != 401 {
		t.Fatal("no bearer", res.StatusCode)
	}
	if status, _ := f.call("GET", "/images/"+id, "", nil); status != 401 {
		t.Fatal("no bearer", status)
	}
	// The uploader is the agent, as a comment's author is.
	var by *string
	if err := f.env.Deps.DB.QueryRow(bg, "select uploaded_by from image where id = $1", id).Scan(&by); err != nil || by == nil || *by != "desk-alpha" {
		t.Fatal(by, err)
	}
}

// Its uploader deletes an image, and qits:admin and qits:admin-agent; another
// agent of the same project may not, nor a platform service.
func TestDelete(t *testing.T) {
	f := setup(t)
	mine := f.upload("alpha", f.alphaA, pngBytes, nil)["id"].(string)
	f.refused(403, "uploader", "DELETE", "/images/"+mine, f.alphaB, nil)
	f.refused(403, "uploader", "DELETE", "/images/"+mine, f.alphaDesk, nil)
	f.must(204, "DELETE", "/images/"+mine, f.alphaA, nil)
	f.refused(404, "No such image", "GET", "/images/"+mine, f.alphaA, nil)
	if res := f.content(mine, f.alphaA); res.StatusCode != 404 {
		t.Fatal("deleted content", res.StatusCode)
	}
	f.refused(404, "No such image", "DELETE", "/images/"+mine, f.alphaA, nil)

	theirs := f.upload("alpha", f.alphaB, gifBytes, nil)["id"].(string)
	f.must(204, "DELETE", "/images/"+theirs, f.admin, nil)
	f.refused(404, "No such image", "GET", "/images/"+theirs, f.admin, nil)

	theirs = f.upload("alpha", f.alphaB, gifBytes, nil)["id"].(string)
	if code, _ := f.call("DELETE", "/images/"+theirs, f.env.Idp.Mint(t, "qits:system"), nil); code != 403 {
		t.Fatal("a service deletes an image", code)
	}
	deskAdmin := f.env.Idp.MintClaims(t, map[string]any{"project": "p-alpha", "sub": "desk-coordinator"}, "qits:agent", "qits:desk", "qits:desk-admin")
	f.refused(403, "uploader", "DELETE", "/images/"+theirs, deskAdmin, nil)
	adminAgent := f.env.Idp.MintClaims(t, map[string]any{"project": "p-beta", "agent": agentA}, "qits:agent", "qits:admin-agent")
	f.must(204, "DELETE", "/images/"+theirs, adminAgent, nil)
	f.refused(404, "No such image", "GET", "/images/"+theirs, f.admin, nil)
}

// A project's images go with it.
func TestDeletingTheProjectDeletesItsImages(t *testing.T) {
	f := setup(t)
	alpha := f.upload("alpha", f.alphaA, pngBytes, nil)["id"].(string)
	beta := f.upload("beta", f.betaAgent, pngBytes, nil)["id"].(string)
	if n, err := f.q.DeleteProject(bg, "p-alpha"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	f.refused(404, "No such image", "GET", "/images/"+alpha, f.admin, nil)
	f.must(200, "GET", "/images/"+beta, f.admin, nil)
	var n int
	if err := f.env.Deps.DB.QueryRow(bg, "select count(*) from image where project_id = 'p-alpha'").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

// An agent whose token names no project adds and reads in every one, and
// deletes what it uploaded (qits-5427).
func TestAgentWithoutAProject(t *testing.T) {
	f := setup(t)
	free := func(kind, agent string) string {
		return f.env.Idp.MintClaims(t, map[string]any{"context_kind": kind, "agent": agent, "sub": "tok"}, "qits:agent")
	}
	a, b := free("workspace", agentA), free("workspace", agentB)
	for _, project := range []string{"alpha", "beta"} {
		id := f.upload(project, a, pngBytes, nil)["id"].(string)
		f.must(200, "GET", "/images/"+id, b, nil)
		f.must(403, "DELETE", "/images/"+id, b, nil)
		f.refused(404, "No such image", "GET", "/images/"+id, free("ci-run", agentA), nil)
		f.refused(403, "own project", "POST", "/projects/"+project+"/images", free("ci-run", agentA), map[string]any{"dataBase64": b64(pngBytes)})
		if status, _ := f.call("DELETE", "/images/"+id, a, nil); status/100 != 2 {
			t.Fatal(status)
		}
	}
}
