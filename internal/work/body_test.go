package work_test

import (
	"net/http"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
)

func TestBodyCap(t *testing.T) {
	env := testkit.Start(t)
	tok := env.Idp.Person(t, "qits:admin")
	code, _ := env.Call(t, "POST", "/projects/api/work", tok, testkit.PaddedJSON(`{}`, app.MaxBody))
	if code == http.StatusRequestEntityTooLarge || code >= 500 {
		t.Fatalf("at the cap: %d", code)
	}
	if code, _ := env.Call(t, "POST", "/projects/api/work", tok, testkit.PaddedJSON(`{}`, app.MaxBody+1)); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("over the cap: %d", code)
	}
}
