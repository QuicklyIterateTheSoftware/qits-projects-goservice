package systemleases_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
)

var bg = context.Background()

type static string

func (s static) Token(context.Context) (string, error) { return string(s), nil }

// seen is one request the fake qits-workspaces took.
type seen struct {
	path, auth string
}

// fake answers each request with the reply for its method and path.
func fake(t *testing.T, replies map[string]func() (int, string)) (*systemleases.Client, *[]seen) {
	t.Helper()
	var got []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, seen{path: r.URL.RequestURI(), auth: r.Header.Get("Authorization")})
		reply, ok := replies[r.Method+" "+r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		status, body := reply()
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return systemleases.New(srv.URL+"/", static("tok")), &got
}

func answer(status int, body string) func() (int, string) {
	return func() (int, string) { return status, body }
}

// The capacity read of qits-workspaces (qits-5341), in the shape of Java
// HttpSystemLeases.capacity: the sum and each target; an answer without a
// whole grantable, or no answer, is an error, and so is another slot type.
func TestCapacity(t *testing.T) {
	body := `{"slotType":"WORKSPACE","grantable":2,"held":3,"queued":1,"targets":[{"name":"lab","held":3,"grantable":0,` +
		`"detail":" target lab has no free WORKSPACE slot "},{"name":"ws","grantable":2,"held":"x"}]}`
	c, got := fake(t, map[string]func() (int, string){"GET /workspaces/api/capacity": answer(200, body)})
	capacity, err := c.Capacity(bg, systemleases.WorkspaceSlot)
	if err != nil || capacity.Grantable != 2 || capacity.Held != 3 || capacity.Queued != 1 || len(capacity.Targets) != 2 ||
		capacity.Targets[0].Detail != "target lab has no free WORKSPACE slot" || capacity.Targets[1].Held != 0 {
		t.Fatalf("%+v %v", capacity, err)
	}
	if (*got)[0].path != "/workspaces/api/capacity" || (*got)[0].auth != "Bearer tok" {
		t.Fatal(*got)
	}
	for _, bad := range []string{``, `nope`, `[]`, `{"grantable":"2"}`, `{"grantable":1.5}`} {
		c, _ := fake(t, map[string]func() (int, string){"GET /workspaces/api/capacity": answer(200, bad)})
		if _, err := c.Capacity(bg, systemleases.WorkspaceSlot); err == nil {
			t.Error(bad)
		}
	}
	for body, want := range map[string]string{`{"code":"DOWN","message":"no database"}`: ": no database", ``: ""} {
		c, _ := fake(t, map[string]func() (int, string){"GET /workspaces/api/capacity": answer(503, body)})
		_, err := c.Capacity(bg, systemleases.WorkspaceSlot)
		if r, ok := err.(*systemleases.Refused); !ok || r.Status != 503 ||
			r.Error() != "qits-workspaces answered 503 when asked to read the targets' WORKSPACE capacity"+want {
			t.Fatal(err)
		}
	}
	dead := systemleases.New("http://127.0.0.1:1", static("tok"))
	if _, err := dead.Capacity(bg, systemleases.WorkspaceSlot); err == nil || err.(*systemleases.Refused).Status != -1 {
		t.Fatal(err)
	}
	bad := &systemleases.Client{BaseURL: "http://\x7f", HTTP: http.DefaultClient}
	if _, err := bad.Capacity(bg, systemleases.WorkspaceSlot); err == nil || err.(*systemleases.Refused).Status != -1 {
		t.Fatal(err)
	}
	c, got = fake(t, map[string]func() (int, string){"GET /workspaces/api/capacity": answer(200, body)})
	if _, err := c.Capacity(bg, "RELEASE"); err == nil || err.(*systemleases.Refused).Status != -1 || len(*got) != 0 {
		t.Fatal(err, *got)
	}
}
