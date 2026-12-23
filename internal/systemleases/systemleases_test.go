package systemleases_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
)

var bg = context.Background()

type static string

func (s static) Token(context.Context) (string, error) { return string(s), nil }

const (
	leaseID      = "00000000-0000-4000-8000-000000000002"
	unknownLease = "00000000-0000-4000-8000-000000000009"
)

// seen is one request the fake qits-system took.
type seen struct {
	method, path, auth string
	body               map[string]any
}

// fake answers each request with the reply for its method and path.
func fake(t *testing.T, replies map[string]func() (int, string)) (*systemleases.Client, *[]seen) {
	t.Helper()
	var got []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		s := seen{method: r.Method, path: r.URL.RequestURI(), auth: r.Header.Get("Authorization")}
		_ = json.Unmarshal(raw, &s.body)
		got = append(got, s)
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

const queued = `{"id":"` + leaseID + `","ownerRef":"p","slotType":"DESK","state":"queued","targetId":null,` +
	`"detail":"no target has a free DESK slot","specHash":"h","requestedAt":"2026-01-01T00:00:00Z",` +
	`"resolversStale":true,"generation":3}`

func TestCreateAsksForADeskLease(t *testing.T) {
	c, got := fake(t, map[string]func() (int, string){"POST /system/api/leases": answer(201, queued)})
	pids := int64(64)
	l, err := c.Create(bg, systemleases.Request{ProjectID: "p", PinTargetID: "t1",
		Adopt: &systemleases.Adopt{Container: "old", Volume: "old"},
		Spec:  systemleases.Spec{Image: "i", Env: map[string]string{"QITS_TOKEN": "secret"}, User: "1000", Project: "p", Limits: &systemleases.Limits{Memory: "2g", PidsLimit: &pids}}})
	if err != nil || l.ID != leaseID || l.State != systemleases.Queued || l.Detail != "no target has a free DESK slot" ||
		l.SpecHash != "h" || l.RequestedAt.IsZero() || !*l.ResolversStale || *l.Generation != 3 || l.TargetID != "" {
		t.Fatal(l, err)
	}
	s := (*got)[0]
	if s.auth != "Bearer tok" || s.body["slotType"] != "DESK" || s.body["ownerRef"] != "p" || s.body["workKey"] != "desk-p" ||
		s.body["priority"] != float64(0) || s.body["pinTargetId"] != "t1" {
		t.Fatal(s)
	}
	spec := s.body["spec"].(map[string]any)
	limits := spec["limits"].(map[string]any)
	if spec["image"] != "i" || spec["user"] != "1000" || spec["project"] != "p" || limits["memory"] != "2g" || limits["pidsLimit"] != float64(64) ||
		limits["cpus"] != nil || s.body["adopt"].(map[string]any)["volume"] != "old" {
		t.Fatal(spec)
	}
}

func TestCreateLeavesUnsetPartsOut(t *testing.T) {
	c, got := fake(t, map[string]func() (int, string){"POST /system/api/leases": answer(201, queued)})
	if _, err := c.Create(bg, systemleases.Request{ProjectID: "p", Spec: systemleases.Spec{Image: "i"}}); err != nil {
		t.Fatal(err)
	}
	s := (*got)[0]
	if _, ok := s.body["pinTargetId"]; ok {
		t.Fatal(s.body)
	}
	if _, ok := s.body["adopt"]; ok {
		t.Fatal(s.body)
	}
	if spec := s.body["spec"].(map[string]any); spec["user"] != nil || spec["limits"] != nil || spec["env"] != nil || spec["project"] != nil {
		t.Fatal(spec)
	}
}

// A lease names its owner and its volume, and an end says why.
func TestAnEndSaysWhy(t *testing.T) {
	c, got := fake(t, map[string]func() (int, string){
		"DELETE /system/api/leases/" + leaseID: answer(200, `{"id":"`+leaseID+`","ownerApp":"qits-projects-goservice","ownerRef":"p",`+
			`"workKey":"desk-p","slotType":"DESK","state":"ENDING"}`)})
	l, err := c.End(bg, leaseID, "no desk & no row")
	if err != nil || l.OwnerApp != systemleases.OwnerApp || l.WorkKey != systemleases.WorkKey("p") {
		t.Fatal(l, err)
	}
	if want := "/system/api/leases/" + leaseID + "?reason=no+desk+%26+no+row"; (*got)[0].path != want {
		t.Fatal((*got)[0].path)
	}
	if _, err := c.End(bg, leaseID, ""); err != nil || (*got)[1].path != "/system/api/leases/"+leaseID {
		t.Fatal((*got)[1].path, err)
	}
}

func TestRefusals(t *testing.T) {
	c, _ := fake(t, map[string]func() (int, string){
		"POST /system/api/leases":              answer(400, `{"code":"BAD_SPEC","message":"no image"}`),
		"GET /system/api/leases/" + leaseID:    answer(409, `not json`),
		"DELETE /system/api/leases/" + leaseID: answer(500, ``),
		"GET /system/api/leases":               answer(200, `nope`),
		"PUT /system/api/leases/x/spec":        answer(200, `{"id":1}`),
	})
	_, err := c.Create(bg, systemleases.Request{ProjectID: "p"})
	r, ok := err.(*systemleases.Refused)
	if !ok || r.Status != 400 || r.Code != "BAD_SPEC" || !r.Permanent() ||
		r.Error() != "qits-system answered 400 when asked to ask for a lease for the desk of p: no image" {
		t.Fatal(err)
	}
	if _, err := c.Get(bg, leaseID); err == nil || err.(*systemleases.Refused).Permanent() ||
		err.Error() != "qits-system answered 409 when asked to read lease "+leaseID {
		t.Fatal("a 409 asks again", err)
	}
	if _, err := c.End(bg, leaseID, ""); err == nil || err.(*systemleases.Refused).Status != 500 {
		t.Fatal(err)
	}
	if _, err := c.List(bg); err == nil || !strings.Contains(err.Error(), "is not JSON") {
		t.Fatal(err)
	}
	if l, err := c.ReplaceSpec(bg, "x", systemleases.Spec{}); err != nil || l.ID != "" {
		t.Fatal("an id that is no UUID reads as none", l, err)
	}
	dead := systemleases.New("http://127.0.0.1:1", static("tok"))
	if _, err := dead.Targets(bg); err == nil || err.(*systemleases.Refused).Status != -1 ||
		!strings.HasPrefix(err.Error(), "qits-system could not be asked to list the targets") {
		t.Fatal(err)
	}
	bad := &systemleases.Client{BaseURL: "http://\x7f", HTTP: http.DefaultClient}
	if _, err := bad.Refresh(bg, "x"); err == nil || err.(*systemleases.Refused).Status != -1 {
		t.Fatal(err)
	}
}

func TestReadsAndEnds(t *testing.T) {
	running := strings.Replace(queued, `"queued"`, `"RUNNING"`, 1)
	c, got := fake(t, map[string]func() (int, string){
		"GET /system/api/leases":                          answer(200, `[`+running+`,null]`),
		"GET /system/api/leases/" + leaseID:               answer(200, running),
		"PUT /system/api/leases/" + leaseID + "/spec":     answer(200, running),
		"POST /system/api/leases/" + leaseID + "/refresh": answer(200, running),
		"DELETE /system/api/leases/" + leaseID:            answer(200, `{"id":"`+leaseID+`","state":"bogus"}`),
		"DELETE /system/api/work-volumes/desk-p":          answer(202, ``),
		"DELETE /system/api/work-volumes/desk-q":          answer(500, ``),
		"DELETE /system/api/work-volumes/desk-none":       answer(404, `{"code":"NO_SUCH_WORK_VOLUME","message":"No work volume desk-none"}`),
		"GET /system/api/leases/" + unknownLease:          answer(404, `{"code":"NO_SUCH_LEASE","message":"No lease `+unknownLease+`"}`),
		"GET /system/api/targets": answer(200, `[{"id":"`+leaseID+`","name":"lab","engineId":" e ","hostname":"h",`+
			`"reservations":{"desk":2}},{"id":"no"}]`),
	})
	if l, err := c.List(bg); err != nil || len(l) != 1 || l[0].State != systemleases.Running {
		t.Fatal(l, err)
	}
	if l, err := c.Get(bg, leaseID); err != nil || l.State != systemleases.Running {
		t.Fatal(l, err)
	}
	if l, err := c.Get(bg, unknownLease); err != nil || l != nil {
		t.Fatal("a lease qits-system does not know is none", l, err)
	}
	if l, err := c.End(bg, leaseID, ""); err != nil || l.State != systemleases.Unknown {
		t.Fatal(l, err)
	}
	if _, err := c.ReplaceSpec(bg, leaseID, systemleases.Spec{Image: "j"}); err != nil {
		t.Fatal(err)
	}
	if spec := (*got)[len(*got)-1].body["spec"].(map[string]any); spec["image"] != "j" {
		t.Fatal(spec)
	}
	if l, err := c.Refresh(bg, leaseID); err != nil || l == nil {
		t.Fatal(l, err)
	}
	if ok, err := c.PurgeWorkVolume(bg, "desk-p"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := c.PurgeWorkVolume(bg, "desk-none"); ok || err != nil {
		t.Fatal("no such volume", ok, err)
	}
	if ok, err := c.PurgeWorkVolume(bg, "desk-q"); ok || err == nil {
		t.Fatal(ok, err)
	}
	targets, err := c.Targets(bg)
	if err != nil || len(targets) != 2 || targets[0].EngineID != "e" || targets[0].DeskReservation != 2 || targets[1].ID != "" {
		t.Fatal(targets, err)
	}
}

// A lease or a work volume is gone only by its code, or, from a qits-system
// that sends none, by the exact sentence. A desk's lease is dropped on it, so
// any other 404 is a failure (qits-4388).
func TestOnlyA404ThatNamesTheThingIsGone(t *testing.T) {
	const key = "desk-p"
	calls := map[string]struct {
		request, code, sentence string
		call                    func(c *systemleases.Client) (gone bool, err error)
	}{
		"read": {"GET /system/api/leases/" + leaseID, "NO_SUCH_LEASE", "No lease " + leaseID,
			func(c *systemleases.Client) (bool, error) {
				l, err := c.Get(bg, leaseID)
				return l == nil && err == nil, err
			}},
		"end": {"DELETE /system/api/leases/" + leaseID, "NO_SUCH_LEASE", "No lease " + leaseID,
			func(c *systemleases.Client) (bool, error) {
				l, err := c.End(bg, leaseID, "")
				return l == nil && err == nil, err
			}},
		"purge": {"DELETE /system/api/work-volumes/" + key, "NO_SUCH_WORK_VOLUME", "No work volume " + key,
			func(c *systemleases.Client) (bool, error) {
				ok, err := c.PurgeWorkVolume(bg, key)
				return !ok && err == nil, err
			}},
	}
	for name, k := range calls {
		for what, a := range map[string]struct {
			status int
			body   string
			gone   bool
		}{
			"the code":                        {404, `{"code":"` + k.code + `","message":"reworded"}`, true},
			"the sentence and no code":        {404, `{"message":"` + k.sentence + `"}`, true},
			"another code with the sentence":  {404, `{"code":"NO_SUCH_ROUTE","message":"` + k.sentence + `"}`, false},
			"another sentence":                {404, `{"message":"` + k.sentence + ` that waits or runs"}`, false},
			"another thing's code":            {404, `{"code":"NO_SUCH_EXEC","message":"No exec x"}`, false},
			"no body":                         {404, ``, false},
			"a proxy's page":                  {404, `<html>404 page not found</html>`, false},
			"the code with another status":    {500, `{"code":"` + k.code + `","message":"` + k.sentence + `"}`, false},
			"the sentence of another service": {404, `{"error":"` + k.sentence + `"}`, false},
		} {
			c, _ := fake(t, map[string]func() (int, string){k.request: answer(a.status, a.body)})
			gone, err := k.call(c)
			var refused *systemleases.Refused
			if gone != a.gone || !a.gone && (!errors.As(err, &refused) || refused.Status != a.status) {
				t.Errorf("%s, %s: gone %v, error %v; want gone %v", name, what, gone, err, a.gone)
			}
		}
	}
}

func TestAnEmptyOrUnreadableAnswer(t *testing.T) {
	c, _ := fake(t, map[string]func() (int, string){
		"GET /system/api/leases":  answer(200, ``),
		"GET /system/api/targets": answer(200, `{}`),
		"POST /system/api/leases": answer(201, `[]`),
	})
	if l, err := c.List(bg); err != nil || len(l) != 0 {
		t.Fatal(l, err)
	}
	if _, err := c.Targets(bg); err == nil || !strings.Contains(err.Error(), "unreadable") {
		t.Fatal(err)
	}
	if _, err := c.Create(bg, systemleases.Request{ProjectID: "p"}); err == nil {
		t.Fatal("a lease that is no object", err)
	}
	c2, _ := fake(t, map[string]func() (int, string){"GET /system/api/leases": answer(200, `[[]]`)})
	if _, err := c2.List(bg); err == nil {
		t.Fatal(err)
	}
}

func TestStateAndWorkKey(t *testing.T) {
	for in, want := range map[string]string{" running ": "RUNNING", "ended": "ENDED", "": "UNKNOWN", "later": "UNKNOWN"} {
		if got := systemleases.State(in); got != want {
			t.Fatal(in, got)
		}
	}
	if systemleases.WorkKey("p") != "desk-p" {
		t.Fatal()
	}
}

// A spec holds credentials: printed, it names the image and user only.
func TestASpecPrintsNoCredential(t *testing.T) {
	s := systemleases.Spec{Image: "i", User: "1000", Env: map[string]string{"QITS_TOKEN": "secret"}}
	for _, text := range []string{fmt.Sprint(s), fmt.Sprintf("%v %+v %#v %s", s, s, s, s)} {
		if strings.Contains(text, "secret") {
			t.Fatal(text)
		}
	}
}

// The capacity read (Java HttpSystemLeases.capacity): the sum and each
// target; an answer without a whole grantable, or no answer, is an error.
func TestCapacity(t *testing.T) {
	body := `{"slotType":"WORKSPACE","grantable":2,"held":3,"queued":1,"targets":[{"name":"lab","held":3,"grantable":0,` +
		`"detail":" target lab has no free WORKSPACE slot "},{"name":"ws","grantable":2,"held":"x"}]}`
	c, got := fake(t, map[string]func() (int, string){"GET /system/api/targets/capacity": answer(200, body)})
	capacity, err := c.Capacity(bg, systemleases.WorkspaceSlot)
	if err != nil || capacity.Grantable != 2 || capacity.Held != 3 || capacity.Queued != 1 || len(capacity.Targets) != 2 ||
		capacity.Targets[0].Detail != "target lab has no free WORKSPACE slot" || capacity.Targets[1].Held != 0 {
		t.Fatalf("%+v %v", capacity, err)
	}
	if (*got)[0].path != "/system/api/targets/capacity?slotType=WORKSPACE" || (*got)[0].auth != "Bearer tok" {
		t.Fatal(*got)
	}
	for _, bad := range []string{``, `[]`, `{"grantable":"2"}`, `{"grantable":1.5}`} {
		c, _ := fake(t, map[string]func() (int, string){"GET /system/api/targets/capacity": answer(200, bad)})
		if _, err := c.Capacity(bg, systemleases.WorkspaceSlot); err == nil {
			t.Error(bad)
		}
	}
	c, _ = fake(t, map[string]func() (int, string){"GET /system/api/targets/capacity": answer(503, `{}`)})
	if _, err := c.Capacity(bg, systemleases.WorkspaceSlot); err == nil {
		t.Fatal("refused")
	}
}
