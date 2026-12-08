package ingress

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/auth"
)

// Without a gate and CORS the handler is the service's own.
func TestWrapWithNothingIsTheHandler(t *testing.T) {
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("OPTIONS", "/projects/api/projects", nil)
	r.Header.Set("Origin", "https://qits.example.test")
	r.Header.Set("Access-Control-Request-Method", "GET")
	Wrap(http.NotFoundHandler(), Options{}).ServeHTTP(rec, r)
	if rec.Code != http.StatusNotFound || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
}

// The gate lets only health through, on an exact path; everything else,
// the API document and the daemon's sockets included, needs a credential.
func TestOnlyHealthPassesTheGateAnonymously(t *testing.T) {
	served := 0
	h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { served++ }),
		Options{Gate: &auth.Normalizer{Validator: &auth.Validator{IdpURL: "http://127.0.0.1:1/idp"}}})
	for path, passes := range map[string]bool{
		"/projects/q/health":                true,
		"/projects/q/health/live":           true,
		"/projects/q/health/ready":          true,
		"/projects/q/health/started":        true,
		"/projects/q/health/live/x":         false,
		"/projects/q/health/../openapi":     false,
		"/projects/q/openapi":               false,
		"/projects/api/projects":            false,
		"/projects/daemon/7":                false,
		"/projects/daemon/stream/abc123":    false,
		"/projects/container/7/front-desk/": false,
	} {
		served = 0
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if (served == 1) != passes || (!passes && rec.Code != http.StatusUnauthorized) {
			t.Errorf("%s: served %d, code %d", path, served, rec.Code)
		}
	}
}
