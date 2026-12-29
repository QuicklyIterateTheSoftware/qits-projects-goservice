package work_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/imagetype"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

var tinyPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x64, 0xf8, 0xcf, 0x50,
	0x0f, 0x00, 0x03, 0x86, 0x01, 0x80, 0x5a, 0x34,
	0x7d, 0x6b, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45,
	0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
}

func (f *fixture) rawGet(path, bearer string) (*http.Response, []byte) {
	f.t.Helper()
	req, err := http.NewRequest(http.MethodGet, f.env.URL+api+path, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		f.t.Fatal(err)
	}
	return resp, body
}

func TestAttachmentsAllArchetypesCRUDAndSafeServing(t *testing.T) {
	f := setup(t)
	epic := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "EPIC", "project": "alpha", "title": "Epic", "description": "desc",
	})["qualifiedId"].(string)
	feature := f.must(201, "POST", "/work/"+epic+"/children", f.admin, map[string]any{
		"title": "Feature",
	})["qualifiedId"].(string)
	task := f.must(201, "POST", "/work/"+feature+"/children", f.admin, map[string]any{
		"title": "Task", "repositoryId": f.repoA,
	})["qualifiedId"].(string)
	ticket := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Ticket", "ticketType": "BUG", "impetus": "bug",
	})["qualifiedId"].(string)
	sysTok := f.env.Idp.Mint(t, "qits:system")
	issue := f.must(201, "POST", "/work", sysTok, map[string]any{
		"archetype": "ISSUE", "project": "alpha", "title": "Issue", "description": "short",
	})["qualifiedId"].(string)

	pngB64 := base64.StdEncoding.EncodeToString(tinyPNG)
	htmlBytes := []byte("<html><body><script>alert(1)</script></body></html>")
	htmlB64 := base64.StdEncoding.EncodeToString(htmlBytes)

	for _, qid := range []string{epic, feature, task, ticket, issue} {
		// Upload PNG
		attPNG := f.must(201, "POST", "/work/"+qid+"/attachments", f.admin, map[string]any{
			"filename": "shot.png", "dataBase64": pngB64,
		})
		attPNGID := attPNG["id"].(string)
		if attPNG["mimeType"] != imagetype.PNG {
			t.Fatalf("%s: got mimeType %v, want image/png", qid, attPNG["mimeType"])
		}
		if attPNG["large"] != false {
			t.Fatalf("%s: expected large=false, got %v", qid, attPNG["large"])
		}

		// Upload HTML (even if caller tries to spoof image/png)
		attHTML := f.must(201, "POST", "/work/"+qid+"/attachments", f.admin, map[string]any{
			"filename": "capture.html", "mimeType": "text/html", "dataBase64": htmlB64,
		})
		attHTMLID := attHTML["id"].(string)
		if attHTML["mimeType"] != "text/html" {
			t.Fatalf("%s: got mimeType %v, want text/html", qid, attHTML["mimeType"])
		}

		// List attachments
		listed := f.must(200, "GET", "/work/"+qid+"/attachments", f.admin, nil)
		atts := listed["attachments"].([]any)
		if len(atts) != 2 {
			t.Fatalf("%s: expected 2 attachments, got %d", qid, len(atts))
		}

		// Show attachment
		shown := f.must(200, "GET", "/work/"+qid+"/attachments/"+attPNGID, f.admin, nil)
		if shown["filename"] != "shot.png" {
			t.Fatalf("%s: show filename %v", qid, shown["filename"])
		}
		if _, hasBytes := shown["bytes"]; hasBytes {
			t.Fatalf("%s: metadata must never include bytes", qid)
		}

		// getWork includes metadata only
		gotWork := f.must(200, "GET", "/work/"+qid, f.admin, nil)
		workAtts := gotWork["attachments"].([]any)
		if len(workAtts) != 2 {
			t.Fatalf("%s: getWork attachments count = %d, want 2", qid, len(workAtts))
		}

		// Safe serving: raster PNG -> inline + SandboxCSP + nosniff
		resp, body := f.rawGet("/work/"+qid+"/attachments/"+attPNGID+"/content", f.admin)
		if resp.StatusCode != 200 || !bytes.Equal(body, tinyPNG) {
			t.Fatalf("%s: PNG download status=%d len=%d", qid, resp.StatusCode, len(body))
		}
		if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s: missing nosniff", qid)
		}
		if resp.Header.Get("Cache-Control") != "private, max-age=300" {
			t.Fatalf("%s: unexpected Cache-Control %q", qid, resp.Header.Get("Cache-Control"))
		}
		if !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "inline;") {
			t.Fatalf("%s: PNG Content-Disposition = %q", qid, resp.Header.Get("Content-Disposition"))
		}
		if resp.Header.Get("Content-Security-Policy") != imagetype.SandboxCSP {
			t.Fatalf("%s: PNG CSP = %q", qid, resp.Header.Get("Content-Security-Policy"))
		}

		// Safe serving: HTML -> attachment + sandbox; default-src 'none' + nosniff
		resp, body = f.rawGet("/work/"+qid+"/attachments/"+attHTMLID+"/content", f.admin)
		if resp.StatusCode != 200 || !bytes.Equal(body, htmlBytes) {
			t.Fatalf("%s: HTML download status=%d", qid, resp.StatusCode)
		}
		if !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment;") {
			t.Fatalf("%s: HTML Content-Disposition = %q", qid, resp.Header.Get("Content-Disposition"))
		}
		if resp.Header.Get("Content-Security-Policy") != "sandbox; default-src 'none'" {
			t.Fatalf("%s: HTML CSP = %q", qid, resp.Header.Get("Content-Security-Policy"))
		}

		// Delete both
		f.must(204, "DELETE", "/work/"+qid+"/attachments/"+attPNGID, f.admin, nil)
		f.must(204, "DELETE", "/work/"+qid+"/attachments/"+attHTMLID, f.admin, nil)
		listed = f.must(200, "GET", "/work/"+qid+"/attachments", f.admin, nil)
		if len(listed["attachments"].([]any)) != 0 {
			t.Fatalf("%s: expected 0 attachments after delete", qid)
		}
	}
}

func TestAttachmentsLimitsLargeFlagAndAccess(t *testing.T) {
	f := setup(t)
	ticket := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Limits", "ticketType": "BUG", "impetus": "limits",
	})["qualifiedId"].(string)

	// System role can upload (needed for capture ingest).
	sysTok := f.env.Idp.Mint(t, "qits:system")
	f.must(201, "POST", "/work/"+ticket+"/attachments", sysTok, map[string]any{
		"filename": "from-system.txt", "mimeType": "text/plain",
		"dataBase64": base64.StdEncoding.EncodeToString([]byte("hello")),
	})

	// Empty data -> 400
	if code, _ := f.call("POST", "/work/"+ticket+"/attachments", f.admin, map[string]any{
		"filename": "empty.txt", "dataBase64": "",
	}); code != 400 {
		t.Fatalf("empty data status = %d, want 400", code)
	}

	// Bad filename -> 400
	for _, bad := range []string{"", "..", "a/b.txt", "a\\b.txt", "line1\nline2.txt", strings.Repeat("a", 256)} {
		if code, _ := f.call("POST", "/work/"+ticket+"/attachments", f.admin, map[string]any{
			"filename": bad, "dataBase64": base64.StdEncoding.EncodeToString([]byte("x")),
		}); code != 400 {
			t.Fatalf("bad filename %q status = %d, want 400", bad, code)
		}
	}

	// > 64 KiB sets large=true
	largeBytes := bytes.Repeat([]byte("A"), work.AttachmentLargeBytes+1)
	largeAtt := f.must(201, "POST", "/work/"+ticket+"/attachments", f.admin, map[string]any{
		"filename": "big.txt", "mimeType": "text/plain",
		"dataBase64": base64.StdEncoding.EncodeToString(largeBytes),
	})
	if largeAtt["large"] != true {
		t.Fatalf("expected large=true for %d bytes, got %v", len(largeBytes), largeAtt["large"])
	}

	// > 10 MiB -> 413
	tooBig := make([]byte, work.AttachmentMaxBytes+1)
	if code, _ := f.call("POST", "/work/"+ticket+"/attachments", f.admin, map[string]any{
		"filename": "huge.bin", "dataBase64": base64.StdEncoding.EncodeToString(tooBig),
	}); code != 413 {
		t.Fatalf(">10 MiB status = %d, want 413", code)
	}

	// Cross-project bound agent gets 404 on read and 403 on upload.
	betaAgent := f.env.Idp.MintClaims(t, map[string]any{"project": f.beta, "sub": "agent-beta"}, "qits:agent")
	if code, _ := f.call("GET", "/work/"+ticket+"/attachments", betaAgent, nil); code != 404 {
		t.Fatalf("cross-project list status = %d, want 404", code)
	}
	if code, _ := f.call("POST", "/work/"+ticket+"/attachments", betaAgent, map[string]any{
		"filename": "x.txt", "dataBase64": base64.StdEncoding.EncodeToString([]byte("x")),
	}); code != 403 {
		t.Fatalf("cross-project upload status = %d, want 403", code)
	}

	// Uploader can delete own attachment; another unrelated worker agent gets 403.
	agentA := f.env.Idp.MintClaims(t, map[string]any{"context_kind": "workspace", "agent": "00000000-0000-4000-8000-0000000000aa", "sub": "tok-worker-a"}, "qits:agent")
	agentB := f.env.Idp.MintClaims(t, map[string]any{"context_kind": "workspace", "agent": "00000000-0000-4000-8000-0000000000bb", "sub": "tok-worker-b"}, "qits:agent")
	attByA := f.must(201, "POST", "/work/"+ticket+"/attachments", agentA, map[string]any{
		"filename": "by-a.txt", "dataBase64": base64.StdEncoding.EncodeToString([]byte("hi")),
	})["id"].(string)
	if code, _ := f.call("DELETE", "/work/"+ticket+"/attachments/"+attByA, agentB, nil); code != 403 {
		t.Fatalf("unrelated agent delete status = %d, want 403", code)
	}
	f.must(204, "DELETE", "/work/"+ticket+"/attachments/"+attByA, agentA, nil)
}

func TestAttachmentsPerItemQuotas(t *testing.T) {
	f := setup(t)
	// Test 50-file count quota.
	tCount := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Count quota", "ticketType": "BUG", "impetus": "q",
	})["qualifiedId"].(string)
	oneByteB64 := base64.StdEncoding.EncodeToString([]byte("x"))
	for i := 0; i < work.AttachmentMaxItemCount; i++ {
		f.must(201, "POST", "/work/"+tCount+"/attachments", f.admin, map[string]any{
			"filename": "f.txt", "dataBase64": oneByteB64,
		})
	}
	if code, body := f.call("POST", "/work/"+tCount+"/attachments", f.admin, map[string]any{
		"filename": "overflow.txt", "dataBase64": oneByteB64,
	}); code != 413 || !strings.Contains(body["message"].(string), "50") {
		t.Fatalf("51st file: status=%d body=%v, want 413 mentioning 50", code, body)
	}

	// Test 50 MiB total size quota (5 x 10 MiB = 50 MiB, 6th 1-byte upload -> 413).
	tSize := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Size quota", "ticketType": "BUG", "impetus": "q",
	})["qualifiedId"].(string)
	tenMiBB64 := base64.StdEncoding.EncodeToString(make([]byte, work.AttachmentMaxBytes))
	for i := 0; i < 5; i++ {
		f.must(201, "POST", "/work/"+tSize+"/attachments", f.admin, map[string]any{
			"filename": "chunk.bin", "dataBase64": tenMiBB64,
		})
	}
	if code, body := f.call("POST", "/work/"+tSize+"/attachments", f.admin, map[string]any{
		"filename": "one-more.bin", "dataBase64": oneByteB64,
	}); code != 413 || !strings.Contains(body["message"].(string), "50 MiB") {
		t.Fatalf("over 50 MiB: status=%d body=%v, want 413 mentioning 50 MiB", code, body)
	}
}

func TestTextFieldUpperLimitsAndLegacyCompatibility(t *testing.T) {
	f := setup(t)
	overImpetus := strings.Repeat("a", lifecycle.ImpetusLimit+1)
	overDesc := strings.Repeat("b", lifecycle.DescriptionLimit+1)
	overComment := strings.Repeat("c", lifecycle.CommentBodyLimit+1)

	// Create refused for oversized impetus and description.
	if code, body := f.call("POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Big impetus", "ticketType": "BUG", "impetus": overImpetus,
	}); code != 400 || !strings.Contains(body["message"].(string), "attachment") {
		t.Fatalf("create over impetus: status=%d body=%v", code, body)
	}
	if code, body := f.call("POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Big desc", "ticketType": "BUG", "impetus": "ok", "description": overDesc,
	}); code != 400 || !strings.Contains(body["message"].(string), "attachment") {
		t.Fatalf("create over description: status=%d body=%v", code, body)
	}

	// Create a valid ticket, then test patch, put, and comments.
	ticket := f.must(201, "POST", "/work", f.admin, map[string]any{
		"archetype": "TICKET", "project": "alpha", "title": "Normal", "ticketType": "BUG", "impetus": "ok", "description": "ok",
	})
	qid := ticket["qualifiedId"].(string)

	if code, body := f.call("PATCH", "/work/"+qid, f.admin, map[string]any{"impetus": overImpetus}); code != 400 || !strings.Contains(body["message"].(string), "attachment") {
		t.Fatalf("patch over impetus: status=%d body=%v", code, body)
	}
	if code, body := f.call("PATCH", "/work/"+qid, f.admin, map[string]any{"description": overDesc}); code != 400 || !strings.Contains(body["message"].(string), "attachment") {
		t.Fatalf("patch over description: status=%d body=%v", code, body)
	}

	// Comment create and edit refused when > 32768 chars.
	if code, body := f.call("POST", "/work/"+qid+"/comments", f.admin, map[string]any{"body": overComment}); code != 400 || !strings.Contains(body["message"].(string), "attachment") {
		t.Fatalf("comment create over limit: status=%d body=%v", code, body)
	}
	cm := f.must(200, "POST", "/work/"+qid+"/comments", f.admin, map[string]any{"body": "short"})["comment"].(map[string]any)
	cmID := cm["id"].(string)
	if code, body := f.call("PATCH", "/work/"+qid+"/comments/"+cmID, f.admin, map[string]any{"body": overComment}); code != 400 || !strings.Contains(body["message"].(string), "attachment") {
		t.Fatalf("comment edit over limit: status=%d body=%v", code, body)
	}

	// Simulate a legacy item (like qits-5542) whose impetus already exceeds 16384 in DB:
	// reading and patching OTHER fields must still succeed!
	if _, err := f.env.Deps.DB.Exec(context.Background(), `update entity set impetus = $1 where number = $2`, overImpetus, int64(ticket["number"].(float64))); err != nil {
		t.Fatal(err)
	}
	f.must(200, "GET", "/work/"+qid, f.admin, nil)
	f.must(200, "PATCH", "/work/"+qid, f.admin, map[string]any{"title": "Updated title on legacy item"})

	// PUT / replace with unchanged legacy impetus succeeds; changing impetus to a new oversized value fails.
	f.must(200, "PUT", "/work/"+qid, f.admin, map[string]any{
		"archetype": "TICKET", "title": "Replaced title", "status": "REPORTED", "ticketType": "BUG", "impetus": overImpetus, "description": "ok",
	})
	if code, _ := f.call("PUT", "/work/"+qid, f.admin, map[string]any{
		"archetype": "TICKET", "title": "Replaced title", "status": "REPORTED", "ticketType": "BUG", "impetus": overImpetus + "x", "description": "ok",
	}); code != 400 {
		t.Fatalf("put changing to oversized impetus: status=%d, want 400", code)
	}

	// Schemas expose maxLength.
	ticketSchema := f.must(200, "GET", "/work/archetypes/TICKET/schemas/create", f.admin, nil)
	props := ticketSchema["properties"].(map[string]any)
	if props["impetus"].(map[string]any)["maxLength"] != float64(lifecycle.ImpetusLimit) {
		t.Fatalf("ticket impetus maxLength = %v", props["impetus"])
	}
	if props["description"].(map[string]any)["maxLength"] != float64(lifecycle.DescriptionLimit) {
		t.Fatalf("ticket description maxLength = %v", props["description"])
	}
	issueSchema := f.must(200, "GET", "/work/archetypes/ISSUE/schemas/create", f.admin, nil)
	issueProps := issueSchema["properties"].(map[string]any)
	if issueProps["description"].(map[string]any)["maxLength"] != float64(lifecycle.IssueDescriptionLimit) {
		t.Fatalf("issue description maxLength = %v", issueProps["description"])
	}
}
