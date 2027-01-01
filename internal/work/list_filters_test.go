package work_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
)

// filterSeed makes the items of burstSeed in project $1 less regular, and puts
// into project $2 a parent, a successor and a needed item of theirs. The times
// are fixed, some of them equal.
const filterSeed = `
update entity set created_at = timestamptz '2026-01-01' + (number / 3) * interval '1 hour', updated_at = timestamptz '2026-02-01' + number * interval '1 minute';

update entity_membership set created_at = timestamptz '2026-01-01';

update work_need set created_at = timestamptz '2026-01-01';

insert into entity (id, project_id, archetype, number, title, slug, slug_scope, status, priority, created_at, updated_at)
select 'x-' || g, $2, case g when 1 then 'EPIC' else 'TICKET' end, 9000 + g, 'Other ' || g, 'other-' || g, $2, 'IMPLEMENTING', 0,
  timestamptz '2026-01-01', timestamptz '2026-01-01' from generate_series(1, 3) g;

update entity_membership set parent_id = 'x-1', position = 1000 + position where child_id in ('e-310', 'e-311');

update entity_membership set position = 5000 - position where child_id in (select 'e-' || g from generate_series(600, 900) g);

update entity set outcome = 'DUPLICATE', superseded_by_entity_id = case when number % 40 = 0 then 'x-2' else 'e-1601' end
where archetype = 'TICKET' and status = 'DROPPED' and number > 4000;

update entity set status = 'OBSOLETE', outcome = 'DUPLICATE', superseded_by_entity_id = 'e-1401' where number between 1410 and 1420;

update entity set error_issue = repeat('a', 32) where number in (1403, 1410, 1600, 1702);

update entity set blocked = true, blocked_by = 'ada', blocked_reason = 'why' where archetype = 'TICKET' and number % 9 = 0;

update entity set agent_waiting_since = timestamptz '2026-01-01', agent_waiting_on = case when number % 2 = 0 then 'CI' end
where archetype = 'TICKET' and number % 11 = 0;

update entity set assignee = ' ada ', assignee_type = 'USER', assignee_id = '00000000-0000-0000-0000-0000000000aa' where number % 97 = 0;

insert into entity_tag (entity_id, tag) select 'e-' || g, 'CONDITION' from generate_series(1524, 5023) g where g % 20 in (3, 17) and g % 3 = 0;

insert into work_need (entity_id, needed_entity_id, status, created_at)
select 'e-' || g, 'x-3', 'DONE', timestamptz '2026-01-01' from generate_series(1600, 5023) g where g % 13 = 0;

insert into work_need (entity_id, needed_entity_id, status, created_at)
select 'e-' || g, 'e-' || (g - 2), 'REPORTED', timestamptz '2025-01-01' from generate_series(1600, 5023) g where g % 17 = 0;
`

// filterValues are values of every filter of a project's list: some that
// answer many items, a few or none.
var filterValues = [][]string{
	{"archetype=EPIC", "archetype=FEATURE", "archetype=task", "archetype=ISSUE", "archetype=TICKET"},
	{"status=DONE", "status=IMPLEMENTING", "status=READY_FOR_DEV", "status=VERIFIED", "status=DROPPED", "status=OPEN", "status=OBSOLETE", "status=REPORTED"},
	{"parent=alpha-1", "parent=alpha-310", "parent=beta-9001", "parent=alpha-5000"},
	{"outcome=WONT_DO", "outcome=DUPLICATE"},
	{"supersededBy=alpha-1601", "supersededBy=beta-9002", "supersededBy=alpha-1401", "supersededBy=alpha-5"},
	{"tag=RESERVED_FOR_HUMAN", "tag=CONDITION"},
	{"assignee=ada", "assignee=agent-1"},
	{"assigneeId=00000000-0000-0000-0000-000000000003", "assigneeId=00000000-0000-0000-0000-0000000000ff"},
	{"unassigned=true"},
	{"active=true"},
	{"errorIssue=" + strings.Repeat("a", 32)},
	{"order=priority"},
	{"limit=1", "limit=7", "limit=200"},
}

func seedFilters(t *testing.T, f *fixture) {
	t.Helper()
	for _, stmt := range strings.Split(burstSeed+";\n\n"+filterSeed, ";\n\n") {
		stmt = strings.ReplaceAll(strings.ReplaceAll(stmt, "$1", "'"+f.alpha+"'"), "$2", "'"+f.beta+"'")
		if strings.TrimSpace(stmt) == "" {
			continue
		}
		if _, err := f.env.Deps.DB.Exec(t.Context(), stmt); err != nil {
			t.Fatalf("%v: %s", err, stmt)
		}
	}
}

// listed is what a filter reads of a list row, and the row as it was sent.
type listed struct {
	Archetype, Status, QualifiedID, CreatedAt  string
	TicketType, Outcome, Assignee, AssigneeID  string
	ParentQualifiedID, SupersededByQualifiedID string
	Tags                                       []string
	Blocked                                    bool
	Number, Priority, UnmetNeeds               int
	Needs                                      []struct{ State string }
	raw                                        string
}

func (r listed) matches(filter, value string) bool {
	switch filter {
	case "archetype":
		return r.Archetype == strings.ToUpper(value)
	case "status":
		return r.Status == value
	case "parent":
		return r.ParentQualifiedID == value
	case "outcome":
		return r.Outcome == value
	case "supersededBy":
		return r.SupersededByQualifiedID == value
	case "tag":
		return slices.Contains(r.Tags, value)
	case "assignee":
		return strings.TrimSpace(r.Assignee) == value
	case "assigneeId":
		return r.AssigneeID == value
	case "errorIssue":
		return slices.Contains([]int{1403, 1410, 1600, 1702}, r.Number) // no list row has it: filterSeed
	case "unassigned":
		return (r.Archetype == "EPIC" || r.Archetype == "TICKET") && strings.TrimSpace(r.Assignee) == "" && !r.Blocked && len(r.Tags) == 0 &&
			!slices.ContainsFunc(r.Needs, func(n struct{ State string }) bool { return n.State == "OPEN" }) &&
			slices.Contains([]string{"REPORTED", "READY_FOR_DEV", "IMPLEMENTING", "IMPLEMENTED", "VERIFYING"}, r.Status)
	case "active":
		return !slices.Contains([]string{"VERIFIED", "DONE", "DROPPED"}, r.Status)
	}
	return true // order and limit
}

// A filtered list has the rows of the whole list that match, byte for byte and
// in its order, for each filter alone and with each other one: a list with a
// filter reads its items on another way (qits-5573).
func TestAFilteredListIsTheWholeListFiltered(t *testing.T) {
	f := setup(t)
	seedFilters(t, f)
	read := func(query string) (rows []listed, truncated bool) {
		t.Helper()
		code, body := f.env.Call(t, "GET", api+"/projects/alpha/work"+query, f.admin, nil)
		var answer struct {
			Entities  []json.RawMessage
			Truncated bool
		}
		if err := json.Unmarshal(body, &answer); err != nil || code != 200 {
			t.Fatalf("%s: %d %v %.300s", query, code, err, body)
		}
		for _, raw := range answer.Entities {
			r := listed{raw: string(raw)}
			if err := json.Unmarshal(raw, &r); err != nil {
				t.Fatal(err)
			}
			rows = append(rows, r)
		}
		return rows, answer.Truncated
	}
	whole, _ := read("")
	if len(whole) != burstItems {
		t.Fatalf("%d items", len(whole))
	}
	check := func(params ...string) int {
		t.Helper()
		query := "?" + strings.Join(params, "&")
		var want []listed
		for _, r := range whole {
			if !slices.ContainsFunc(params, func(p string) bool { name, value, _ := strings.Cut(p, "="); return !r.matches(name, value) }) {
				want = append(want, r)
			}
		}
		if slices.Contains(params, "order=priority") {
			sort.SliceStable(want, func(i, j int) bool {
				a, b := want[i], want[j]
				switch {
				case (a.TicketType == "BUG") != (b.TicketType == "BUG"):
					return a.TicketType == "BUG"
				case a.Priority != b.Priority:
					return a.Priority > b.Priority
				case a.CreatedAt != b.CreatedAt:
					return a.CreatedAt < b.CreatedAt
				}
				return a.Number < b.Number // four digits each, so as the ids are
			})
		}
		cut := false
		for _, p := range params {
			var limit int
			if n, _ := fmt.Sscanf(p, "limit=%d", &limit); n == 1 && len(want) > limit {
				want, cut = want[:limit], true
			}
		}
		got, truncated := read(query)
		if len(got) != len(want) || truncated != cut {
			t.Errorf("%s: %d items (truncated %v), want %d (%v)", query, len(got), truncated, len(want), cut)
			return len(got)
		}
		for i := range got {
			if got[i].raw != want[i].raw {
				t.Errorf("%s: item %d is\n%s\nwant\n%s", query, i, got[i].raw, want[i].raw)
				break
			}
		}
		return len(got)
	}
	for i, values := range filterValues {
		some := 0
		for _, v := range values {
			some += check(v)
		}
		if some == 0 {
			t.Errorf("%v answers nothing: the case proves nothing", values)
		}
		for _, others := range filterValues[i+1:] {
			// The two refused pairs: a holder and unassigned.
			if strings.HasPrefix(values[0], "assignee") && others[0] == "unassigned=true" {
				continue
			}
			check(values[len(values)-1], others[0])
		}
	}
	for _, params := range [][]string{
		{"archetype=TICKET", "status=IMPLEMENTING", "active=true"}, {"archetype=TICKET", "status=READY_FOR_DEV", "unassigned=true", "order=priority", "limit=7"},
		{"archetype=TICKET", "status=DROPPED", "supersededBy=alpha-1601", "limit=7"}, {"archetype=TASK", "parent=alpha-310", "active=true"},
		{"tag=CONDITION", "active=true", "order=priority"}, {"archetype=TICKET", "assignee=ada", "active=true", "order=priority"},
	} {
		check(params...)
	}
}
