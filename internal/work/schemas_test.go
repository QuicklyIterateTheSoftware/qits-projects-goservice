package work

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
)

func golden(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "golden-masters", filepath.FromSlash(path)))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestTicketSchemasMatchTheGoldenMasters(t *testing.T) {
	for door, file := range map[string]string{
		apigen.GetWorkArchetypeSchemaDoorCreate.String():     "the-archetype-registry/getWorkArchetypeSchema.json",
		apigen.GetWorkArchetypeSchemaDoorUpdate.String():     "the-archetype-registry-s-update-schema/getWorkArchetypeSchema.json",
		apigen.GetWorkArchetypeSchemaDoorTransition.String(): "the-archetype-registry-s-transition-schema/getWorkArchetypeSchema.json",
	} {
		got, err := ojson.Marshal(Schema(apigen.ArchetypeTicket.String(), door))
		if err != nil {
			t.Fatal(err)
		}
		if want := golden(t, file); string(got) != want {
			t.Errorf("%s differs:\n got %s\nwant %s", door, got, want)
		}
	}
}

func TestEverySchemaIsAnObjectSchema(t *testing.T) {
	for _, a := range lifecycle.Archetypes {
		for _, d := range []string{apigen.GetWorkArchetypeSchemaDoorCreate.String(), apigen.GetWorkArchetypeSchemaDoorUpdate.String(), apigen.GetWorkArchetypeSchemaDoorTransition.String()} {
			raw, err := ojson.Marshal(Schema(a, d))
			if err != nil || !strings.Contains(string(raw), `"title":"`+a+" "+d+`"`) {
				t.Fatalf("%s %s: %s %v", a, d, raw, err)
			}
		}
	}
	feature, _ := ojson.Marshal(Schema(apigen.ArchetypeFeature.String(), apigen.GetWorkArchetypeSchemaDoorTransition.String()))
	if !strings.Contains(string(feature), `"required":["title","status","membership"]`) ||
		!strings.Contains(string(feature), `"The id of an EPIC (its UUID)."`) {
		t.Fatal(string(feature))
	}
}

func TestCreateRefusalMessages(t *testing.T) {
	body := func(raw string) ojson.Object {
		o, err := ojson.Members([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	for _, c := range []struct {
		archetype, body, want string
	}{
		{apigen.ArchetypeFeature.String(), `{"project":"p","parent":"x","title":"t"}`, "project is not taken: a FEATURE is never a root — name its parent (The id of an EPIC — its UUID or its qualified id (<projectSlug>-<n>).)"},
		{apigen.ArchetypeTicket.String(), `{"parent":"x"}`, "parent is not taken: a TICKET is a root — name its project"},
		{apigen.ArchetypeEpic.String(), `{"dependsOn":"x"}`, dependsOnRetired},
		{apigen.ArchetypeIssue.String(), `{"needs":[]}`, "a ISSUE has no needs"},
		{apigen.ArchetypeEpic.String(), `{"errorIssue":"x"}`, "errorIssue is a ticket's alone: a EPIC is made from no error issue"},
		{apigen.ArchetypeEpic.String(), `{"slug":"x"}`, "slug is server-owned and never written"},
		{apigen.ArchetypeEpic.String(), `{"priority":1}`, "priority is not written at create: a new item starts at 0; rank it through PATCH /projects/api/work/{qualifiedId} or PUT /projects/api/work/{qualifiedId}/priority"},
		{apigen.ArchetypeEpic.String(), `{"outcome":"X"}`, "outcome is not written at create: it is stated with a move into DROPPED, through POST /projects/api/work/{qualifiedId}/status"},
		{apigen.ArchetypeIssue.String(), `{"inspiredBy":"x"}`, "unknown property: inspiredBy"},
		{apigen.ArchetypeFeature.String(), `{"assignee":"x"}`, "a FEATURE has no assignee"},
		{apigen.ArchetypeEpic.String(), `{"status":"x"}`, "status is not written at create: a new EPIC is REPORTED, and moves through POST /projects/api/work/{qualifiedId}/status"},
		{apigen.ArchetypeEpic.String(), `{"supersededBy":"x"}`, "supersededBy is not written at create: it is stated with a move into DROPPED, through POST /projects/api/work/{qualifiedId}/status"},
		{apigen.ArchetypeTask.String(), `{"implementedAt":"x"}`, "implementedAt is not written at create: the marker moves only while the epic is READY_FOR_DEV or IMPLEMENTING, and a create needs it REPORTED"},
		{apigen.ArchetypeEpic.String(), `{"tags":"x"}`, "tags must be an array of tags (RESERVED_FOR_HUMAN, CONDITION), or null"},
		{apigen.ArchetypeEpic.String(), `{"tags":["A",1]}`, "Unknown tags: A, 1 — tags must be one of RESERVED_FOR_HUMAN, CONDITION"},
		{apigen.ArchetypeEpic.String(), `{"tags":["A"]}`, "Unknown tag: A — tags must be one of RESERVED_FOR_HUMAN, CONDITION"},
		{apigen.ArchetypeEpic.String(), `{"needs":{}}`, "needs must be an array of needs, such as {item, status}, or null"},
		{apigen.ArchetypeEpic.String(), `{"needs":[1,{"item":"a","x":1}]}`, "needs[0] must be an object {item, status}; needs[1].x is not a member of a need: item and status; releaseRequest; repository, branch and project; or at"},
		{apigen.ArchetypeEpic.String(), `{"needs":[{"item":"a","at":"b"},{"releaseRequest":1},{"at":"x","branch":"y"}]}`, "needs[0] names more than one kind of need; state each as an entry of its own; needs[1].releaseRequest must be a string; needs[2] names more than one kind of need; state each as an entry of its own"},
		{apigen.ArchetypeEpic.String(), `{"acceptanceCriteria":[1]}`, "acceptanceCriteria must be an array of strings"},
		{apigen.ArchetypeEpic.String(), `{"acceptanceCriteria":[" ","a\nb","a. b. c","a b c d e f g h i j k l m n o p q r s t u"]}`, "acceptanceCriteria[0] is blank; acceptanceCriteria[1] contains a line break; one criterion is one line; acceptanceCriteria[2] has 2 '.' characters; at most one, so one criterion is one sentence; acceptanceCriteria[3] has 20 whitespace characters; fewer than 20 keeps it short"},
		{apigen.ArchetypeTicket.String(), `{"errorIssue":1}`, "errorIssue must be a string, or null to clear it"},
		{apigen.ArchetypeTicket.String(), `{"errorIssue":"x"}`, "errorIssue must be an error issue's fingerprint, 32 lower-case hex digits: x"},
		{apigen.ArchetypeEpic.String(), `{"title":1}`, "title must be a string"},
		{apigen.ArchetypeTicket.String(), `{"ticketType":"X"}`, "ticketType must be one of [BUG, IMPROVEMENT, MAINTENANCE]: X"},
		{apigen.ArchetypeEpic.String(), `{"title":"  "}`, "title must not be blank"},
		{apigen.ArchetypeEpic.String(), `{}`, "title is required"},
	} {
		got := strings.Join(createRefusals(c.archetype, body(c.body)), "; ")
		if !strings.Contains(got, c.want) {
			t.Errorf("%s %s:\n got %s\nwant %s", c.archetype, c.body, got, c.want)
		}
	}
}

func TestSmallRefusals(t *testing.T) {
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	if priorityRefusal(raw(`null`)) != "" || priorityRefusal(raw(`3`)) != "" ||
		priorityRefusal(raw(`1.5`)) == "" || priorityRefusal(raw(`"1"`)) == "" || priorityRefusal(raw(`9999999999`)) == "" {
		t.Fatal("priority")
	}
	if inspiredByRefusal(raw(`null`)) != "" || inspiredByRefusal(raw(`"i"`)) != "" || inspiredByRefusal(raw(`" "`)) == "" {
		t.Fatal("inspiredBy")
	}
	if _, err := parseInstant("2026-01-01T00:00:00"); err == nil {
		t.Fatal("an instant needs its zone")
	}
	if valueRefusal("implementedAt", dateTimeSchema("d"), raw(`"x"`)) != "implementedAt must be an ISO-8601 instant: x" {
		t.Fatal("instant")
	}
	if e := needEntries(raw(`[{"item":1,"status":null}]`), true); len(e) != 1 || *e[0].item != "1" || e[0].status != nil {
		t.Fatal(e)
	}
	if tagsOf(nil, false) != nil || len(tagsOf(raw(`null`), true)) != 0 {
		t.Fatal("tags")
	}
}

// The expected holder is stated where an assignee is changed: not at create,
// and not for a piece of a plan, which has no assignee.
func TestTheSchemasOfTheExpectedHolder(t *testing.T) {
	for _, c := range []struct {
		archetype, door string
		want            bool
	}{{"TICKET", "update", true}, {"EPIC", "transition", true}, {"TICKET", "create", false}, {"TASK", "update", false}, {"FEATURE", "transition", false}} {
		pv, _ := Schema(c.archetype, c.door).Get("properties")
		for _, name := range []string{"expectedAssignee", "expectedAssigneeId"} {
			if _, got := pv.(*ojson.Map).Get(name); got != c.want {
				t.Errorf("%s %s %s: %v", c.archetype, c.door, name, got)
			}
		}
	}
}
