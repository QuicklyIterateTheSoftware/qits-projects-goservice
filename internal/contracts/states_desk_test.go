package contracts_test

import (
	"context"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/daemon/daemontest"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The desk's states (qits-3395), seeded as Java's ProviderStates seeds them.

// What Java's fake daemon answers (ProviderStates FRONT_DESK_PROMPTED and its kin): the daemon's
// own contract's shapes, fixed so the recording is stable.
const (
	frontDeskPrompted = `{"commandId":"desk-command-1","state":"RUNNING","delivered":true,"queued":false,"position":null}`
	frontDeskAnswer   = `{"commandId":"desk-command-1","sessionId":"desk-session-1","state":"RUNNING",` +
		`"text":"Two tickets are ready for dev.","at":"2026-01-01T00:00:00Z"}`
	namedAgentsListed = `{"agents":[{"name":"ui-builder","key":"agent:ui-builder","surface":"project.ui-builder",` +
		`"state":"RUNNING","commandId":"ui-builder-command-1","sessionId":"ui-builder-session-1"}]}`
	namedAgentPrompted = `{"commandId":"ui-builder-command-1","state":"IDLE","delivered":true,"queued":false,"position":null}`
	namedAgentAnswer   = `{"commandId":"ui-builder-command-1","sessionId":"ui-builder-session-1","state":"IDLE",` +
		`"text":"Pitched one snapshot: the header without its banner.","at":"2026-01-01T00:00:00Z"}`
)

// The fixed rows of the trigger states (ProviderStates DESK_TRIGGER_WINDOW and its kin).
const (
	deskTriggerWindow = "16040000-0000-4000-8000-000000000001"
	deskCommentWindow = "16600000-0000-4000-8000-000000000001"
	deskCommentID     = "16600000-0000-4000-8000-000000000041"
)

var deskTriggerOpened = time.Date(2026, 1, 1, 0, 1, 0, 0, time.UTC)

// deskOf is the backend's desk service.
func (b *backend) deskOf() *desk.Service { return b.env.Deps.Desk.(*desk.Service) }

// daemon connects a fake daemon for the project, as qits:system, answering routes, and waits
// until the service holds it.
func (b *backend) daemon(t testing.TB, projectID string, capability int, routes *daemontest.Routes) {
	t.Helper()
	d := &daemontest.Daemon{Base: b.env.URL, ProjectID: projectID, Bearer: b.env.Idp.Mint(t, "qits:system"),
		Capability: capability, API: routes}
	if code := d.Connect(t); code != 101 {
		t.Fatalf("seeding: the fake daemon was refused %d", code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if info, ok := b.deskOf().Host.Registry.Lookup(projectID); ok && info.CapabilityVersion == capability {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("seeding: the service never held the fake daemon")
}

// window writes a DELIVERED desk trigger window and its lines, as Java writes them straight to the
// two tables; the message is rendered as DeskTriggerMessage.render renders it.
func (b *backend) window(id, projectID, slug, heading string, lines []triggerLine) {
	closes := deskTriggerOpened.Add(15 * time.Minute)
	closed := closes.Add(5 * time.Second)
	attempt := closed.Add(time.Second)
	message := "You are the delivery desk of project " + slug + ". Run `qits help guide` and follow your brief." +
		" Its guide-hash is 0000000000000000: re-read the guide only when that differs from the hash you last read." +
		" Then act on what happened below. (desk trigger " + id + ", " + deskTriggerOpened.Format(time.RFC3339) +
		" to " + closes.Format(time.RFC3339) + ")" + heading
	b.sql(`insert into desk_trigger_window (id, project_id, opened_at, closes_at, state, message, closed_at, attempts,
		last_attempt_at, last_status, accepted_at, command_id) values ($1, $2, $3, $4, 'DELIVERED', $5, $6, 1, $7, 200, $7,
		'desk-command-1')`, id, projectID, deskTriggerOpened, closes, message, closed, attempt)
	for _, l := range lines {
		b.sql(`insert into desk_trigger_event (id, window_id, source, item_ref, item_id, label, cause, event_id, occurred_at,
			admitted_at, comment_id) values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $9, $10)`,
			l.id, id, l.source, l.itemRef, l.itemID, l.label, l.cause, l.eventID, l.at, l.commentID)
	}
}

type triggerLine struct {
	id, source, itemRef, itemID, label, cause, eventID string
	commentID                                          *string
	at                                                 time.Time
}

// The agents of a project that qits-workspaces runs (qits-4855).
const (
	runnerDesk    = "48550000-0000-4000-8000-000000000001"
	runnerBuilder = "48550000-0000-4000-8000-000000000002"
	runnerRoom    = "48550000-0000-4000-8000-000000000003"
)

// elsewhere is a fake qits-workspaces that runs these agents; nothing is asked of it but who they are.
type elsewhere struct {
	desk.Runner
	agents []workspaces.RunningAgent
}

func (e elsewhere) ProjectAgents(context.Context, string) ([]workspaces.RunningAgent, error) {
	return e.agents, nil
}

func init() {
	for slug, setup := range map[string]stateSetup{
		"a-project-whose-agents-qits-workspaces-runs": func(t testing.TB, b *backend, state string) seeded {
			s := ticketWithADesign(t, b, state)
			project, qid := s.params["projectId"], s.params["qualifiedId"]
			agent := func(id, name string) workspaces.RunningAgent {
				return workspaces.RunningAgent{AgentID: id, Name: name, RunState: "RUNNING", SessionID: str(name + "-session-1"),
					CommandID: str(name + "-command-1"), Activity: str("IDLE")}
			}
			b.deskOf().Runner = elsewhere{agents: []workspaces.RunningAgent{agent(runnerDesk, "desk"),
				agent(runnerBuilder, "ui-builder"), agent(runnerRoom, "refinement-"+qid)}}
			b.sql(`insert into front_desk (project_id, desired, on_workspaces) values ($1, 'RUNNING', true)
				on conflict (project_id) do update set desired = 'RUNNING', on_workspaces = true`, project)
			b.sql(`insert into runner_agent (project_id, name, agent_id) values ($1, $2, $3)`, project, "refinement-"+qid, runnerRoom)
			b.sql(`update refinement set session_state = 'RUNNING', session_id = 'refinement-session-1',
				session_command_id = 'refinement-command-1' where project_id = $1`, project)
			delete(s.params, "designId")
			return s
		},
		"a-project-whose-front-desk-can-be-leased": func(t testing.TB, b *backend, state string) seeded {
			tok := token()
			p := b.contract(tok, state)
			version := token()
			d := b.env.Deps
			d.Config.Domain = "contract.example.test"
			d.Config.Desk.AgentImageRepo = "registry.qits.contract.example.test/qits/project-agent"
			d.Config.Desk.AgentImageVersion = version
			d.Config.Desk.DaemonAPIToken = "qits-projects-daemon"
			d.Tokens = &testkit.Tokens{}
			b.leases.Detail = "no target has a free DESK slot"
			return seeded{params("projectId", p.id), []string{tok, version}}
		},
		"a-project-whose-front-desk-is-running": func(t testing.TB, b *backend, state string) seeded {
			tok := token()
			p := b.contract(tok, state)
			routes := &daemontest.Routes{}
			routes.Set("POST front-desk/prompt", 200, frontDeskPrompted)
			routes.Set("GET front-desk/last-answer", 200, frontDeskAnswer)
			b.daemon(t, p.id, 3, routes)
			return seeded{params("projectId", p.id), []string{tok}}
		},
		"a-project-whose-named-agent-is-running": func(t testing.TB, b *backend, state string) seeded {
			tok := token()
			p := b.contract(tok, state)
			routes := &daemontest.Routes{}
			routes.Set("GET named-agents", 200, namedAgentsListed)
			routes.Set("POST named-agents/ui-builder/prompt", 200, namedAgentPrompted)
			routes.Set("GET named-agents/ui-builder/last-answer", 200, namedAgentAnswer)
			routes.Set("GET front-desk/last-answer", 200, frontDeskAnswer)
			b.daemon(t, p.id, 4, routes)
			return seeded{params("projectId", p.id, "name", "ui-builder"), []string{tok}}
		},
		"a-project-whose-desk-received-a-trigger-message": func(t testing.TB, b *backend, state string) seeded {
			tok := token()
			p := b.contract(tok, state)
			b.window(deskTriggerWindow, p.id, p.slug, "\n\nMoved to VERIFIED:\n- "+p.slug+"-1580 (Desk triggers read door)"+
				"\n\nNeeds your approval:\n- contract-service-rr-7 (Release qits-1580; waits on manual-review: a person approves), fold 5eed5eed",
				[]triggerLine{
					{id: "16040000-0000-4000-8000-000000000011", source: "work-verified", itemRef: p.slug + "-1580",
						itemID: "16040000-0000-4000-8000-000000000021", label: "Desk triggers read door",
						cause: "tok-workspace-agent-contract", eventID: "16040000-0000-4000-8000-000000000031", at: deskTriggerOpened},
					{id: "16040000-0000-4000-8000-000000000012", source: "approval-needed", itemRef: "contract-service-rr-7",
						itemID: "16040000-0000-4000-8000-000000000022", label: "Release qits-1580; waits on manual-review: a person approves",
						cause: "fold 5eed5eed", eventID: "16040000-0000-4000-8000-000000000032", at: deskTriggerOpened.Add(time.Minute)},
				})
			return seeded{params("projectId", p.id), []string{tok}}
		},
		"a-project-whose-desk-was-addressed-in-a-comment": func(t testing.TB, b *backend, state string) seeded {
			tok := token()
			p := b.contract(tok, state)
			ticket := b.ticket(p, "Desk mentions carry their comment")
			label := "Desk mentions carry their comment; from " + seederName
			comment := deskCommentID
			b.window(deskCommentWindow, p.id, p.slug, "\n\nComments to @desk:\n- "+ticket.qid+" ("+label+")", []triggerLine{
				{id: "16600000-0000-4000-8000-000000000011", source: "desk-mentioned", itemRef: ticket.qid, itemID: ticket.id,
					label: label, cause: "comment " + deskCommentID[:8], eventID: "16600000-0000-4000-8000-000000000031",
					commentID: &comment, at: deskTriggerOpened},
			})
			return seeded{params("projectId", p.id), []string{tok}}
		},
		"an-agent-launch-image-in-use": func(t testing.TB, b *backend, state string) seeded {
			agent, workspace := token(), token()
			d := b.env.Deps
			d.Config.Desk.AgentImageRepo = "registry.qits.contract.example.test/qits/project-agent"
			d.Config.Desk.AgentImageVersion = agent
			d.Config.Desk.RefinementImageRepo = "registry.qits.contract.example.test/qits/workspace"
			d.Config.Desk.RefinementImageVersion = workspace
			return seeded{params(), []string{agent, workspace}}
		},
	} {
		if _, taken := stateSetups[slug]; taken {
			panic("two setups of the state " + slug)
		}
		stateSetups[slug] = setup
	}
}
