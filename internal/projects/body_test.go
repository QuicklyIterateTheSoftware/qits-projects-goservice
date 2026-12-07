package projects_test

import (
	"net/http"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestBodyCap(t *testing.T) {
	env := testkit.Start(t)
	tok := env.Idp.Person(t, "qits:admin")
	// At the cap the body is read: the create refuses what it says.
	code, raw := env.Call(t, "POST", base, tok, testkit.PaddedJSON(`{"name":"x"}`, app.MaxBody))
	if code != http.StatusBadRequest || message(t, raw) != "dns is required" {
		t.Fatalf("at the cap: %d %.200s", code, raw)
	}
	if code, _ := env.Call(t, "POST", base, tok, testkit.PaddedJSON(`{"name":"x"}`, app.MaxBody+1)); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("over the cap: %d", code)
	}
}
