package events_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
)

type bus struct {
	got []eventstream.Event
	err error
}

func (b *bus) Publish(_ context.Context, e eventstream.Event) (string, error) {
	b.got = append(b.got, e)
	return "", b.err
}

func TestPublish(t *testing.T) {
	b := &bus{}
	p := &events.Publisher{Bus: b}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	p.Publish(context.Background(), events.NameProjectCreated, at, events.ProjectCreated{})
	p.Publish(context.Background(), events.NameProjectDeleted, time.Time{}, nil)
	if len(b.got) != 2 || b.got[0].Name != "ProjectCreated" || !b.got[0].OccurredAt.Equal(at) || b.got[1].OccurredAt.IsZero() {
		t.Fatalf("%+v", b.got)
	}
}

func TestPublishNeverFails(t *testing.T) {
	var nilP *events.Publisher
	nilP.Publish(context.Background(), events.NameEntityCreated, time.Now(), nil)
	(&events.Publisher{}).Publish(context.Background(), events.NameEntityCreated, time.Now(), nil)
	var buf bytes.Buffer
	p := &events.Publisher{Bus: &bus{err: errors.New("down")}, Log: slog.New(slog.NewTextHandler(&buf, nil))}
	p.Publish(context.Background(), events.NameEntityCreated, time.Now(), nil)
	if !bytes.Contains(buf.Bytes(), []byte("neither delivered nor stored")) {
		t.Fatalf("log: %s", buf.String())
	}
	(&events.Publisher{Bus: &bus{err: errors.New("down")}}).Publish(context.Background(), events.NameEntityCreated, time.Now(), nil)
}

// An event goes out with its retention, and one without is not published.
func TestPublishDeclaresTheKeep(t *testing.T) {
	b := &bus{}
	var buf bytes.Buffer
	p := &events.Publisher{Bus: b, Log: slog.New(slog.NewTextHandler(&buf, nil))}
	p.Publish(context.Background(), events.NameProjectChanged, time.Now(), nil)
	p.Publish(context.Background(), "X", time.Now(), nil)
	if len(b.got) != 1 || b.got[0].Keep != eventstream.KeepForever || !strings.Contains(buf.String(), "declared retention") {
		t.Fatalf("%+v, log: %s", b.got, buf.String())
	}
}

// Every published name, and no name that is only read, has a retention.
func TestEveryPublishedEventHasAKeep(t *testing.T) {
	for _, name := range eventNames(t) {
		if _, ok := events.Keeps[name]; ok == slices.Contains(read, name) {
			t.Errorf("%s: in Keeps %v", name, ok)
		}
	}
	for name, keep := range events.Keeps {
		if !keep.Declared() {
			t.Errorf("%s declares no retention", name)
		}
	}
}

func TestInstant(t *testing.T) {
	base := time.Date(2026, 7, 1, 12, 0, 0, 0, time.FixedZone("x", 3600))
	for _, c := range []struct {
		ns   int
		want string
	}{
		{0, "2026-07-01T11:00:00Z"},
		{120_000_000, "2026-07-01T11:00:00.120Z"},
		{120_500_000, "2026-07-01T11:00:00.120500Z"},
		{120_500_001, "2026-07-01T11:00:00.120500001Z"},
	} {
		if got := events.Instant(base.Add(time.Duration(c.ns))); got != c.want {
			t.Errorf("%d: %s", c.ns, got)
		}
	}
	if events.InstantPtr(nil) != nil || *events.InstantPtr(&base) != "2026-07-01T11:00:00Z" {
		t.Fatal("ptr")
	}
}

// payloads is one payload of every event this service publishes, by name.
var payloads = map[string]any{
	events.NameProjectCreated: events.ProjectCreated{}, events.NameProjectChanged: events.ProjectChanged{},
	events.NameProjectDeleted: events.ProjectDeleted{}, events.NameEntityCreated: events.EntityCreated{},
	events.NameEntityAssigned: events.EntityAssigned{}, events.NameEntityTransitioned: events.EntityTransitioned{},
	events.NameWorkNeedMet: events.WorkNeedMet{}, events.NameEntityBlockChanged: events.EntityBlockChanged{},
	events.NameEntityCommented: events.EntityCommented{}, events.NameIdeaCreated: events.IdeaChanged{},
	events.NameIdeaUpdated: events.IdeaChanged{}, events.NameIdeaArchived: events.IdeaChanged{},
	events.NameIdeaUnarchived: events.IdeaChanged{}, events.NamePitchChanged: events.PitchChanged{},
	events.NameRefinementRoomChanged: events.RefinementRoomChanged{}, events.NameNamedAgentStateChanged: events.NamedAgentStateChanged{},
}

// read are the events of qits-release this service only reads.
var read = []string{events.NameReleaseRequestThreadCommented, events.NameApprovalRequirementChanged,
	events.NameReleaseRequestStateChanged, events.NameReleaseRequestStalled}

// eventNames are the values of the package's Name constants.
func eventNames(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "events.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	ast.Inspect(file, func(n ast.Node) bool {
		if v, ok := n.(*ast.ValueSpec); ok && strings.HasPrefix(v.Names[0].Name, "Name") {
			name, err := strconv.Unquote(v.Values[0].(*ast.BasicLit).Value)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, name)
		}
		return true
	})
	return out
}

// fieldsOf are the wire fields of t, one list per object: its own and those
// of the objects in it.
func fieldsOf(t reflect.Type) [][]string {
	var own []string
	var out [][]string
	for _, f := range reflect.VisibleFields(t) {
		tag, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		own = append(own, tag)
		inner := f.Type
		for inner.Kind() == reflect.Slice || inner.Kind() == reflect.Pointer {
			inner = inner.Elem()
		}
		if inner.Kind() == reflect.Struct {
			out = append(out, fieldsOf(inner)...)
		}
	}
	return append(out, own)
}

// Every event that names a project, repository, work item or idea by its
// technical id has a field for the readable one beside it, and an id of a new
// kind has to be judged here (qits-4970).
func TestEveryEventHasTheReadableIDs(t *testing.T) {
	beside := map[string]string{
		"entityId": "qualifiedId", "workId": "qualifiedId", "ideaId": "qualifiedId", "rootEntityId": "rootQualifiedId",
		"parentId": "parentQualifiedId", "neededEntityId": "neededQualifiedId", "neededBy": "neededByQualifiedIds",
		"repositoryId": "repositoryName",
	}
	// Ids of things that have no readable one.
	others := []string{"eventId", "commentId", "refinementId", "pitchId", "commandId", "sessionId", "assigneeId", "previousAssigneeId"}
	// Everywhere else projectId is itself the slug.
	withID := []string{events.NameProjectCreated, events.NameProjectChanged, events.NameProjectDeleted}
	for _, name := range eventNames(t) {
		p, ok := payloads[name]
		if !ok {
			if !slices.Contains(read, name) {
				t.Errorf("%s has no payload in this test", name)
			}
			continue
		}
		for _, fields := range fieldsOf(reflect.TypeOf(p)) {
			for _, f := range fields {
				want := beside[f]
				if f == "projectId" && slices.Contains(withID, name) {
					want = "slug"
				}
				switch {
				case want != "" && !slices.Contains(fields, want):
					t.Errorf("%s has %s and no %s", name, f, want)
				case want == "" && f != "projectId" && strings.HasSuffix(f, "Id") && !strings.HasSuffix(strings.ToLower(f), "qualifiedid") &&
					!slices.Contains(others, f):
					t.Errorf("%s has %s: name its readable id in this test", name, f)
				}
			}
		}
	}
}

// A readable id the service does not know is null, which the eventstream
// library leaves out; it is not sent empty.
func TestAnUnknownReadableIDIsLeftOut(t *testing.T) {
	for _, c := range []struct {
		payload any
		fields  []string
	}{
		{events.EntityCreated{}, []string{"rootQualifiedId"}},
		{events.EntityCommented{}, []string{"rootQualifiedId", "neededByQualifiedIds"}},
		{events.EntityAssigned{}, []string{"neededByQualifiedIds"}},
		{events.EntityBlockChanged{}, []string{"neededByQualifiedIds"}},
		{events.TransitionedEntity{}, []string{"neededByQualifiedIds"}},
		{events.IdeaChanged{}, []string{"qualifiedId"}},
		{events.PitchChanged{}, []string{"repositoryName"}},
	} {
		raw, err := json.Marshal(c.payload)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		for _, f := range c.fields {
			if v, ok := got[f]; !ok || v != nil {
				t.Errorf("%T: %s is %v", c.payload, f, v)
			}
		}
	}
}
