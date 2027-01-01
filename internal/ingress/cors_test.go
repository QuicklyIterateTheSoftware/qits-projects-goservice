package ingress

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// With CORS on, a preflight from a platform page is answered 204 before the
// handler or any gate; a foreign origin gets no allow header, and the
// handler's own answer still comes back.
func TestCORSAnswersPreflightsBeforeTheHandler(t *testing.T) {
	served := 0
	h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served++
		w.WriteHeader(http.StatusTeapot)
	}), Options{CORS: true, Domain: "example.test"})

	pre := func(origin, path, method string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodOptions, path, nil)
		r.Header.Set("Origin", origin)
		r.Header.Set("Access-Control-Request-Method", method)
		r.Header.Set("Access-Control-Request-Headers", "authorization")
		h.ServeHTTP(rec, r)
		return rec
	}
	rec := pre("https://qits.example.test", "/projects/api/projects", "POST")
	if rec.Code != http.StatusNoContent || served != 0 ||
		rec.Header().Get("Access-Control-Allow-Origin") != "https://qits.example.test" ||
		rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("%d %v served=%d", rec.Code, rec.Header(), served)
	}
	// Sibling project subdomains get bearer-only preflight admission (no ACAC).
	for _, origin := range []string{"https://shop.example.test", "https://app.shop.example.test"} {
		rec = pre(origin, "/projects/api/projects/qits/agents/ui-builder/start", "POST")
		if rec.Code != http.StatusNoContent || served != 0 ||
			rec.Header().Get("Access-Control-Allow-Origin") != origin ||
			rec.Header().Get("Access-Control-Allow-Credentials") != "" ||
			!strings.Contains(rec.Header().Get("Vary"), "Origin") {
			t.Fatalf("%s preflight: code=%d hdr=%v served=%d", origin, rec.Code, rec.Header(), served)
		}
	}
	// A foreign origin's preflight is no admitted preflight: it reaches the handler.
	rec = pre("https://evil.example.org", "/projects/api/projects", "POST")
	if rec.Header().Get("Access-Control-Allow-Origin") != "" ||
		rec.Header().Get("Access-Control-Allow-Credentials") != "" || served != 1 {
		t.Fatalf("a foreign origin was admitted: %v", rec.Header())
	}

	rec = httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/projects/api/projects", nil)
	r.Header.Set("Origin", "https://projects.qits.example.test")
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusTeapot || served != 2 ||
		rec.Header().Get("Access-Control-Allow-Origin") != "https://projects.qits.example.test" ||
		rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("%d %v served=%d", rec.Code, rec.Header(), served)
	}
}
