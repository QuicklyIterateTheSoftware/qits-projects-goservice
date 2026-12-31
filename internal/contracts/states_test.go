package contracts_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The provider states of the Java service (ProviderStates in qits-projects-service's tests), each
// seeded as the Java state seeds it: the same rows in the same order, written through this
// service's APIs as the seeder, a person named contract-seeder. Where Java writes a row the APIs
// refuse to anybody (a ticket's DONE is the platform's, an agent's wait is qits-workspaces'
// report, a VERIFIED written straight into the row), the seed writes the row in SQL, as Java does.

// seeded is what a state hands the replay: its params, by name, and the random tokens it put into
// slugs, which the freezer numbers as the Java recorder does.
type seeded struct {
	params map[string]string
	tokens []string
}

// The Java fixtures.
const (
	seederName = "contract-seeder"
	personName = "dana.weber"
	agentName  = "qits-agent"
	devName    = "dev"
)

var criteria = []string{"It does what it says."}

// registered is the dns registrar of the states: every record registers.
type registered struct{}

func (registered) RegisterNow(context.Context, string, string, string, string, string) (string, string, error) {
	return "REGISTERED", "", nil
}

// figurePNG is Java's FIGURE_PNG: a 1x1 PNG.
var figurePNG, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")

// backend is the service in one state, with its fakes and the callers that seed it.
type backend struct {
	t        testing.TB
	env      *testkit.Env
	githost  *testkit.Githost
	agents   *testkit.Workspaces
	consumer string // the recorded caller: the person dev with qits:admin and qits:system
	bearers  map[string]string
}

func newBackend(t testing.TB) *backend {
	t.Helper()
	b := &backend{t: t, githost: &testkit.Githost{}, agents: &testkit.Workspaces{}, bearers: map[string]string{}}
	b.env = testkit.StartWith(t, func(d *app.Deps) {
		d.Githost = b.githost
		d.Workspaces = b.agents
		d.Assignees = testkit.NewHolders(personName).AddAgents("developer").Directory()
		// No agent runs in a recorded state, so a move tells nobody.
		b.agents.Outcome = workspaces.NoAgent
		d.Turns = b.agents
		d.Registrar = registered{}
	})
	b.consumer = b.env.Idp.Person(t, "qits:admin", "qits:system")
	return b
}

// as is a person's bearer, by name, with qits:admin and qits:system.
func (b *backend) as(name string) string {
	if tok, ok := b.bearers[name]; ok {
		return tok
	}
	tok := b.env.Idp.MintClaims(b.t, map[string]any{"credential_type": "cli", "preferred_username": name, "sub": name},
		"qits:admin", "qits:system")
	b.bearers[name] = tok
	return tok
}

// call sends a seed request and fails on anything but a 2xx.
func (b *backend) call(who, method, path string, body any) map[string]any {
	b.t.Helper()
	status, raw := b.env.Call(b.t, method, "/projects/api"+path, b.as(who), body)
	if status/100 != 2 {
		b.t.Fatalf("seeding: %s %s as %s answered %d: %s", method, path, who, status, raw)
	}
	out := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			b.t.Fatalf("seeding: %s %s answered no JSON object: %s", method, path, raw)
		}
	}
	return out
}

// sql runs a seed statement Java runs on the row itself.
func (b *backend) sql(query string, args ...any) {
	b.t.Helper()
	if _, err := b.env.Deps.DB.Exec(context.Background(), query, args...); err != nil {
		b.t.Fatalf("seeding: %s: %v", query, err)
	}
}

// bootSurfaces seeds every shipped surface, as the Java boot does.
func (b *backend) bootSurfaces() {
	if n := (agentconfig.Service{D: b.env.Deps}).SeedSurfaces(context.Background()); n != 10 {
		b.t.Fatalf("seeding: %d surfaces seeded, not 9", n)
	}
}

// reportCapabilities records a container's report, as the desk keeper does.
func (b *backend) reportCapabilities(report string) {
	b.t.Helper()
	var r workspaces.CapabilityReport
	if err := json.Unmarshal([]byte(report), &r); err != nil {
		b.t.Fatal(err)
	}
	if _, err := (agentconfig.Service{D: b.env.Deps}).Record(context.Background(), r); err != nil {
		b.t.Fatalf("seeding: a capability report: %v", err)
	}
}

// token is eight random hex characters, as Java's token().
func token() string {
	raw := make([]byte, 4)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}

// project is Java's project(name, slug, state): a project with the fixed dns record, and the
// githost knowing its wrapper.
type project struct{ id, slug string }

func (b *backend) project(name, slug, state string) project {
	b.t.Helper()
	out := b.call(seederName, "POST", "/projects", map[string]any{
		"name": name, "slug": slug, "description": "Seeded by the provider state '" + state + "'.",
		"dns": map[string]any{"domain": "example.test.eu", "type": "A", "value": "203.0.113.9"},
	})
	id := out["project"].(map[string]any)["id"].(string)
	// The wrapper's id is a UUID, as Java's repository rows are: a refinement room answers it.
	wrapper := slug + "-" + slug
	b.githost.Repos = append(b.githost.Repos, githost.Repository{ID: ids.New().String(), ProjectSlug: slug, Name: &wrapper})
	return project{id: id, slug: slug}
}

// contract is Java's project(token, state): "Contract project", slug contract-<token>.
func (b *backend) contract(tok, state string) project {
	return b.project("Contract project", "contract-"+tok, state)
}

// repo is a repository of the project, which the githost knows.
func (b *backend) repo(p project, name, archetype string) string {
	id := ids.New().String()
	b.githost.Repos = append(b.githost.Repos, githost.Repository{ID: id, ProjectSlug: p.slug, Name: &name, Archetype: &archetype})
	return id
}

// item is a seeded work item.
type item struct {
	id, qid, archetype string
}

// page is a new dossier page of the epic or ticket; its id.
func (b *backend) page(owner item, title, body string) string {
	return b.call(seederName, "POST", "/work/"+owner.qid+"/dossier", map[string]any{"title": title, "body": body})["id"].(string)
}

// idea is a new idea of p, its row's id: the answer has the logical id alone, and the recorded
// requests name an idea by both. description and enabledBy are left out when "".
func (b *backend) idea(p project, title, description, enabledBy string) string {
	body := map[string]any{"project": p.id, "title": title}
	if description != "" {
		body["description"] = description
	}
	if enabledBy != "" {
		body["enabledBy"] = enabledBy
	}
	qid := b.call(seederName, "POST", "/ideas", body)["qualifiedId"].(string)
	var id string
	if err := b.env.Deps.DB.QueryRow(b.t.Context(), "select id from idea where project_id = $1 and number = $2::int", p.id,
		qid[strings.LastIndex(qid, "-")+1:]).Scan(&id); err != nil {
		b.t.Fatal(err)
	}
	return id
}

func (b *backend) create(who string, body map[string]any) item {
	b.t.Helper()
	out := b.call(who, "POST", "/work", body)
	it := item{qid: out["qualifiedId"].(string), archetype: out["archetype"].(string)}
	// The answer has the qualified id alone; the recorded requests name an item by its row's id too.
	if err := b.env.Deps.DB.QueryRow(b.t.Context(), "select e.id from entity e join project p on p.id = e.project_id where p.slug || '-' || e.number = $1",
		it.qid).Scan(&it.id); err != nil {
		b.t.Fatal(err)
	}
	return it
}

// ticket is Java's ticket(project, title): a BUG with the seeded impetus and the criteria.
func (b *backend) ticket(p project, title string) item {
	return b.create(seederName, map[string]any{"archetype": "TICKET", "project": p.id, "title": title,
		"impetus": "Seeded work.", "ticketType": "BUG", "acceptanceCriteria": criteria})
}

// fullTicket is EntityWrite.ticket(title, impetus, description, type, assignee) with the criteria.
func (b *backend) fullTicket(p project, title, impetus string, description *string, kind string, assignee *string) item {
	return b.create(seederName, map[string]any{"archetype": "TICKET", "project": p.id, "title": title,
		"impetus": impetus, "description": description, "ticketType": kind, "assignee": assignee,
		"acceptanceCriteria": criteria})
}

// epic is EntityWrite.epic(title, description) with the criteria.
func (b *backend) epic(p project, title, description string) item {
	return b.create(seederName, map[string]any{"archetype": "EPIC", "project": p.id, "title": title,
		"description": description, "acceptanceCriteria": criteria})
}

func (b *backend) feature(parent item, title, description string) item {
	return b.create(seederName, map[string]any{"archetype": "FEATURE", "parent": parent.id, "title": title,
		"description": description})
}

func (b *backend) task(parent item, repo, title, description string) item {
	return b.create(seederName, map[string]any{"archetype": "TASK", "parent": parent.id, "title": title,
		"description": description, "repositoryId": repo})
}

// move is one status move as the seeder; extra carries an outcome or a successor.
func (b *backend) move(it item, target string, extra ...string) {
	b.t.Helper()
	body := map[string]any{"target": target}
	for i := 0; i+1 < len(extra); i += 2 {
		body[extra[i]] = extra[i+1]
	}
	b.call(seederName, "POST", "/work/"+it.qid+"/status", body)
}

var walkOrder = []string{"REPORTED", "REFINED", "READY_FOR_DEV", "IMPLEMENTING", "IMPLEMENTED", "VERIFYING", "VERIFIED", "DONE"}

func (b *backend) status(it item) string {
	return b.call(seederName, "GET", "/work/"+it.qid, nil)["status"].(string)
}

// walk is Java's walk: one step at a time along the walk to target. A ticket's DONE is the
// platform's, which no API grants; Java's service layer writes it, so the seed writes the row.
func (b *backend) walk(it item, target string) {
	b.t.Helper()
	from := slices.Index(walkOrder, b.status(it))
	to := slices.Index(walkOrder, target)
	for step := from + 1; step <= to; step++ {
		if it.archetype == "TICKET" && walkOrder[step] == "DONE" {
			b.sql("update entity set status = 'DONE', updated_at = now() where id = $1", it.id)
			continue
		}
		b.move(it, walkOrder[step])
	}
}

// dropped is a drop with an outcome (and a successor).
func (b *backend) drop(it item, outcome string, supersededBy *item) {
	if supersededBy != nil {
		b.move(it, "DROPPED", "outcome", outcome, "supersededBy", supersededBy.qid)
		return
	}
	b.move(it, "DROPPED", "outcome", outcome)
}

// moveTo is Java's moveTo: a walk, or a drop with WONT_DO.
func (b *backend) moveTo(it item, status string) {
	if status == "DROPPED" {
		b.drop(it, "WONT_DO", nil)
		return
	}
	b.walk(it, status)
}

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

// implemented is Java's implemented(id): the implementedAt marker, written now.
func (b *backend) implemented(it item) {
	b.call(seederName, "PATCH", "/work/"+it.qid, map[string]any{"implementedAt": now()})
}

// markImplementing is Java's markImplementing(task, by): the implementingAt marker.
func (b *backend) markImplementing(it item, by string) {
	b.call(by, "PATCH", "/work/"+it.qid, map[string]any{"implementingAt": now()})
}

func (b *backend) patch(it item, body map[string]any) {
	b.call(seederName, "PATCH", "/work/"+it.qid, body)
}

func (b *backend) comment(it item, body, by string) string {
	return b.call(by, "POST", "/work/"+it.qid+"/comments", map[string]any{"body": body})["comment"].(map[string]any)["id"].(string)
}

func str(s string) *string { return &s }

func ptr[T any](v T) *T { return &v }

func params(kv ...string) map[string]string {
	out := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i]] = kv[i+1]
	}
	return out
}

// stateSetup seeds one state and answers its params.
type stateSetup func(t testing.TB, b *backend, state string) seeded

// stateSetups are the states by their slug.
var stateSetups = map[string]stateSetup{
	"no-projects-exist":           func(testing.TB, *backend, string) seeded { return seeded{params: params()} },
	"the-development-guide-ships": func(testing.TB, *backend, string) seeded { return seeded{params: params()} },
	"the-archetype-registry":      func(testing.TB, *backend, string) seeded { return seeded{params: params()} },
	"the-archetype-registry-s-update-schema": func(testing.TB, *backend, string) seeded {
		return seeded{params: params()}
	},
	"the-archetype-registry-s-transition-schema": func(testing.TB, *backend, string) seeded {
		return seeded{params: params()}
	},
	"no-entity-with-the-given-id": func(testing.TB, *backend, string) seeded {
		return seeded{params: params("entityId", ids.New().String())}
	},
	"no-project-with-the-given-id": func(testing.TB, *backend, string) seeded {
		return seeded{params: params("projectId", ids.New().String(), "repoName", "contract-service")}
	},
	// The bootstrap creates the platform's own project on a fresh platform (qits-3398): the Go
	// service has no startup self-seed. Its dns record points the project's domain at the node.
	"no-qits-project-exists": func(testing.TB, *backend, string) seeded {
		return seeded{params: params("dnsDomain", "qits.example.test", "dnsValue", "node.example.test")}
	},
	"a-project-slug-that-names-no-project": func(testing.TB, *backend, string) seeded {
		tok := token()
		return seeded{params: params("slug", "contract-"+tok), tokens: []string{tok}}
	},
	"every-agent-surface-at-its-shipped-default": func(t testing.TB, b *backend, state string) seeded {
		b.bootSurfaces()
		return seeded{params: params("surface", "project.work")}
	},
	"an-agent-surface-with-a-saved-revision": func(t testing.TB, b *backend, state string) seeded {
		b.bootSurfaces()
		// The boot's revision goes, so the trail is the one save.
		b.sql("delete from agent_surface_configuration_revision where surface_key = 'project.work'")
		b.call(seederName, "PUT", "/agent-surfaces/project.work", map[string]any{
			"harness": "CLAUDE", "model": "", "effort": "", "remoteControl": true, "permissionMode": "SKIP_PERMISSIONS",
			"activityTracking": true, "systemPrompt": "", "initialPrompt": "",
			"mcpServers": []any{map[string]any{"server": "qits"}}, "externalMcpServers": []any{},
		})
		return seeded{params: params("surface", "project.work")}
	},
	// The catalog state's entry takes no credential, so its credential deletes
	// (qits-3436); the entry that names it is the next state's.
	"an-external-mcp-server-in-the-catalog": func(t testing.TB, b *backend, state string) seeded {
		b.bootSurfaces()
		b.call(seederName, "PUT", "/agent-mcp-catalog/credentials/env.WEATHER_TOKEN", map[string]any{"value": "Bearer contract-placeholder"})
		b.call(seederName, "PUT", "/agent-mcp-catalog/weather", map[string]any{
			"displayName": "Weather", "url": "https://mcp.weather.example.test/sse", "headerName": "",
			"credentialKey": "", "allowedTools": []any{"forecast"},
		})
		return seeded{params: params("catalogKey", "weather", "credentialKey", "env.WEATHER_TOKEN")}
	},
	"an-mcp-credential-a-catalog-entry-names": func(t testing.TB, b *backend, state string) seeded {
		b.bootSurfaces()
		b.call(seederName, "PUT", "/agent-mcp-catalog/credentials/env.WEATHER_TOKEN", map[string]any{"value": "Bearer contract-placeholder"})
		b.call(seederName, "PUT", "/agent-mcp-catalog/weather", map[string]any{
			"displayName": "Weather", "url": "https://mcp.weather.example.test/sse", "headerName": "Authorization",
			"credentialKey": "env.WEATHER_TOKEN", "allowedTools": []any{"forecast"},
		})
		return seeded{params: params("catalogKey", "weather", "credentialKey", "env.WEATHER_TOKEN")}
	},
	"a-container-reported-its-harness-capabilities": func(t testing.TB, b *backend, state string) seeded {
		b.bootSurfaces()
		b.reportCapabilities(`{"reportedBy":"contract-daemon","imageVersion":"2026.101.0",` +
			`"capabilities":[{"harness":"CLAUDE","harnessVersion":"2.1.0 (Claude Code)","models":["opus","sonnet","haiku"],` +
			`"modelsEnumerated":false,"effortSupported":true,"effortLevels":["low","medium","high"],"authenticated":true,` +
			`"authDetail":"Signed in.","probeFailed":false,"probeDetail":""}]}`)
		return seeded{params: params()}
	},
	"a-project-exists":       projectOnly,
	"a-project-with-no-work": projectOnly,
	"a-project-named-by-its-slug": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		return seeded{params("projectId", p.id, "slug", p.slug), []string{tok}}
	},
	"a-project-named-by-its-name": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.project("Contract-"+tok, "contract-"+tok, state)
		return seeded{params("name", "Contract-"+tok, "projectId", p.id), []string{tok}}
	},
	"two-projects-exist": twoProjectsExist,
	// qits-5428: one agent holds an open ticket of each and a closed one.
	"work-of-two-projects-that-one-agent-holds": func(t testing.TB, b *backend, state string) seeded {
		tok, other := token(), token()
		p, q := b.contract(tok, state), b.contract(other, state)
		held := func(p project, title, to string) {
			b.walk(b.fullTicket(p, title, "Seeded work.", nil, "BUG", str("developer")), to)
		}
		held(p, "Totals round the wrong way", "IMPLEMENTING")
		b.ticket(p, "Checkout times out under load")
		held(q, "Receipts lose their line breaks", "IMPLEMENTING")
		held(q, "Search forgets the last filter", "DONE")
		return seeded{params("agentId", testkit.HolderID("developer")), []string{tok, other}}
	},
	// qits-5210: an image the seeder uploaded to the project.
	"a-project-with-an-image": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		image := b.call(seederName, "POST", "/projects/"+p.id+"/images", map[string]any{
			"label": "Login page", "dataBase64": base64.StdEncoding.EncodeToString(figurePNG),
		})["id"].(string)
		return seeded{params("projectId", p.id, "imageId", image), []string{tok}}
	},
	// qits-5882: a work item with a file attachment uploaded by the seeder.
	"a-work-item-with-an-attachment": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		ticket := b.ticket(p, "Captured page")
		att := b.call(seederName, "POST", "/work/"+ticket.qid+"/attachments", map[string]any{
			"filename": "screenshot.png", "dataBase64": base64.StdEncoding.EncodeToString(figurePNG),
		})["id"].(string)
		return seeded{params("projectId", p.id, "qualifiedId", ticket.qid, "attachmentId", att), []string{tok}}
	},

	"a-project-with-refined-work": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		epic := b.epic(p, "Refined epic", "Seeded work.")
		first := b.ticket(p, "Refined ticket")
		second := b.ticket(p, "Second refined ticket")
		b.ticket(p, "Reported ticket")
		done := b.ticket(p, "Done ticket")
		b.move(epic, "REFINED")
		b.move(first, "REFINED")
		b.move(second, "REFINED")
		b.walk(done, "DONE")
		return seeded{params("projectId", p.id), []string{tok}}
	},
	"a-project-with-work-to-brief": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		epic := b.epic(p, "Brief the work items a page references", "Seeded work.")
		ticket := b.ticket(p, "Show a referenced item's status beside its link")
		b.move(epic, "REFINED")
		return seeded{params("projectId", p.id, "epicQualifiedId", epic.qid, "ticketQualifiedId", ticket.qid,
			"unknownQualifiedId", p.slug+"-999"), []string{tok}}
	},
	"a-project-whose-work-has-workspaces": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		ticket := b.ticket(p, "Checkout times out under load")
		epic := b.epic(p, "Invoice exports", "Seeded work.")
		idle := b.ticket(p, "Search forgets the last filter")
		name := "invoices"
		b.githost.Repos = append(b.githost.Repos, githost.Repository{ID: "repo-1", ProjectSlug: p.slug, Name: &name})
		agent := func(id string, row int64, work item, branch, state string) workspaces.Agent {
			return workspaces.Agent{AgentID: id, WorkspaceRowID: &row, Repository: testkit.Repo("repo-1"), Item: work.id,
				WrapperBranch: &branch, State: &state}
		}
		b.agents.Agents = []workspaces.Agent{
			agent("agent-41", 41, ticket, "ticket/"+ticket.qid, "ACTIVE"),
			agent("agent-40", 40, ticket, "ticket/"+ticket.qid, "OBSOLETE"),
			agent("agent-42", 42, epic, "epic/"+epic.qid, "ACTIVE"),
		}
		return seeded{params("projectId", p.id, "ticketId", ticket.id, "epicId", epic.id, "idleTicketId", idle.id,
			"ticketQualifiedId", ticket.qid, "epicQualifiedId", epic.qid), []string{tok}}
	},
	"three-reported-tickets-one-with-a-priority": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		first := b.ticket(p, "Checkout times out under load")
		b.ticket(p, "Invoice totals round the wrong way")
		third := b.ticket(p, "Search forgets the last filter")
		b.patch(first, map[string]any{"priority": 2})
		return seeded{params("anchor", first.qid, "projectId", p.id, "qualifiedId", third.qid, "ticketId", third.id), []string{tok}}
	},
	"work-for-a-long-running-agent-to-take-and-hold": workForALongRunningAgent,
	"work-a-long-running-agent-holds":                workForALongRunningAgent,
	"a-project-with-work-in-every-status":            workInEveryStatus,
	"an-item-that-other-items-name-as-their-supersededby": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		successor := b.ticket(p, "Retry the deploy when the database refuses connections")
		for _, title := range []string{"Deploys fail on a refused connection", "Retry the migration on boot"} {
			b.drop(b.ticket(p, title), "SUPERSEDED", &successor)
		}
		b.drop(b.ticket(p, "Document the old deploy script"), "OBSOLETE", nil)
		return seeded{params("projectId", p.id, "entityId", successor.qid), []string{tok}}
	},
	"an-epic-with-features-and-tasks": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		repo := b.repo(p, "contract-service", "SERVICE")
		epic := b.epic(p, "Nested epic", "Seeded work.")
		done := b.feature(epic, "Shipped feature", "Seeded.")
		shipped := b.task(done, repo, "First shipped task", "Seeded.")
		b.task(done, repo, "Second shipped task", "Seeded.")
		open := b.feature(epic, "Open feature", "Seeded.")
		b.task(open, repo, "Open task", "Seeded.")
		b.move(epic, "REFINED")
		b.move(epic, "READY_FOR_DEV")
		b.implemented(shipped)
		b.implemented(done)
		return seeded{params("projectId", p.id, "qualifiedId", open.qid), []string{tok}}
	},
	"an-epic-with-tasks-in-every-status": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		repo := b.repo(p, "contract-service", "SERVICE")
		epic := b.epic(p, "Epic in flight", "Seeded work.")
		feature := b.feature(epic, "Feature in flight", "Seeded.")
		tasks := map[string]item{}
		for _, s := range []string{"REPORTED", "REFINED", "READY_FOR_DEV", "IMPLEMENTING", "IMPLEMENTED", "VERIFYING", "VERIFIED", "DONE", "DROPPED"} {
			tasks[s] = b.task(feature, repo, s[:1]+strings.ToLower(s[1:])+" task", "Seeded.")
		}
		b.move(epic, "REFINED")
		// The epic's REFINED carried the tasks along; this one goes back.
		b.move(tasks["REPORTED"], "REPORTED")
		b.move(epic, "READY_FOR_DEV")
		b.markImplementing(tasks["IMPLEMENTING"], seederName)
		b.move(tasks["REFINED"], "REFINED")
		for _, s := range []string{"IMPLEMENTED", "VERIFYING", "VERIFIED", "DONE"} {
			b.implemented(tasks[s])
			b.walk(tasks[s], s)
		}
		b.drop(tasks["DROPPED"], "WONT_DO", nil)
		return seeded{params("epicId", epic.id, "projectId", p.id), []string{tok}}
	},
	"an-epic-with-a-feature-whose-tasks-are-all-verified":          featureWhoseTasksAreVerified(false),
	"an-epic-with-a-verified-feature-whose-tasks-are-all-verified": featureWhoseTasksAreVerified(true),
	"an-implementing-epic-with-features-in-mixed-statuses":         mixedFeatures,
	"a-verified-epic": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		repo := b.repo(p, "contract-service", "SERVICE")
		epic := b.epic(p, "Verified epic", "Seeded.")
		feature := b.feature(epic, "A feature", "Seeded.")
		task := b.task(feature, repo, "A task", "Seeded.")
		b.walk(epic, "IMPLEMENTED")
		b.walk(task, "VERIFIED")
		b.walk(feature, "VERIFIED")
		b.walk(epic, "VERIFIED")
		return seeded{params("epicId", epic.id, "projectId", p.id, "qualifiedId", epic.qid), []string{tok}}
	},
	"a-verified-ticket": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		ticket := b.ticket(p, "Verified ticket")
		b.walk(ticket, "VERIFIED")
		return seeded{params("projectId", p.id, "qualifiedId", ticket.qid, "ticketId", ticket.id), []string{tok}}
	},
	"a-ticket-of-every-type": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		for _, kind := range []string{"BUG", "IMPROVEMENT", "MAINTENANCE"} {
			b.move(b.fullTicket(p, kind[:1]+strings.ToLower(kind[1:])+" ticket", "Seeded work.", nil, kind, nil), "REFINED")
		}
		return seeded{params("projectId", p.id), []string{tok}}
	},
	"a-verified-epic-with-every-task-implemented": everyTaskImplemented(false),
	"a-done-epic-with-every-task-implemented":     everyTaskImplemented(true),
	"a-ticket-with-a-comment": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		ticket := b.ticket(p, "Export fails for an empty quarter")
		comment := b.comment(ticket, "It answers 500 when the range holds no invoice.", devName)
		return seeded{params("commentId", comment, "projectId", p.id, "qualifiedId", ticket.qid, "ticketId", ticket.id), []string{tok}}
	},
	"a-ticket-with-a-branch-to-give-up":     branchToGiveUp,
	"a-finished-ticket-with-a-stale-branch": staleBranches,
	"a-queue-with-an-item-in-work":          queueAtWork,
	"a-queue-that-is-off":                   projectOnly,
	// Antigravity's turn is next, but nobody signed in there.
	"a-queue-with-several-harnesses": func(t testing.TB, b *backend, state string) seeded {
		out := queueAtWork(t, b, state)
		b.reportCapabilities(`{"reportedBy":"contract-daemon","imageVersion":"2026.101.0","capabilities":[` +
			`{"harness":"CLAUDE","harnessVersion":"2.1.0","models":[],"effortLevels":[],"authenticated":true,"authDetail":"","probeDetail":""},` +
			`{"harness":"AGY","harnessVersion":"1.6.4","models":[],"effortLevels":[],"authenticated":false,"authDetail":"","probeDetail":""}]}`)
		b.sql(`update work_queue_setting set harnesses = '{CLAUDE,AGY}'`)
		if err := (work.Service{D: b.env.Deps}).PassQueue(context.Background()); err != nil {
			t.Fatal(err)
		}
		b.env.Bus.Reset()
		return out
	},
	// The worker stopped at the weekly limit of its harness (resetting within an hour, so it waits rather than
	// decommissioning under qits-5990), and the other harness has used most of its 5 hours.
	"a-queue-whose-quota-runs-low": func(t testing.TB, b *backend, state string) seeded {
		out := queueAtWork(t, b, state)
		w, now := b.env.Deps.Workers.(*testkit.Workers), b.env.Deps.Clock()
		hour := now.Add(time.Hour)
		w.Quota.Quotas = []workspaces.ProviderQuota{
			{Harness: "AGY", Group: "3p", Window: "WEEKLY", UsedPercent: 40, ReportedAt: now},
			{Harness: "AGY", Group: "gemini", Window: "FIVE_HOUR", UsedPercent: 95, ResetsAt: &hour, ReportedAt: now},
			{Harness: "CLAUDE", Window: "FIVE_HOUR", UsedPercent: 31.5, ResetsAt: &hour, ReportedAt: now},
			{Harness: "CLAUDE", Window: "WEEKLY", UsedPercent: 100, ResetsAt: &hour, ReportedAt: now}}
		gemini := "gemini"
		w.Quota.Harnesses = append(w.Quota.Harnesses, struct {
			Harness string  `json:"harness"`
			Group   *string `json:"group"`
		}{"AGY", &gemini})
		until := time.Date(2099, 1, 3, 20, 0, 0, 0, time.UTC) // it is in a text
		w.Change("worker-1", func(x *workspaces.Worker) {
			x.WaitsForQuota = &workspaces.WaitsForQuota{Since: now, Until: &until, Window: "WEEKLY"}
		})
		b.sql(`update work_queue_setting set harnesses = '{CLAUDE,AGY}'`)
		if err := (work.Service{D: b.env.Deps}).PassQueue(context.Background()); err != nil {
			t.Fatal(err)
		}
		b.env.Bus.Reset()
		return out
	},
	"a-queue-on-trial": func(t testing.TB, b *backend, state string) seeded { return queueIn(t, b, state, "DRY", 2) },
	"a-queue-with-a-worker-that-is-ending": func(t testing.TB, b *backend, state string) seeded {
		out := queueIn(t, b, state, "ON", 1)
		w := b.env.Deps.Workers.(*testkit.Workers)
		w.Change("worker-1", func(x *workspaces.Worker) {
			x.State, x.RunState, x.Activity, x.HeldBecause = workspaces.WorkerEnding, "RUNNING", "BUSY", "It is at work, and hands its items over at the end of its turn."
			now := b.env.Deps.Clock()
			x.WorkingAt, x.EndingAt, x.LastActivityAt = &now, &now, &now
		})
		b.sql(`insert into worker_by_hand (agent_id, action, by, by_name, at) values ($1, 'END', $2, $2, now())`, out.params["workerId"], personName)
		if err := (work.Service{D: b.env.Deps}).PassQueue(context.Background()); err != nil {
			t.Fatal(err)
		}
		b.env.Bus.Reset()
		return out
	},
	// Its harness was stopped and what it leaves is known, but the removal failed
	// ("The worker could not be removed. Try again."): somebody ends it once more.
	"a-queue-with-a-worker-that-is-ended-by-force": func(t testing.TB, b *backend, state string) seeded {
		out := queueAtWork(t, b, state)
		b.env.Deps.Workers.(*testkit.Workers).Change("worker-1", func(x *workspaces.Worker) {
			now := b.env.Deps.Clock()
			x.State, x.RunState, x.Activity, x.Node, x.EndingAt = workspaces.WorkerEnding, "STOPPED", "", "worker-node", &now
			// In the words of qits-workspaces.
			x.LeftOver = "uncommitted changes in /workspace/base/invoices; 2 unpushed commit(s) in /workspace/base/ci on ticket/contract-7." +
				" The workspace's directory stays on the node worker-node for a week."
		})
		return out
	},
	"a-ticket-with-a-given-up-branch": func(t testing.TB, b *backend, state string) seeded {
		out := branchToGiveUp(t, b, state)
		b.call(personName, "POST", "/work/"+out.params["qualifiedId"]+"/given-up-branches",
			map[string]any{"repository": out.params["repoName"], "reason": "The export of qits-invoices does the same."})
		return out
	},
	"a-ticket-with-a-dispatched-agent":            ticketIn("IMPLEMENTING"),
	"a-ticket-its-agent-is-waiting-on":            agentWaiting("Export waits on a question nobody answered", "Stop", nil),
	"a-ticket-its-agent-waits-on-a-declared-wait": agentWaiting("Export waits for its release", "Wait", str("release-request 42; ci-run 7")),
	"a-ticket-that-needs-another":                 ticketThatNeedsAnother,
	"a-ticket-that-waits-for-a-release":           ticketThatWaitsForARelease,
	"a-project-with-an-open-issue": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		issue := b.create(seederName, map[string]any{"archetype": "ISSUE", "project": p.id, "title": "Lift the runner lease",
			"description": "The CI runner's lease on target one is stuck; a person lifts it."})
		return seeded{params("projectId", p.id, "qualifiedId", issue.qid), []string{tok}}
	},
	"two-projects-with-open-issues": twoProjectsWithOpenIssues,
	"two-projects-with-work": func(t testing.TB, b *backend, state string) seeded {
		return projectsWithWork(b, state, 2)
	},
	"three-projects-with-work-two-of-them-chosen": func(t testing.TB, b *backend, state string) seeded {
		return projectsWithWork(b, state, 3)
	},
	"more-open-issues-than-the-limit-of-a-list": twoProjectsWithOpenIssues,
	"a-ticket-made-from-an-error-issue": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		const errorIssue = "0123456789abcdef0123456789abcdef"
		ticket := b.create(seederName, map[string]any{"archetype": "TICKET", "project": p.id,
			"title": "Export answers 500 for an empty quarter", "impetus": "The CSV export answers 500 when the range holds no invoice.",
			"ticketType": "BUG", "errorIssue": errorIssue})
		return seeded{params("projectId", p.id, "qualifiedId", ticket.qid, "errorIssue", errorIssue), []string{tok}}
	},
	"a-project-with-ideas": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		idea := b.idea(p, "Faster builds", "Cache the dependencies between runs.\n\nShare the cache across runners.", "")
		enabled := b.idea(p, "Share the build cache", "", idea)
		archived := b.idea(p, "Nightly rebuilds", "", "")
		b.call(seederName, "POST", "/ideas/"+archived+"/archive", map[string]any{"reason": "The cache makes them unnecessary."})
		epic := b.create(seederName, map[string]any{"archetype": "EPIC", "project": p.id,
			"title": "Cache the build dependencies", "description": "A shared dependency cache.", "inspiredBy": idea})
		return seeded{params("projectId", p.id, "qualifiedId", epic.qid, "ideaId", idea, "enabledIdeaId", enabled,
			"archivedIdeaId", archived), []string{tok}}
	},
	"two-projects-with-ideas": func(t testing.TB, b *backend, state string) seeded {
		one, other := token(), token()
		p, q := b.contract(one, state), b.project("Second contract project", "contract-"+other, state)
		first := b.idea(p, "Faster builds", "Cache the dependencies between runs.\n\nShare the cache across runners.", "")
		b.idea(p, "Share the build cache", "", first)
		archived := b.idea(p, "Nightly rebuilds", "", "")
		b.call(seederName, "POST", "/ideas/"+archived+"/archive", map[string]any{"reason": "The cache makes them unnecessary."})
		b.create(seederName, map[string]any{"archetype": "EPIC", "project": p.id,
			"title": "Cache the build dependencies", "description": "A shared dependency cache.", "inspiredBy": first})
		second := b.idea(q, "Shorter deploys", "Roll only the services whose image moved.", "")
		b.call(seederName, "PATCH", "/ideas/"+second, map[string]any{"priority": 2})
		b.idea(q, "Reuse deploy templates", "", second)
		return seeded{params("projectId", p.id, "secondProjectId", q.id, "projectSlug", p.slug, "secondProjectSlug", q.slug),
			[]string{one, other}}
	},
	"an-epic-with-a-sketch-to-inline": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		epic := b.epic(p, "Export invoices for the accountants", "Seeded.")
		room := b.room(epic)
		sketch := b.call(seederName, "POST", "/refinements/"+room+"/prompt-attachments", map[string]any{
			"label": "Export data flow", "source": "SKETCH", "dataBase64": base64.StdEncoding.EncodeToString(figurePNG)})["id"].(string)
		return seeded{params("projectId", p.id, "epicId", epic.id, "qualifiedId", epic.qid, "refinementId", room,
			"sketchId", sketch), []string{tok}}
	},
	"a-ticket-with-a-design": ticketWithADesign,
	"a-refinement-room-named-by-its-work-item": func(t testing.TB, b *backend, state string) seeded {
		s := ticketWithADesign(t, b, state)
		room := "/refinements/" + s.params["refinementId"]
		b.call(seederName, "PUT", room+"/prompt-draft", map[string]any{
			"content": `{"type":"doc","content":[{"type":"paragraph","text":"Add the CSV export."}]}`})
		s.params["sketchId"] = b.call(seederName, "POST", room+"/prompt-attachments", map[string]any{
			"label": "Export data flow", "source": "SKETCH", "dataBase64": base64.StdEncoding.EncodeToString(figurePNG)})["id"].(string)
		s.params["slug"] = "contract-" + s.tokens[0]
		return s
	},
	// The rooms of all projects (qits-5418): the state's own two, of two projects.
	"refinement-rooms-of-two-projects": func(_ testing.TB, b *backend, state string) seeded {
		one, other := token(), token()
		p, q := b.contract(one, state), b.project("Second contract project", "contract-"+other, state)
		first, second := b.invoiceTicket(p), b.invoiceTicket(q)
		b.room(first)
		b.room(second)
		return seeded{params("projectId", p.id, "secondProjectId", q.id), []string{one, other}}
	},
	"a-refinement-room-with-a-prompt-draft": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		ticket := b.invoiceTicket(p)
		room := b.room(ticket)
		b.call(seederName, "PUT", "/refinements/"+room+"/prompt-draft", map[string]any{
			"content": `{"type":"doc","content":[{"type":"paragraph","text":"Add the CSV export."}]}`})
		return seeded{params("projectId", p.id, "qualifiedId", ticket.qid, "refinementId", room, "ticketId", ticket.id),
			[]string{tok}}
	},
	"no-refinement-with-the-given-id": func(testing.TB, *backend, string) seeded {
		return seeded{params: params("refinementId", "987654321")}
	},
	"a-project-with-a-pitch": func(t testing.TB, b *backend, state string) seeded {
		// The named agent is one qits-workspaces runs, with a token subject of its own; its bearer is a qits:agent token with the project's claim, which is all a named
		// agent's token is.
		tok := token()
		p := b.contract(tok, state)
		repo := b.repo(p, "contract-app", "FRONTEND")
		subject := "tok-ui-builder-" + tok
		b.sql(`insert into runner_agent (project_id, name, agent_id, token_subject) values ($1, 'ui-builder', 'agent-ui-builder', $2)`,
			p.id, subject)
		bearer := b.env.Idp.MintClaims(t, map[string]any{"sub": subject, "project": p.id}, "qits:agent")
		b.bearers["ui-builder"] = bearer
		live := b.call("ui-builder", "POST", "/pitches", map[string]any{"project": p.id, "repository": repo, "route": "/work",
			"screenshot": "work/board-desktop-light.html", "kind": "DATA", "viewport": "DESKTOP", "colorScheme": "LIGHT",
			"manifestVersion": "2026.1113.1", "title": "A calmer board header", "note": "The banner folds into the toolbar.",
			"html": "<main><h1>Board</h1></main>", "versionNote": "First cut"})["id"].(string)
		b.call("ui-builder", "POST", "/pitches/"+live+"/versions", map[string]any{
			"html": "<main><h1>Board</h1><nav>Filters</nav></main>", "note": "Filters beside the title"})
		archived := b.call("ui-builder", "POST", "/pitches", map[string]any{"project": p.id, "repository": repo, "route": "/work",
			"screenshot": "work/board-phone.html", "kind": "NO_DATA", "viewport": "PHONE", "manifestVersion": "2026.1113.1",
			"title": "An empty board that explains itself", "html": "<main><p>Nothing yet</p></main>"})["id"].(string)
		b.call("ui-builder", "POST", "/pitches/"+archived+"/archive", nil)
		return seeded{params("projectId", p.id, "repositoryId", repo, "pitchId", live, "archivedPitchId", archived,
			"authorization", "Bearer "+bearer), []string{tok}}
	},
	"a-project-with-three-ideas-one-with-a-priority": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		first := b.idea(p, "Faster builds", "", "")
		b.idea(p, "Fewer flaky tests", "", "")
		third := b.idea(p, "Smaller images", "", "")
		b.call(seederName, "PATCH", "/ideas/"+first, map[string]any{"priority": 2})
		return seeded{params("projectId", p.id, "anchor", first, "ideaId", third), []string{tok}}
	},
	"an-idea-enabled-by-another-idea": func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		enabler := b.idea(p, "Faster builds", "Cache the dependencies.", "")
		idea := b.idea(p, "Share the build cache", "", enabler)
		b.call(seederName, "POST", "/ideas/"+enabler+"/archive", map[string]any{"reason": "The cache epic covers it."})
		return seeded{params("projectId", p.id, "enablerIdeaId", enabler, "ideaId", idea), []string{tok}}
	},
	"a-project-with-verified-tickets-in-every-wrapper-verdict": func(t testing.TB, b *backend, state string) seeded {
		// Java seeds the release requests and the wrapper's ledger rows beside the tickets; they are
		// qits-release's here, so qits-release is faked with them (wrapperLedger), set once the
		// tickets stand at VERIFIED, so their walk asks it for nothing. -1 has no row (NO_REQUEST),
		// -2 is JOINED on a PENDING request (IN_FLIGHT), -3 LIVE on a FINALIZED one (CLOSING), -4
		// WITHDRAWN as the empty wrapper (CLOSING), -5 WITHDRAWN by a person (UNPROVEN); the
		// sixth ticket, REFINED, the read leaves out.
		tok := token()
		p := b.contract(tok, state)
		var tickets []item
		for _, title := range []string{"Nothing asked for yet", "Riding a pending wrapper request", "Live with its wrapper release",
			"Withdrawn as the empty wrapper", "Withdrawn by a person"} {
			ticket := b.ticket(p, title)
			b.walk(ticket, "VERIFIED")
			tickets = append(tickets, ticket)
		}
		b.walk(b.ticket(p, "Not verified yet"), "REFINED")
		wrapperName := p.slug + "-" + p.slug
		ledger := wrapperLedger{}
		row := func(it item, n int, step, state string, empty bool, version *string) {
			qid := wrapperName + "-rr-" + strconv.Itoa(n)
			ledger["ticket/"+it.qid] = &app.WrapperRow{Step: step, QualifiedID: &qid, Version: version,
				Request: &app.WrapperRequest{QualifiedID: qid, State: state, ApprovalState: "NOT_REQUIRED", WithdrawnEmpty: empty}}
		}
		row(tickets[1], 1, "JOINED", "PENDING", false, nil)
		row(tickets[2], 2, "LIVE", "FINALIZED", false, str("2026.1105.120000"))
		row(tickets[3], 3, "WITHDRAWN", "WITHDRAWN", true, nil)
		row(tickets[4], 4, "WITHDRAWN", "WITHDRAWN", false, nil)
		b.env.Deps.Releases = ledger
		return seeded{params("projectId", p.id, "qualifiedId", tickets[1].qid), []string{tok}}
	},
	"a-project-with-orphaned-work": func(t testing.TB, b *backend, state string) seeded {
		// The newer item's agent is gone, and the sweep has seen it; the older one has a name from
		// before the ids, which is nobody's, and was not seen yet. The third has a holder.
		tok := token()
		p := b.contract(tok, state)
		b.env.Deps.Releases = wrapperLedger{} // no external branch
		old, gone, had := b.ticket(p, "Export the invoices as CSV"), b.ticket(p, "Sort the invoices"), b.ticket(p, "Print the invoices")
		b.call(seederName, "PATCH", "/work/"+had.qid, map[string]any{"assignee": personName})
		b.sql("update entity set assignee = 'old-helper', assignee_claimed = true where id = $1", old.id)
		agent := testkit.HolderID("red-fox")
		b.sql("update entity set assignee = 'red-fox', assignee_type = 'AGENT', assignee_id = $2, assignee_claimed = true where id = $1", gone.id, agent)
		b.sql(`insert into orphaned_work (entity_id, project_id, assignee, assignee_type, assignee_id, gone_since, status)
			values ($1, $2, 'red-fox', 'AGENT', $3, now(), 'REPORTED')`, gone.id, p.id, agent)
		return seeded{params("projectId", p.id), []string{tok}}
	},
	"a-released-request-whose-deploy-is-held-for-a-ticket": func(t testing.TB, b *backend, state string) seeded {
		// The release request is qits-release's; only its ids are params here.
		tok := token()
		p := b.contract(tok, state)
		repo := b.repo(p, "contract-service", "SERVICE")
		ticket := b.ticket(p, "Export the invoices as CSV")
		return seeded{params("projectId", p.id, "repositoryId", repo, "requestId", ids.New().String(),
			"requestQualifiedId", "contract-service-rr-1", "qualifiedId", ticket.qid), []string{tok}}
	},
}

// wrapperLedger is qits-release as the wrapper-closings state seeds it: the wrapper's ledger rows,
// by branch, and the requests they name. Nothing else is known, so nothing is released or ends.
type wrapperLedger map[string]*app.WrapperRow

func (wrapperLedger) ReleaseVerified(context.Context, app.VerifiedItem) (app.Released, error) {
	return app.Released{}, app.ErrUnknown
}

func (wrapperLedger) ItemBranches(context.Context, string) ([]app.ListedBranch, error) {
	return nil, nil
}

func (wrapperLedger) OpenCarrying(context.Context, string, string) (string, error) {
	return "", app.ErrUnknown
}

func (wrapperLedger) WrapperEnded(context.Context, string, string, string, string) (app.WrapperEnding, error) {
	return app.WrapperEnding{}, app.ErrUnknown
}

func (l wrapperLedger) WrapperRow(_ context.Context, _, _, branch string) (*app.WrapperRow, error) {
	return l[branch], nil
}

func (wrapperLedger) RequestState(context.Context, string, string) (*app.RequestState, error) {
	return nil, app.ErrUnknown
}

func (wrapperLedger) NeededRequest(context.Context, string) (*app.NeededRequest, error) {
	return nil, app.ErrUnknown
}

func (wrapperLedger) NeededBranch(context.Context, app.NeededBranch) (app.BranchStanding, error) {
	return app.BranchStanding{}, app.ErrUnknown
}

func (wrapperLedger) OpenRequests(context.Context, string) ([]app.OpenRequest, error) {
	return nil, app.ErrUnknown
}

func (wrapperLedger) RequestComments(context.Context, string) ([]app.RequestComment, error) {
	return nil, app.ErrUnknown
}

// room is the item's refinement room, opened as the refine press opens it; its id.
func (b *backend) room(it item) string {
	id := b.call(seederName, "POST", "/work/"+it.qid+"/refinement", nil)["refinement"].(map[string]any)["id"].(float64)
	return strconv.FormatInt(int64(id), 10)
}

// invoiceTicket is the REPORTED improvement ticket the refinement states refine.
func (b *backend) invoiceTicket(p project) item {
	return b.fullTicket(p, "Export invoices as CSV", "The accountants copy every invoice by hand at the quarter's close.",
		str("Add a CSV export to the invoice list."), "IMPROVEMENT", nil)
}

// branchToGiveUp is a ticket whose branch nobody releases (qits-5025).
func branchToGiveUp(_ testing.TB, b *backend, state string) seeded {
	tok := token()
	p := b.contract(tok, state)
	b.repo(p, "contract-service", "SERVICE")
	b.env.Deps.Releases = noOpenRequest{}
	ticket := b.ticket(p, "Export the invoices as CSV")
	b.githost.SetBranch(testkit.BranchKey(p.slug, "contract-service", "ticket/"+ticket.qid), "00000000000000000000000000000000000000c1")
	return seeded{params("projectId", p.id, "qualifiedId", ticket.qid, "repoName", "contract-service"), []string{tok}}
}

// staleBranches is a DONE ticket with a stale branch and a young one, beside a
// branch of no work item (qits-5441).
func staleBranches(t testing.TB, b *backend, state string) seeded {
	out := branchToGiveUp(t, b, state)
	qid := out.params["qualifiedId"]
	slug := qid[:strings.LastIndex(qid, "-")]
	b.sql(`update entity set status = 'DONE', created_at = now() - interval '90 days'
		where project_id = $1`, out.params["projectId"])
	b.githost.Commits = map[string][]githost.Commit{}
	branch := func(name, tip string, days int) {
		b.githost.SetBranch(testkit.BranchKey(slug, "contract-service", name), tip)
		b.githost.Commits[tip] = []githost.Commit{{Hash: tip, Date: time.Now().AddDate(0, 0, -days)}}
	}
	branch("ticket/"+qid, "00000000000000000000000000000000000000c1", 30)
	branch("ticket/"+qid+"-tests", "00000000000000000000000000000000000000c2", 2)
	branch("spike", "00000000000000000000000000000000000000c3", 60)
	return out
}

// queueAtWork is the queue that keeps one item in work: a worker has it, the
// next one waits, and one is left to its refinement room (qits-5422).
// The worker runs, and waits for a release.
func queueAtWork(t testing.TB, b *backend, state string) seeded {
	out := queueIn(t, b, state, "ON", 1)
	w, now := b.env.Deps.Workers.(*testkit.Workers), b.env.Deps.Clock()
	w.Change("worker-1", func(x *workspaces.Worker) {
		x.State, x.RunState, x.Activity, x.WorkingAt, x.LastActivityAt = workspaces.WorkerWorking, "RUNNING", "WAITING", &now, &now
		mem, target, initial, oomMem := int32(8192), int32(8192), int32(10240), int32(4096)
		oomKills := int64(1)
		x.MemoryMb, x.MemoryTargetMb, x.InitialMemoryMb = &mem, &target, &initial
		x.OomKills, x.LastOomMemoryMb, x.LastOomAt = &oomKills, &oomMem, &now
	})
	w.Holders.AddAgent(workspaces.LiveAgent{AgentID: out.params["workerId"], Name: "worker-1", Kind: workspaces.KindWorker,
		Waits: []workspaces.AgentWait{{State: "OPEN", Label: "release request contract-qits-rr-368 to end", CreatedAt: now}}})
	if err := (work.Service{D: b.env.Deps}).PassQueue(context.Background()); err != nil {
		t.Fatal(err)
	}
	b.env.Bus.Reset()
	return out
}

// queueIn is a queue in that mode that made a pass, with that many items for a worker.
func queueIn(t testing.TB, b *backend, state, mode string, perWorker int) seeded {
	out := projectOnly(t, b, state)
	p := out.params["projectId"]
	var slug string
	if err := b.env.Deps.DB.QueryRow(context.Background(), "select slug from project where id = $1", p).Scan(&slug); err != nil {
		t.Fatal(err)
	}
	in := project{id: p, slug: slug}
	b.ticket(in, "Export the invoices as CSV")
	b.ticket(in, "Round the totals")
	b.room(b.ticket(in, "Sort the invoices"))
	// Not new any more.
	b.sql(`update entity set created_at = created_at - interval '1 hour' where project_id = $1`, p)
	b.sql(`update audit_entry set changed_at = changed_at - interval '1 hour' where entity_id in (select id from entity where project_id = $1)`, p)
	b.sql(`update work_queue set settings = '{"startAt": "REPORTED", "prompt": "Work."}'`)
	b.sql(`insert into work_queue_setting (mode, per_worker, new_worker_at, workers_per_workspace, changed_by, changed_by_name, changed_at)
		values ($2, $3, 0, 1, $1, $1, now())`, personName, mode, perWorker)
	holders := testkit.NewHolders(personName)
	d := b.env.Deps
	d.Assignees = holders.Directory()
	d.Workers = &testkit.Workers{Holders: holders, Now: d.Clock}
	d.Releases = wrapperLedger{} // no external branch
	if err := (work.Service{D: d}).PassQueue(context.Background()); err != nil {
		t.Fatal(err)
	}
	b.env.Bus.Reset()
	out.params["workerId"] = testkit.HolderID("worker-1")
	return out
}

// noOpenRequest is a qits-release whose requests carry none of the branches.
type noOpenRequest struct{ wrapperLedger }

func (noOpenRequest) OpenCarrying(context.Context, string, string) (string, error) { return "", nil }

func projectOnly(t testing.TB, b *backend, state string) seeded {
	tok := token()
	p := b.contract(tok, state)
	return seeded{params("projectId", p.id), []string{tok}}
}

func ticketWithADesign(t testing.TB, b *backend, state string) seeded {
	tok := token()
	p := b.contract(tok, state)
	ticket := b.invoiceTicket(p)
	room := b.room(ticket)
	design := b.call(seederName, "POST", "/refinements/"+room+"/designs", map[string]any{"title": "Export button",
		"html": `<!doctype html><html><body><button style="padding:8px">Export CSV</button></body></html>`})["id"].(string)
	return seeded{params("designId", design, "projectId", p.id, "qualifiedId", ticket.qid, "refinementId", room,
		"ticketId", ticket.id), []string{tok}}
}

func twoProjectsExist(t testing.TB, b *backend, state string) seeded {
	first, second := token(), token()
	qits := b.project("qits", "qits-"+first, state)
	telemetry := b.project("telemetry", "telemetry-"+second, state)
	b.repo(qits, "qits-ci-service", "SERVICE")
	b.repo(qits, "qits-ci-frontend", "FRONTEND")
	epic := b.epic(qits, "Unified SPA", "Seeded work.")
	ticket := b.ticket(qits, "Picker shows every project")
	b.ticket(qits, "Cards load their lines lazily")
	b.move(epic, "REFINED")
	b.move(ticket, "REFINED")
	return seeded{params("projectId", qits.id, "secondProjectId", telemetry.id), []string{first, second}}
}

func workForALongRunningAgent(t testing.TB, b *backend, state string) seeded {
	tok := token()
	p := b.contract(tok, state)
	b.ticket(p, "Checkout times out under load")
	epic := b.epic(p, "Invoices in every currency", "Seeded work.")
	b.patch(epic, map[string]any{"priority": 5})
	feature := b.fullTicket(p, "Export the ledger as CSV", "Seeded work.", nil, "IMPROVEMENT", nil)
	b.patch(feature, map[string]any{"priority": 5})
	b.walk(feature, "READY_FOR_DEV")
	reserved := b.ticket(p, "Rotate the payment provider's signing key")
	b.patch(reserved, map[string]any{"tags": []string{"RESERVED_FOR_HUMAN"}})
	b.move(b.ticket(p, "Search forgets the last filter"), "REFINED")
	held := b.fullTicket(p, "Totals round the wrong way", "Seeded work.", nil, "BUG", str("developer"))
	b.walk(held, "IMPLEMENTING")
	done := b.fullTicket(p, "Receipts lose their line breaks", "Seeded work.", nil, "BUG", str("developer"))
	b.walk(done, "DONE")
	return seeded{params("projectId", p.id), []string{tok}}
}

func workInEveryStatus(t testing.TB, b *backend, state string) seeded {
	tok := token()
	p := b.contract(tok, state)
	walk := []string{"REFINED", "READY_FOR_DEV", "IMPLEMENTING", "IMPLEMENTED", "VERIFYING", "VERIFIED", "DONE"}
	paths := []struct {
		name  string
		steps []string
	}{
		{"Reported", nil}, {"Refined", walk[:1]}, {"Ready for dev", walk[:2]}, {"Implementing", walk[:3]},
		{"Implemented", walk[:4]}, {"Verifying", walk[:5]}, {"Verified", walk[:6]}, {"Done", walk[:7]},
		{"Dropped", []string{"DROPPED"}},
	}
	for _, path := range paths {
		epic := b.epic(p, path.name+" epic", "Seeded work.")
		ticket := b.ticket(p, path.name+" ticket")
		for _, s := range path.steps {
			if s == "DROPPED" {
				b.drop(epic, "OBSOLETE", nil)
				b.drop(ticket, "OBSOLETE", nil)
				continue
			}
			b.move(epic, s)
			if s == "DONE" {
				b.walk(ticket, "DONE")
				continue
			}
			b.move(ticket, s)
		}
	}
	repo := b.repo(p, "contract-service", "SERVICE")
	started := b.epic(p, "Started epic", "Seeded work.")
	feature := b.feature(started, "Started feature", "Seeded.")
	task := b.task(feature, repo, "Started task", "Seeded.")
	b.move(started, "REFINED")
	b.move(started, "READY_FOR_DEV")
	b.markImplementing(task, seederName)
	return seeded{params("projectId", p.id), []string{tok}}
}

func featureWhoseTasksAreVerified(featureVerified bool) stateSetup {
	return func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		repo := b.repo(p, "contract-service", "SERVICE")
		epic := b.epic(p, "Epic in flight", "Seeded work.")
		title := "Feature pending verification"
		if featureVerified {
			title = "Verified feature"
		}
		verified := b.feature(epic, title, "Seeded.")
		var tasks []item
		for _, ordinal := range []string{"First", "Second", "Third"} {
			tasks = append(tasks, b.task(verified, repo, ordinal+" verified task", "Seeded."))
		}
		open := b.feature(epic, "Open feature", "Seeded.")
		refined := b.task(open, repo, "Refined task", "Seeded.")
		started := b.task(open, repo, "Implementing task", "Seeded.")
		b.move(epic, "REFINED")
		b.move(epic, "READY_FOR_DEV")
		b.markImplementing(started, seederName)
		b.move(refined, "REFINED")
		for _, task := range tasks {
			b.implemented(task)
			b.walk(task, "VERIFIED")
		}
		if featureVerified {
			b.implemented(verified)
			b.walk(verified, "VERIFIED")
		}
		return seeded{params("epicId", epic.id, "projectId", p.id), []string{tok}}
	}
}

func mixedFeatures(t testing.TB, b *backend, state string) seeded {
	tok := token()
	p := b.contract(tok, state)
	repo := b.repo(p, "contract-service", "SERVICE")
	epic := b.epic(p, "Epic with mixed features", "Seeded work.")
	verifiedFeature := b.feature(epic, "Verified feature", "Seeded.")
	verifiedTask := b.task(verifiedFeature, repo, "Verified task", "Seeded.")
	implementedFeature := b.feature(epic, "Implemented feature", "Seeded.")
	taskOfImplemented := b.task(implementedFeature, repo, "Verified task of an implemented feature", "Seeded.")
	refinedFeature := b.feature(epic, "Refined feature", "Seeded.")
	refinedTask := b.task(refinedFeature, repo, "Refined task", "Seeded.")
	implementingFeature := b.feature(epic, "Implementing feature", "Seeded.")
	implementingTask := b.task(implementingFeature, repo, "Implementing task", "Seeded.")
	verifyingTask := b.task(implementingFeature, repo, "Verifying task", "Seeded.")
	b.move(epic, "REFINED")
	b.move(epic, "READY_FOR_DEV")
	b.markImplementing(implementingTask, seederName)
	b.move(refinedTask, "REFINED")
	b.move(refinedFeature, "REFINED")
	for _, task := range []item{verifiedTask, taskOfImplemented} {
		b.implemented(task)
		b.walk(task, "VERIFIED")
	}
	b.implemented(verifyingTask)
	b.walk(verifyingTask, "VERIFYING")
	b.implemented(verifiedFeature)
	b.walk(verifiedFeature, "VERIFIED")
	b.implemented(implementedFeature)
	b.walk(implementedFeature, "IMPLEMENTED")
	return seeded{params("epicId", epic.id, "projectId", p.id), []string{tok}}
}

func everyTaskImplemented(done bool) stateSetup {
	return func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		repo := b.repo(p, "contract-service", "SERVICE")
		title := "Verified epic"
		if done {
			title = "Done epic"
		}
		epic := b.epic(p, title, "Seeded work.")
		feature := b.feature(epic, "Shipped feature", "Seeded.")
		var tasks []item
		for _, title := range []string{"First shipped task", "Second shipped task"} {
			tasks = append(tasks, b.task(feature, repo, title, "Seeded."))
		}
		b.move(epic, "REFINED")
		b.move(epic, "READY_FOR_DEV")
		for _, task := range tasks {
			b.implemented(task)
		}
		b.implemented(feature)
		b.walk(epic, "VERIFYING")
		if done {
			for _, task := range tasks {
				b.walk(task, "VERIFIED")
			}
			b.walk(feature, "VERIFIED")
			b.walk(epic, "DONE")
		} else {
			// Java writes VERIFIED into the row, past the gate the children would hold.
			b.sql("update entity set status = 'VERIFIED' where id = $1", epic.id)
		}
		return seeded{params("projectId", p.id), []string{tok}}
	}
}

// agentWaiting is Java's AgentWaitingService.record of a wait two minutes old, written into the
// row as Java's native update writes it: qits-workspaces reports it, through qits-3396's API.
func agentWaiting(title, cause string, on *string) stateSetup {
	return func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		ticket := b.ticket(p, title)
		b.sql(`update entity set agent_activity_at = now() - interval '120 seconds',
			agent_waiting_since = now() - interval '120 seconds', agent_waiting_cause = $1, agent_waiting_on = $2
			where id = $3`, cause, on, ticket.id)
		return seeded{params("projectId", p.id, "qualifiedId", ticket.qid, "ticketId", ticket.id), []string{tok}}
	}
}

func ticketThatNeedsAnother(t testing.TB, b *backend, state string) seeded {
	tok := token()
	p := b.contract(tok, state)
	needed := b.ticket(p, "Shared work-id renderer")
	waiting := b.ticket(p, "Render work ids in the list")
	repo := b.repo(p, "contract-service", "SERVICE")
	epic := b.epic(p, "Ordered plan", "Seeded work.")
	first := b.feature(epic, "First part", "Seeded.")
	firstTask := b.task(first, repo, "First step", "Seeded.")
	second := b.feature(epic, "Second part", "Seeded.")
	secondTask := b.task(second, repo, "Next step", "Seeded.")
	b.patch(waiting, map[string]any{"needs": []map[string]any{{"item": needed.qid, "status": "VERIFIED"}}})
	b.patch(secondTask, map[string]any{"needs": []map[string]any{{"item": firstTask.qid, "status": "IMPLEMENTED"}}})
	b.walk(needed, "REFINED")
	b.walk(waiting, "READY_FOR_DEV")
	b.move(epic, "REFINED")
	b.move(epic, "READY_FOR_DEV")
	b.implemented(firstTask)
	return seeded{params("featureQualifiedId", second.qid, "neededQualifiedId", needed.qid, "projectId", p.id,
		"qualifiedId", waiting.qid, "taskQualifiedId", secondTask.qid, "ticketId", waiting.id), []string{tok}}
}

// ticketThatWaitsForARelease needs a release request that is not merged yet, one that was withdrawn, a
// branch and a date (qits-5194).
func ticketThatWaitsForARelease(t testing.TB, b *backend, state string) seeded {
	tok := token()
	p := b.contract(tok, state)
	b.repo(p, "contract-service", "SERVICE")
	b.env.Deps.Releases = neededReleases{}
	ticket := b.ticket(p, "Read the new field")
	b.patch(ticket, map[string]any{"needs": []map[string]any{{"releaseRequest": "contract-service-rr-4"}, {"releaseRequest": "contract-service-rr-2"},
		{"repository": "contract-service", "branch": "ticket/contract-9"}, {"at": "2099-01-01T09:00:00Z"}}})
	return seeded{params("projectId", p.id, "qualifiedId", ticket.qid), []string{tok}}
}

// neededReleases is qits-release as that state seeds it.
type neededReleases struct{ wrapperLedger }

func (neededReleases) NeededRequest(_ context.Context, ref string) (*app.NeededRequest, error) {
	switch ref {
	case "contract-service-rr-4":
		return &app.NeededRequest{QualifiedID: ref, State: "PENDING", Branches: []string{"main", "ticket/contract-8"}}, nil
	case "contract-service-rr-2":
		return &app.NeededRequest{QualifiedID: ref, State: "WITHDRAWN"}, nil
	}
	return nil, nil
}

func (neededReleases) NeededBranch(context.Context, app.NeededBranch) (app.BranchStanding, error) {
	return app.BranchStanding{Step: "JOINED", Request: "contract-service-rr-4"}, nil
}

func init() {
	tickets := map[string]string{"a-reported-ticket": "REPORTED", "a-refined-ticket": "REFINED", "a-ready-for-dev-ticket": "READY_FOR_DEV",
		"an-implementing-ticket": "IMPLEMENTING", "an-implemented-ticket": "IMPLEMENTED", "a-verifying-ticket": "VERIFYING",
		"a-dropped-ticket": "DROPPED"}
	for slug, status := range tickets {
		stateSetups[slug] = ticketIn(status)
	}
	epics := map[string]string{"a-reported-epic": "REPORTED", "a-refined-epic": "REFINED", "a-ready-for-dev-epic": "READY_FOR_DEV",
		"an-implementing-epic": "IMPLEMENTING", "an-implemented-epic": "IMPLEMENTED", "a-verifying-epic": "VERIFYING",
		"a-dropped-epic": "DROPPED"}
	for slug, status := range epics {
		stateSetups[slug] = epicIn(status)
	}
	details := map[string]string{"an-epic-in-detail": "epicId", "a-feature-in-detail": "featureId", "a-task-in-detail": "taskId",
		"a-bug-ticket-in-detail": "bugTicketId", "an-improvement-ticket-in-detail": "improvementTicketId",
		"a-maintenance-ticket-in-detail": "maintenanceTicketId"}
	for slug, focus := range details {
		stateSetups[slug] = workInDetail(focus)
	}
}

// ticketIn is Java's aTicketIn: a BUG ticket walked to status (dropped with WONT_DO), with the
// implementer's comment from IMPLEMENTED on.
func ticketIn(status string) stateSetup {
	return func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		ticket := b.fullTicket(p, "Database runs out of connection slots during deploys",
			"A new container fails its migration at boot: the database refuses the connection.",
			str("Raise the database's connection limit, so two pools fit during a rolling deploy. Verify by deploying again."),
			"BUG", nil)
		b.moveTo(ticket, status)
		if status != "DROPPED" && slices.Index(walkOrder, status) >= slices.Index(walkOrder, "IMPLEMENTED") {
			b.comment(ticket, "Released and deployed. The connection limit is now 300.", seederName)
		}
		return seeded{params("projectId", p.id, "qualifiedId", ticket.qid, "ticketId", ticket.id), []string{tok}}
	}
}

// epicIn is Java's anEpicIn: an epic with no children, walked to status.
func epicIn(status string) stateSetup {
	return func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		epic := b.epic(p, "Work item actions", "Seeded work: the page's moves and dispatches.")
		b.moveTo(epic, status)
		return seeded{params("epicId", epic.id, "projectId", p.id, "qualifiedId", epic.qid), []string{tok}}
	}
}

// workInDetail is Java's workInDetail: one project's work, rich enough for every archetype's
// page. The dossier pages and the figure are qits-3392's: the figure's and the page's ids are
// params that no answer replayed here holds.
func workInDetail(focus string) stateSetup {
	return func(t testing.TB, b *backend, state string) seeded {
		tok := token()
		p := b.contract(tok, state)
		service := b.repo(p, "billing-service", "SERVICE")
		frontend := b.repo(p, "billing-frontend", "FRONTEND")
		epic := b.epic(p, "Export invoices for the accountants", "## Why\n"+
			"Accounting copies every invoice into their tool by hand, about 400 a quarter.\n\n"+
			"## What\n"+
			"- a **CSV export** of a date range, in the column order the tool imports\n"+
			"- a **PDF export** of one invoice, for the audit folder\n\n"+
			"## Example\n"+
			"```\n"+
			"GET /billing/api/invoices/export?from=2026-10-01&to=2026-12-31&format=csv\n"+
			"```\n")
		csv := b.feature(epic, "CSV export", "Stream a date range of invoices as CSV, one row per line item.")
		stream := b.task(csv, service, "Stream invoices as CSV", "Add `GET /invoices/export?format=csv`. Stream the rows; do not load the range.")
		button := b.task(csv, frontend, "Download button on the invoice list", "A button above the list that downloads the filtered range as CSV.")
		pdf := b.feature(epic, "PDF export", "Render one invoice as an A4 PDF, in the same layout as the printed one.")
		render := b.task(pdf, service, "Render one invoice as PDF", "Render server-side; embed the fonts so the archive stays readable.")
		preview := b.task(pdf, frontend, "Preview the PDF before download", "Show the rendered PDF in a dialog, with a download button.")
		b.page(epic, "Scope", "## In scope\n- invoices and credit notes\n- one date range per export\n\n"+
			"## Out of scope\n- exports of payments; the bank statement covers them\n")
		figure := ids.New().String()
		b.sql("insert into entity_attachment (id, entity_id, filename, mime_type, size, sha256, bytes, created_at, dossier_kind, dossier_label) values ($1, $2, 'Export data flow.png', 'image/png', octet_length($3::bytea), encode(sha256($3::bytea), 'hex'), $3::bytea, now(), 'IMAGE', 'Export data flow')",
			figure, epic.id, figurePNG)
		flowBody := "The export reads the invoices once and streams them out:\n\n" +
			"![Export data flow](" + testkit.PublicURL + "/projects/api/work/" + epic.qid + "/attachments/" + figure + "/content)\n\n" +
			"1. the list sends its filter\n2. the service streams the rows\n3. the browser saves the file\n"
		flowPage := b.page(epic, "Data flow", flowBody)
		flowSum := sha256.Sum256([]byte(flowBody))
		flowSHA := hex.EncodeToString(flowSum[:])
		b.page(epic, "Rollout", "Ship the CSV export first. The PDF export follows once the accountants confirm the columns.")
		taxes := b.epic(p, "Tax rates per country", "Bill each country at its own VAT rate.")
		bug := b.fullTicket(p, "Invoice totals are off by one cent",
			"An accountant found three invoices whose total is one cent above the sum of their lines.",
			str("## Cause\n"+
				"Each line is rounded before the sum, so rounding errors add up.\n\n"+
				"## Fix\n"+
				"Sum the exact amounts and round **once**, half up:\n"+
				"```java\n"+
				"total = lines.stream().map(Line::amount).reduce(ZERO, BigDecimal::add)\n"+
				"    .setScale(2, RoundingMode.HALF_UP);\n"+
				"```\n"),
			"BUG", str(personName))
		b.page(bug, "Reproduction", "1. Create an invoice with three lines of 0.335 EUR each.\n"+
			"2. Read its total: **1.02 EUR**. The lines add up to 1.005, which rounds once to 1.01.\n")
		b.page(bug, "Affected invoices", "| Invoice | Total | Expected |\n|---|---|---|\n| 2026-0412 | 1.01 | 1.00 |\n"+
			"| 2026-0418 | 20.04 | 20.03 |\n| 2026-0533 | 7.11 | 7.10 |\n")
		improvement := b.fullTicket(p, "Remember the last export format", "Accountants pick CSV every time; the list forgets it.",
			str("Keep the chosen export format per user and preselect it next time."), "IMPROVEMENT", nil)
		maintenance := b.fullTicket(p, "Release request for billing-service is stuck",
			"The release request for billing-service has waited on its gates for 6 hours.", nil, "MAINTENANCE", nil)
		b.page(maintenance, "What the platform saw", "The fold built green, and the deployment never reported the version live.\n\n"+
			"- requested: `2026.1003.90000`\n- last gate: `deployment`\n")
		creditNotes := b.fullTicket(p, "Credit notes show the wrong sign", "A credit note of 50 EUR prints as 50 EUR, not -50 EUR.",
			str("Print credit note amounts negative."), "BUG", nil)

		b.move(epic, "REFINED")
		b.move(epic, "READY_FOR_DEV")
		b.markImplementing(stream, agentName)
		b.implemented(stream)
		b.markImplementing(button, agentName)
		b.implemented(button)
		b.implemented(csv)
		b.markImplementing(render, agentName)
		b.walk(taxes, "VERIFIED")
		b.walk(bug, "IMPLEMENTING")
		b.move(improvement, "REFINED")
		b.walk(creditNotes, "DONE")

		b.comment(epic, "Accounting needs the export before the Q4 close on 15 December.", personName)
		b.comment(epic, "Refined into two features. CSV comes first: the accountants' tool imports it today."+
			" The PDF export depends on it for the column order.", agentName)
		b.comment(epic, "Agreed. Start with the CSV export.", personName)
		b.comment(pdf, "Started on the renderer. The preview waits for it.", agentName)
		b.comment(button, "Implemented and released in billing-frontend `2026.1001.140000`.", agentName)
		b.comment(bug, "Three invoices from October are affected; see the dossier.", personName)
		b.comment(bug, "The fix is ready, but the expected totals need finance's sign-off.", agentName)
		b.call(agentName, "POST", "/work/"+bug.qid+"/blocked", map[string]any{"blocked": true,
			"reason": "Waiting for finance to confirm the expected totals of the affected invoices."})
		b.comment(improvement, "Per user, not per browser, please.", personName)

		byName := map[string]item{"epicId": epic, "featureId": pdf, "taskId": button, "bugTicketId": bug,
			"improvementTicketId": improvement, "maintenanceTicketId": maintenance, "taxesEpicId": taxes,
			"creditNoteTicketId": creditNotes, "csvFeatureId": csv, "csvTaskId": stream, "pdfTaskId": render,
			"previewTaskId": preview}
		out := params("projectId", p.id, "serviceRepositoryId", service, "frontendRepositoryId", frontend,
			"figureAssetId", figure, "figurePageId", flowPage, "qualifiedId", byName[focus].qid)
		for name, it := range byName {
			out[name] = it.id
		}
		return seeded{out, []string{tok, flowSHA}}
	}
}

// twoProjectsWithOpenIssues has beside the open issues one that is resolved and
// a ticket, which the list of all projects leaves out (qits-5417).
func twoProjectsWithOpenIssues(t testing.TB, b *backend, state string) seeded {
	first, second := token(), token()
	one, two := b.contract(first, state), b.contract(second, state)
	issue := func(p project, title, description string) item {
		return b.create(seederName, map[string]any{"archetype": "ISSUE", "project": p.id, "title": title, "description": description})
	}
	issue(one, "Lift the runner lease", "The CI runner's lease on target one is stuck; a person lifts it.")
	b.ticket(one, "Export fails for an empty quarter")
	issue(two, "Decide the retention of the logs", "Thirty days or ninety?")
	b.move(issue(two, "Renew the signing key", "The key ends this week."), "RESOLVED")
	return seeded{params("projectId", one.id, "secondProjectId", two.id), []string{first, second}}
}

// projectsWithWork seeds n projects, by slug, with work made in turn (qits-5892): an epic in work
// with its feature and task, a VERIFIED ticket and a ticket whose holder is gone. The wrapper of the
// first carries its VERIFIED ticket.
func projectsWithWork(b *backend, state string, n int) seeded {
	tokens := make([]string, n)
	for i := range tokens {
		tokens[i] = token()
	}
	slices.Sort(tokens)
	b.env.Deps.Releases = wrapperLedger{} // no external branch
	of := make([]project, n)
	for i, tok := range tokens {
		of[i] = b.contract(tok, state)
	}
	verified := make([]item, n)
	for i, p := range of {
		epic := b.epic(p, "Cache the build dependencies", "A shared dependency cache.")
		task := b.task(b.feature(epic, "Store", "Where the cache lies."), b.repo(p, "contract-app-"+strconv.Itoa(i+1), "FRONTEND"), "Add the volume", "One per runner.")
		b.walk(epic, "IMPLEMENTING")
		b.markImplementing(task, "dev")
	}
	for i, p := range of {
		verified[i] = b.ticket(p, "Sort the invoices")
		b.walk(verified[i], "VERIFIED")
	}
	for _, p := range of {
		b.sql("update entity set assignee = 'old-helper', assignee_claimed = true where id = $1", b.ticket(p, "Export the invoices as CSV").id)
	}
	request := of[0].slug + "-" + of[0].slug + "-rr-1"
	b.env.Deps.Releases = wrapperLedger{"ticket/" + verified[0].qid: {Step: "JOINED", QualifiedID: &request,
		Request: &app.WrapperRequest{QualifiedID: request, State: "PENDING", ApprovalState: "NOT_REQUIRED"}}}
	named := params("projectId", of[0].id, "secondProjectId", of[1].id, "projectSlug", of[0].slug, "secondProjectSlug", of[1].slug)
	return seeded{named, tokens}
}
