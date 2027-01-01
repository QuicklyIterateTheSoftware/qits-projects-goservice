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
	// Sibling project subdomains get bearer-only preflight admission (no ACAC),
	// including work list, get, and PATCH unassign endpoints (qits-6152).
	for _, origin := range []string{"https://shop.example.test", "https://app.shop.example.test"} {
		for _, tc := range []struct{ path, method, headers string }{
			{"/projects/api/projects/qits/agents/refiner/start", "POST", "authorization"},
			{"/projects/api/projects/shop/work?assignee=refiner&active=true", "GET", "authorization"},
			{"/projects/api/work/shop-1", "GET", "authorization"},
			{"/projects/api/work/shop-1", "PATCH", "authorization, content-type"},
		} {
			rec := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodOptions, tc.path, nil)
			r.Header.Set("Origin", origin)
			r.Header.Set("Access-Control-Request-Method", tc.method)
			r.Header.Set("Access-Control-Request-Headers", tc.headers)
			h.ServeHTTP(rec, r)
			if rec.Code != http.StatusNoContent || served != 0 ||
				rec.Header().Get("Access-Control-Allow-Origin") != origin ||
				rec.Header().Get("Access-Control-Allow-Credentials") != "" ||
				!strings.Contains(rec.Header().Get("Vary"), "Origin") {
				t.Fatalf("%s %s %s preflight: code=%d hdr=%v served=%d", origin, tc.method, tc.path, rec.Code, rec.Header(), served)
			}
		}
	}
	// Reserved subdomains (public.*, nodes.*), apex, and foreign origins are refused.
	for _, blocked := range []string{
		"https://public.example.test",
		"https://nodes.example.test",
		"https://example.test",
		"https://evil.example.org",
	} {
		rec = pre(blocked, "/projects/api/work/shop-1", "PATCH")
		if rec.Header().Get("Access-Control-Allow-Origin") != "" ||
			rec.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Fatalf("%s was admitted: %v", blocked, rec.Header())
		}
	}
	// Actual sibling-subdomain request gets bearer-only CORS headers (no ACAC).
	rec = httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPatch, "/projects/api/work/shop-1", nil)
	r.Header.Set("Origin", "https://shop.example.test")
	r.Header.Set("Authorization", "Bearer tok")
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusTeapot ||
		rec.Header().Get("Access-Control-Allow-Origin") != "https://shop.example.test" ||
		rec.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("sibling PATCH: %d %v", rec.Code, rec.Header())
	}

	rec = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "/projects/api/projects", nil)
	r.Header.Set("Origin", "https://projects.qits.example.test")
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusTeapot ||
		rec.Header().Get("Access-Control-Allow-Origin") != "https://projects.qits.example.test" ||
		rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("%d %v served=%d", rec.Code, rec.Header(), served)
	}
}
