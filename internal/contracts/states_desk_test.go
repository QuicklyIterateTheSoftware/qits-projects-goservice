package contracts_test

import (
	"context"
	"testing"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/deployments"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/guide"
	"qits.wohlben.eu/qits-projects-goservice/internal/nodescontrol"
	"qits.wohlben.eu/qits-projects-goservice/internal/notify"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The desk's states (qits-3395), seeded as Java's ProviderStates seeds them.

// The fixed rows of the trigger states (ProviderStates DESK_TRIGGER_WINDOW and its kin).
const (
	deskTriggerWindow = "16040000-0000-4000-8000-000000000001"
	deskCommentWindow = "16600000-0000-4000-8000-000000000001"
	deskCommentID     = "16600000-0000-4000-8000-000000000041"
	deskWaitWindow    = "54500000-0000-4000-8000-000000000001"
)

var deskTriggerOpened = time.Date(2026, 1, 1, 0, 1, 0, 0, time.UTC)

// deskOf is the backend's desk service.
func (b *backend) deskOf() *desk.Service { return b.env.Deps.Desk.(*desk.Service) }

// window writes a DELIVERED desk trigger window and its lines, as Java writes them straight to the
// two tables; happened is what its message has below its head.
func (b *backend) window(id, projectID, happened string, lines []triggerLine) {
	closed := deskTriggerOpened.Add(15*time.Minute + 5*time.Second)
	attempt := closed.Add(time.Second)
	message := notify.WrapNotification(desktriggers.Marker(id) + " · guide 0000000000000000\n" + happened)
	b.sql(`insert into desk_trigger_window (id, project_id, opened_at, state, message, closed_at, attempts,
		last_attempt_at, last_status, accepted_at, command_id) values ($1, $2, $3, 'DELIVERED', $4, $5, 1, $6, 200, $6,
		'desk-command-1')`, id, projectID, deskTriggerOpened, message, closed, attempt)
	for _, l := range lines {
		b.sql(`insert into desk_trigger_event (id, window_id, source, item_ref, item_id, label, cause, event_id, occurred_at,
			admitted_at, comment_id, shown_ref, shown_project_id, shown_label)
			values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $9, $10, $11, $12, $13)`,
			l.id, id, l.source, l.itemRef, l.itemID, l.label, l.cause, l.eventID, l.at, l.commentID, l.shownRef, l.shownProject, l.shownLabel)
	}
}

type triggerLine struct {
	id, source, itemRef, itemID, label, cause, eventID string
	commentID                                          *string
	// What a person is shown of a wait's line; nil for the other sources.
	shownRef, shownProject, shownLabel *string
	at                                 time.Time
}

// The agents that qits-workspaces runs (qits-4855).
const (
	runnerDesk    = "48550000-0000-4000-8000-000000000001"
	runnerBuilder = "48550000-0000-4000-8000-000000000002"
	runnerRoom    = "48550000-0000-4000-8000-000000000003"
)

// elsewhere is a fake qits-workspaces that runs these agents, each answering the text its name
// has in texts.
type elsewhere struct {
	desk.Runner
	agents []workspaces.RunningAgent
	texts  map[string]string
}

func (e elsewhere) ProjectAgents(context.Context, string) ([]workspaces.RunningAgent, error) {
	return e.agents, nil
}

func (e elsewhere) ProjectAgentAnswer(_ context.Context, _, name string) (workspaces.AgentAnswer, error) {
	return workspaces.AgentAnswer{Text: str(e.texts[name]), At: str("2026-01-01T00:00:00Z"), SessionID: str(name + "-session-1")}, nil
}

func (e elsewhere) WorkspaceHarnesses(context.Context, int64) (workspaces.CapabilityReport, error) {
	return workspaces.CapabilityReport{}, nil
}

func (e elsewhere) PromptProjectAgent(context.Context, string, string) error { return nil }

func (e elsewhere) WantProjectAgents(context.Context, string, workspaces.ProjectAgents) ([]workspaces.RunningAgent, error) {
	return e.agents, nil
}

// home is the platform's own project, whose workspace runs the desk, the UI builder and the rooms of
// all projects (qits-5404).
func (b *backend) home() string {
	b.sql("insert into project (id, name, slug) values ('p-home', 'qits', 'qits') on conflict do nothing")
	return "p-home"
}

// runs makes a fake qits-workspaces run the desk and the UI builder.
func (b *backend) runs(names ...string) {
	home := b.home()
	ids := map[string]string{"desk": runnerDesk, "ui-builder": runnerBuilder}
	e := elsewhere{texts: map[string]string{"desk": "Two tickets are ready for dev.",
		"ui-builder": "Pitched one snapshot: the header without its banner."}}
	for _, name := range names {
		e.agents = append(e.agents, workspaces.RunningAgent{AgentID: ids[name], Name: name, RunState: "RUNNING",
			SessionID: str(name + "-session-1"), CommandID: str(name + "-command-1"), Activity: str("IDLE")})
	}
	b.deskOf().Runner = e
	for _, name := range names {
		b.sql("insert into runner_agent (project_id, name, agent_id) values ($1, $2, $3)", home, name, ids[name])
	}
	b.sql(`insert into front_desk (project_id, desired, on_workspaces) values ($1, 'RUNNING', true)
		on conflict (project_id) do update set desired = 'RUNNING', on_workspaces = true`, home)
}

// converses is a desk in a conversation since deskTriggerOpened, which the
// platform replaces daily; waitsFor is why one that is to end goes on.
func (b *backend) converses(waitsFor *string) {
	b.runs("desk")
	e := b.deskOf().Runner.(elsewhere)
	e.agents[0].EndSessionWaitsFor, e.agents[0].Harness = waitsFor, str("CLAUDE")
	b.sql(`update front_desk set session_id = 'desk-session-1', session_since = $1`, deskTriggerOpened)
	b.sql(`update project set new_conversation_seconds = 86400 where slug = 'qits'`)
}

// opensHeld is a platform with one held deployment, whose release request says
// why, and one target in maintenance.
type opensHeld struct{ app.NoReleases }

func (opensHeld) OpenRequests(context.Context, string) ([]app.OpenRequest, error) { return nil, nil }

func (opensHeld) NeededRequest(context.Context, string) (*app.NeededRequest, error) {
	return &app.NeededRequest{Hold: &app.DeployHold{By: seederName, Reason: "the other service must be live first"}}, nil
}

func (opensHeld) HeldDeployments(context.Context) ([]deployments.Held, error) {
	return []deployments.Held{{ID: "55150000-0000-4000-8000-000000000001", Application: "contract-service", Version: "2026.101.1",
		Environment: "dev", Project: "qits", ReleaseRequest: "contract-service-rr-7",
		AutoResolve: &deployments.AutoResolve{ReleaseRequest: "other-service-rr-3", State: "WAITING"}}}, nil
}

func (opensHeld) Nodes(context.Context) ([]nodescontrol.Node, error) {
	return []nodescontrol.Node{{Name: "contract-node", Maintenance: &nodescontrol.Maintenance{}}}, nil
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
				on conflict (project_id) do update set desired = 'RUNNING', on_workspaces = true`, b.home())
			b.sql(`insert into runner_agent (project_id, name, agent_id) values ($1, $2, $3)`, b.home(), "refinement-"+qid, runnerRoom)
			b.sql(`update refinement set session_state = 'RUNNING', session_id = 'refinement-session-1',
				session_command_id = 'refinement-command-1' where project_id = $1`, project)
			delete(s.params, "designId")
			return s
		},
		"a-project-whose-front-desk-is-running": func(t testing.TB, b *backend, state string) seeded {
			tok := token()
			p := b.contract(tok, state)
			b.runs("desk")
			return seeded{params("projectId", p.id), []string{tok}}
		},
		"a-desk-in-a-conversation": func(t testing.TB, b *backend, state string) seeded {
			tok := token()
			p := b.contract(tok, state)
			b.converses(nil)
			return seeded{params("projectId", p.id), []string{tok}}
		},
		"a-desk-whose-conversation-is-to-be-replaced": func(t testing.TB, b *backend, state string) seeded {
			tok := token()
			p := b.contract(tok, state)
			b.converses(str("WORKING"))
			b.sql(`update front_desk set end_session_id = session_id, end_session_asked_at = $1, end_session_asked_by = $2`,
				deskTriggerOpened.Add(time.Hour), seederName)
			return seeded{params("projectId", p.id), []string{tok}}
		},
		"a-desk-whose-conversation-is-to-end-at-once": func(t testing.TB, b *backend, state string) seeded {
			tok := token()
			p := b.contract(tok, state)
			b.converses(str("DAEMON_UNREACHABLE"))
			b.sql(`update front_desk set end_session_asked_at = $1, end_session_forced_at = $1, end_session_asked_by = $2, next_harness = 'AGY'`,
				deskTriggerOpened.Add(time.Hour), seederName)
			return seeded{params("projectId", p.id), []string{tok}}
		},
		"a-desk-whose-chosen-harness-is-not-signed-in": func(t testing.TB, b *backend, state string) seeded {
			tok := token()
			p := b.contract(tok, state)
			b.converses(nil)
			b.sql(`update front_desk set next_harness = 'AGY'`)
			b.sql(`insert into agent_harness_capability (id, harness, image_version, harness_version, models, effort_levels, models_enumerated,
				effort_supported, authenticated, auth_detail, probe_failed, probe_detail, reported_by, reported_at)
				values ('58590000-0000-4000-8000-000000000001', 'AGY', '1', '1', '', '', false, false, false, 'No login.', false, '', 'contract', $1)`, deskTriggerOpened)
			return seeded{params("projectId", p.id), []string{tok}}
		},
		"a-desk-without-a-conversation": func(t testing.TB, b *backend, state string) seeded {
			tok := token()
			p := b.contract(tok, state)
			b.runs("desk")
			return seeded{params("projectId", p.id), []string{tok}}
		},
		"a-project-whose-named-agent-is-running": func(t testing.TB, b *backend, state string) seeded {
			tok := token()
			p := b.contract(tok, state)
			b.runs("desk", "ui-builder")
			return seeded{params("projectId", p.id, "name", "ui-builder"), []string{tok}}
		},
		"a-project-whose-desk-received-a-trigger-message": func(t testing.TB, b *backend, state string) seeded {
			tok := token()
			p := b.contract(tok, state)
			b.window(deskTriggerWindow, p.id, "- Moved to VERIFIED: "+p.slug+"-1580 (Desk triggers read door)"+
				"\n- Needs your approval: contract-service-rr-7 (Release qits-1580; waits on manual-review: a person approves), fold 5eed5eed",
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
			b.window(deskCommentWindow, p.id, "- Comment to @desk: "+ticket.qid+", from "+seederName, []triggerLine{
				{id: "16600000-0000-4000-8000-000000000011", source: "desk-mentioned", itemRef: ticket.qid, itemID: ticket.id,
					label: label, cause: "comment " + deskCommentID[:8], eventID: "16600000-0000-4000-8000-000000000031",
					commentID: &comment, at: deskTriggerOpened},
			})
			return seeded{params("projectId", p.id), []string{tok}}
		},
		// One wait on a release request of another project, and a timer.
		"a-project-whose-desk-was-told-of-its-waits": func(t testing.TB, b *backend, state string) seeded {
			tok, otherTok := token(), token()
			p, other := b.contract(tok, state), b.project("Other project", "other-"+otherTok, state)
			const request, timer = "54500000-0000-4000-8000-000000000021", "54500000-0000-4000-8000-000000000022"
			live, over := "Wait closed: other-service-rr-7 is live. Your label: \"other-service-rr-7 live\"", "Timer up: \"look at the queue\""
			b.window(deskWaitWindow, p.id, "- "+live+"\n- "+over, []triggerLine{
				{id: "54500000-0000-4000-8000-000000000011", source: "wait", itemRef: request, itemID: request, label: live,
					cause: "wait \"other-service-rr-7 live\" MATCHED", eventID: "54500000-0000-4000-8000-000000000031", at: deskTriggerOpened,
					shownRef: str("other-service-rr-7"), shownProject: &other.id, shownLabel: str("other-service-rr-7 live: matched")},
				{id: "54500000-0000-4000-8000-000000000012", source: "wait", itemRef: timer, itemID: timer, label: over,
					cause: "wait \"look at the queue\" TIMED_OUT", eventID: "54500000-0000-4000-8000-000000000032",
					at: deskTriggerOpened.Add(time.Minute), shownLabel: str("look at the queue: timed out")},
			})
			return seeded{params("projectId", p.id), []string{tok, otherTok}}
		},
		// The hash of the guide is a token: it changes with every text of a guide.
		"a-platform-with-work-for-a-new-desk": func(t testing.TB, b *backend, state string) seeded {
			tok := token()
			p := b.contract(tok, state)
			const home = "55150000-0000-4000-8000-000000000002" // a caller's token names it
			b.sql("insert into project (id, name, slug) values ($1, 'qits', 'qits')", home)
			ticket := b.ticket(p, "Decide on the retention")
			b.sql("update entity set blocked = true, blocked_reason = 'needs a decision of the owner' where id = $1", ticket.id)
			d := b.env.Deps
			d.Releases, d.Deployments, d.Nodes = opensHeld{}, opensHeld{}, opensHeld{}
			return seeded{params("projectId", home), []string{tok, guide.RenderHash(context.Background(), d, "desk")}}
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
