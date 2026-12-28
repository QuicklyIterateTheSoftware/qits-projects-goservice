package contracts_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"testing"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
	workspacesgoldenmasters "qits.wohlben.eu/qits-workspaces-golden-masters"
)

// workspacesClient is the call site of the calls to qits-workspaces.
const workspacesClient = "internal/workspaces.Client.do"

// technicalID is the id a readable one is sent in place of.
const technicalID = "00000000-0000-4000-8000-000000000001"

// ticketOf is the item of a state that names it by its qualified id.
func ticketOf(op contracts.Operation) workspaces.Item {
	return workspaces.Item{ID: technicalID, QualifiedID: op.Params["ticketQualifiedId"]}
}

// contractProject is the slug of the project of qits-workspaces' states.
const contractProject = "contract-qits"

// namesRepository is the recorded body of an operation as this service sends
// it: with the repository's project and name in place of its id, which the
// recordings still have (qits-4936).
func namesRepository(t *testing.T, gm *contracts.GoldenMasters, state, operation, name string) []byte {
	t.Helper()
	op, err := gm.Operation(state, operation)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(op.Body, &body); err != nil {
		t.Fatal(err)
	}
	delete(body, "repositoryId")
	body["projectSlug"], body["repositoryName"] = contractProject, name
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return []byte(op.Example(string(raw)))
}

// workspacesPact binds the agents of a work item with the ids they are joined by
// (qits-4870): the readable ones, and no technical one. The requests name
// items by their qualified ids, projects by their slugs, and a repository by its
// project and name (qits-4936). What says that a repository is another
// project's, gone or not known decides whether an item is released and closed
// (qits-4915); what is left out then is bound by no pact, as a pact cannot say
// that a field is missing, nor that one in a list is always true. It binds what says who a work item can be assigned to, and the
// fields that say whether an agent is ad-hoc, on which
// the permission to schedule hangs (qits-4863). qits-workspaces records no ad-hoc
// agent for getAgent, only a standing one: the pact binds where the kind stands,
// and that another kind schedules nothing. Not bound, as they are null in some
// recorded agents: an agent's phase, activity, waitingOn and startRefusal, and
// the workspaceRowId of a new one.
func workspacesPact(t *testing.T) contracts.ConsumerPact {
	gm := contracts.MustReadGoldenMasters(t, workspacesgoldenmasters.FS, "qits-workspaces-goservice")
	const dispatched, stated = "a wrapper repository and a ticket to dispatch by its qualified id", "a project with no agents of its own named by its slug"
	const ending = "a project with a running desk whose session shall end"
	// What an agent and its branch say of their repository in a state: the
	// fields of both, and what this service reads of them.
	repository := func(state string, fields []string, reads func(workspaces.Repository) bool) contracts.GoldenRow {
		of := func(fields []string) (paths []string) {
			for _, f := range fields {
				paths = append(paths, "entries[].agent."+f, "entries[].agent.branches[]."+f)
			}
			return paths
		}
		return contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.ReconcileVerified"), State: state,
			OperationID: "listAgentDispatchReferences", Variant: state, Client: workspacesClient,
			Consumes: append(of(fields), "entries[].agent.agentId", "entries[].agent.entityId", "entries[].agent.branches[].branch"),
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.ReadAgents(ctx, []workspaces.Item{ticketOf(op)})
				if err != nil {
					return err
				}
				if on, err := workspaces.OnItem(nil, got, ticketOf(op)); err != nil || len(on) != 1 || len(on[0].Branches) != 1 ||
					!reads(on[0].Repository) || !reads(on[0].Branches[0].Repository) {
					return fmt.Errorf("read %+v, %v", got, err)
				}
				return nil
			}}
	}
	return gm.Pact(t, "qits-projects-goservice", nil,
		// The desk's capacity (qits-5341).
		capacityRow(),
		repository("an agent whose repository belongs to another project", []string{"repositoryName", "repositoryProjectSlug"},
			func(r workspaces.Repository) bool { return r.Name != "" && r.ProjectSlug != "" && !r.Gone }),
		repository("an agent whose repository is gone", []string{"repositoryGone"},
			func(r workspaces.Repository) bool { return r == workspaces.Repository{Gone: true} }),
		repository("an agent whose repository cannot be looked up", nil,
			func(r workspaces.Repository) bool { return r == workspaces.Repository{} }),
		// The agents of a work item: the item they stand on, their wrapper, and
		// the branches they pushed. Asked by the technical id, as for an item
		// whose qualified id is not known: only this state records branches, and
		// it does not know the item by the other.
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.ReconcileVerified"), State: "a project with agents bound to work items",
			OperationID: "listAgentDispatchReferences", Client: workspacesClient,
			Consumes: []string{"entries[].agent.agentId", "entries[].agent.workspaceRowId", "entries[].agent.repositoryName",
				"entries[].agent.repositoryProjectSlug", "entries[].agent.branches[].repositoryProjectSlug", "entries[].agent.entityId", "entries[].agent.wrapperBranch", "entries[].agent.state",
				"entries[].agent.runState", "entries[].agent.slot", "entries[].agent.branches[].repositoryName",
				"entries[].agent.branches[].branch"},
			AnyLength: []string{"entries[].agent.branches"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.ReadAgents(ctx, []workspaces.Item{{ID: op.Params["bugTicketId"]}})
				if err != nil {
					return err
				}
				if len(got) == 0 {
					return fmt.Errorf("read no agent")
				}
				for _, a := range got {
					if a.EntityID == nil || a.Item != *a.EntityID || a.Repository.Name == "" || a.Repository.ProjectSlug == "" ||
						a.WorkspaceRowID == nil || len(a.Branches) == 0 || a.Branches[0].Repository.Name == "" || a.Branches[0].Repository.ProjectSlug == "" {
						return fmt.Errorf("read %+v", a)
					}
				}
				return nil
			}},
		// The work item of a comment's author.
		contracts.GoldenRow{Trigger: contracts.OnOperation("addWorkComment"), State: "an agent with a saved prompt draft",
			OperationID: "getAgent", Client: workspacesClient, Consumes: []string{"entityId"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient, Log: slog.New(slog.DiscardHandler)}
				if got := c.WorkOf(ctx, op.Params["agentId"]); got == "" {
					return fmt.Errorf("the agent's work item reads %q", got)
				}
				return nil
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("dispatchWork"), State: dispatched,
			OperationID: "dispatchAgent", Client: workspacesClient,
			Body: namesRepository(t, gm, dispatched, "dispatchAgent", "contract-qits"), BodyType: "application/json",
			Consumes: []string{"agent.agentId", "fresh", "agentLaunch"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				var ask struct{ EntityTitle, EntityStatus, Instruction string }
				if err := json.Unmarshal(op.Body, &ask); err != nil {
					return err
				}
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient, Log: slog.New(slog.DiscardHandler)}
				got, err := c.Dispatch(ctx, workspaces.Wrapper{ProjectSlug: contractProject, Name: "contract-qits"}, op.Params["wrapperBranch"], workspaces.Subject{
					WorkID: technicalID, QualifiedID: op.Params["ticketQualifiedId"], Title: ask.EntityTitle,
					Status: ask.EntityStatus, Archetype: "TICKET"}, ask.Instruction)
				if err == nil && (got.AgentID == "" || got.AgentLaunch == nil) {
					err = fmt.Errorf("the dispatch reads %+v", got)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("dispatchWork"), State: "an agent working on a ticket asked for by its qualified id",
			OperationID: "deliverAgentTurn", Client: workspacesClient,
			Consumes: []string{"agentId", "delivered", "launched", "resumed", "detail"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				var ask struct{ Text string }
				if err := json.Unmarshal(op.Body, &ask); err != nil {
					return err
				}
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient, Log: slog.New(slog.DiscardHandler)}
				if got := c.Turn(ctx, ticketOf(op), ask.Text); !got.Spoken() {
					return fmt.Errorf("the turn reads %+v", got)
				}
				return nil
			}},
		// Whose agent runs already, as each press and each release asks it.
		contracts.GoldenRow{Trigger: contracts.OnOperation("dispatchWork"), State: "an agent working on a ticket asked for by its qualified id",
			OperationID: "listAgentDispatchReferences", Client: workspacesClient,
			Consumes: []string{"entries[].agent.agentId", "entries[].agent.entityId", "entries[].agent.repositoryName",
				"entries[].agent.repositoryProjectSlug", "entries[].agent.state",
				"entries[].agent.runState", "entries[].agent.slot"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.ReadAgents(ctx, []workspaces.Item{ticketOf(op)})
				if err == nil && (len(got) != 1 || !got[0].Active() || got[0].Item != op.Params["ticketQualifiedId"] ||
					got[0].Repository.Name == "" || got[0].Repository.ProjectSlug == "") {
					err = fmt.Errorf("read %+v", got)
				}
				return err
			}},
		// The new state of an item, for its agent.
		contracts.GoldenRow{Trigger: contracts.OnOperation("setWorkStatus"), State: "an agent working on a ticket asked for by its qualified id",
			OperationID: "markAgentDispatchEntity", Client: workspacesClient,
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				var ask struct{ Title, Status string }
				if err := json.Unmarshal(op.Body, &ask); err != nil {
					return err
				}
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				c.EntityChanged(ctx, workspaces.Signal{WorkID: technicalID, QualifiedID: op.Params["ticketQualifiedId"], Title: ask.Title, Status: ask.Status})
				return nil
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("setWorkStatus"), State: "a running standing agent",
			OperationID: "getAgent", Client: workspacesClient,
			Consumes: []string{"agentId", "state", "kind", "name", "projectSlug"}, Exact: []string{"state", "kind"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				a, err := c.AdhocAgent(ctx, op.Params["agentId"])
				if err == nil && a != nil {
					err = fmt.Errorf("a standing agent reads as the ad-hoc agent %+v", *a)
				}
				return err
			}},
		// The agents a work item can be assigned to (qits-5034): by name, and by id.
		contracts.GoldenRow{Trigger: contracts.OnOperation("patchWork"), State: "a project with agents starting up",
			OperationID: "listAgents", Client: workspacesClient,
			Consumes: []string{"agents[].agentId", "agents[].state", "agents[].entityId"},
			// Recorded with the technical id; this service asks by the slug.
			Query: map[string]string{"projectId": "contract-qits", "state": "ACTIVE"},
			Call: func(ctx context.Context, base string, _ contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.LiveAgents(ctx, "contract-qits")
				if err != nil {
					return err
				}
				for _, a := range got {
					if a.AgentID == "" || a.EntityID == "" || a.DisplayName() == "" || a.Removed() {
						return fmt.Errorf("read %+v", a)
					}
				}
				if len(got) == 0 {
					return fmt.Errorf("read no agent")
				}
				return nil
			}},
		// Those of every project, for a name that the item's own has not (qits-5428).
		contracts.GoldenRow{Trigger: contracts.OnOperation("patchWork"), State: "a project with agents bound to work items",
			OperationID: "listAgents", Client: workspacesClient,
			Consumes: []string{"agents[].agentId", "agents[].state", "agents[].entityId"},
			Call: func(ctx context.Context, base string, _ contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.LiveAgents(ctx, "")
				if err != nil {
					return err
				}
				for _, a := range got {
					if a.AgentID == "" || a.DisplayName() == "" || a.Project() == "" || !a.Active() {
						return fmt.Errorf("read %+v", a)
					}
				}
				if len(got) == 0 {
					return fmt.Errorf("read no agent")
				}
				return nil
			}},
		// On which branches the agents of every project work (qits-5441).
		contracts.GoldenRow{Trigger: contracts.OnOperation("sweepStaleBranches"), State: "a project with agents bound to work items",
			OperationID: "listAgents", Client: workspacesClient, Variant: "their branches",
			Consumes: []string{"agents[].wrapperBranch", "agents[].branches[].branch", "agents[].branches[].pushedAt"},
			Call: func(ctx context.Context, base string, _ contracts.Operation) error {
				got, err := (&workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}).AgentBranches(ctx, time.Time{})
				if err == nil && len(got) == 0 {
					err = fmt.Errorf("read no branch")
				}
				return err
			}},
		// What the desk's opening message reads (qits-5515), which the sweep sends and
		// getDeskOpening answers: the agents of every project, with
		// what they wait on, and the open waits of the project's desk. Not bound, as they are null
		// in some of each recorded list, which the kit cannot match: an agent's activity and
		// waitingSince; nor its kind and name, as no recorded list has an agent with them.
		contracts.GoldenRow{Trigger: contracts.OnSchedule("desktriggers.Service.Keep"), State: "agents of two projects waiting",
			OperationID: "listAgents", Client: workspacesClient, Variant: "what they wait on",
			Consumes: []string{"agents[].agentId", "agents[].state", "agents[].entityId", "agents[].runState", "agents[].waitingOn", "agents[].waits[].state", "agents[].waits[].label", "agents[].waits[].createdAt"},
			Call: func(ctx context.Context, base string, _ contracts.Operation) error {
				got, err := (&workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}).LiveAgents(ctx, "")
				if err == nil && (len(got) == 0 || got[0].EntityID == "" || got[0].RunState == "" || got[0].WaitingOn == "" || got[0].OpenWait() == nil || got[0].OpenWait().Label == "" || got[0].OpenWait().CreatedAt.IsZero()) {
					err = fmt.Errorf("read %+v", got)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnSchedule("desktriggers.Service.Keep"), State: "a project desk with an open wait",
			OperationID: "listDeskWaits", Client: workspacesClient,
			Consumes: []string{"waits[].id", "waits[].label", "waits[].selection.event", "waits[].createdAt", "waits[].expiresAt"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				// Recorded with the project's id; this service asks by the slug.
				got, err := (&workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}).DeskWaits(ctx, op.Params["projectId"])
				if err == nil && (len(got) != 1 || got[0].Label == "" || got[0].Event == "" || got[0].ExpiresAt == nil) {
					err = fmt.Errorf("read %+v", got)
				}
				return err
			}},
		// The queue's workers (qits-5422). The codes that refuse a worker are
		// recorded nowhere, so no pact binds them.
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.PassQueue"), State: "a worker at work",
			OperationID: "listWorkers", Client: workspacesClient,
			Consumes: []string{"enabled", "workers[].id", "workers[].name", "workers[].state", "workers[].createdAt", "workers[].runState", "workers[].workingAt", "workers[].lastActivityAt", "workers[].node"},
			Exact:    []string{"enabled"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				got, err := (&workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}).Workers(ctx, false)
				if err == nil && (!got.Enabled || len(got.Workers) != 1 || got.Workers[0].ID != op.Params["workerId"] || got.Workers[0].Name == "" ||
					got.Workers[0].CreatedAt.IsZero() ||
					got.Workers[0].WorkingAt == nil || got.Workers[0].LastActivityAt == nil) {
					err = fmt.Errorf("read %+v", got)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.PassQueue"), State: "a worker that waits for quota",
			OperationID: "listWorkers", Client: workspacesClient, Variant: "at a usage limit",
			Consumes: []string{"workers[].id", "workers[].state", "workers[].waitsForQuota.since", "workers[].waitsForQuota.until", "workers[].waitsForQuota.window"},
			Call: func(ctx context.Context, base string, _ contracts.Operation) error {
				got, err := (&workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}).Workers(ctx, false)
				if err == nil && (len(got.Workers) != 1 || got.Workers[0].WaitsForQuota == nil || got.Workers[0].WaitsForQuota.Since.IsZero() ||
					got.Workers[0].WaitsForQuota.Until == nil || got.Workers[0].WaitsForQuota.Window == "") {
					err = fmt.Errorf("read %+v", got)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.PassQueue"), State: "a platform that knows its quotas",
			OperationID: "listQuotas", Client: workspacesClient,
			Consumes: []string{"quotas[].harness", "quotas[].window", "quotas[].usedPercent", "quotas[].reportedAt", "harnesses[].harness"},
			Call: func(ctx context.Context, base string, _ contracts.Operation) error {
				got, err := (&workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}).Quotas(ctx)
				if err == nil && (len(got.Quotas) == 0 || got.Quotas[0].Harness == "" || got.Quotas[0].Window == "" || got.Quotas[0].ReportedAt.IsZero() || len(got.Harnesses) == 0) {
					err = fmt.Errorf("read %+v", got)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.PassQueue"), State: "a platform with room for a worker",
			OperationID: "createWorker", Client: workspacesClient, Consumes: []string{"id", "name", "state", "createdAt"},
			Body: []byte(`{"prompt":"Run qits help guide first.","requestKey":"` + technicalID + `","workersPerWorkspace":1}`), BodyType: "application/json",
			Call: func(ctx context.Context, base string, _ contracts.Operation) error {
				got, err := (&workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}).CreateWorker(ctx, "Run qits help guide first.", technicalID, 1, "CLAUDE")
				if err == nil && (got.State != workspaces.WorkerStarted || got.Name == "") {
					err = fmt.Errorf("read %+v", got)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.PassQueue"), State: "a worker at work",
			OperationID: "endWorker", Client: workspacesClient, Consumes: []string{"id", "name", "state"},
			Body: []byte(`{"force":false,"reason":"Its ten items are done."}`), BodyType: "application/json",
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				_, err := (&workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}).EndWorker(ctx, op.Params["workerId"], "Its ten items are done.", false)
				return err
			}},
		// Recorded of an agent on an item; a worker is an agent like it.
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.PassQueue"), State: "a resolved workspace slot with an archived agent session",
			OperationID: "getAgentUsage", Client: workspacesClient,
			Consumes: []string{"models[].inputTokens", "models[].outputTokens", "models[].cacheCreationTokens", "models[].cacheReadTokens"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				got, err := (&workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}).UsedTokens(ctx, op.Params["agentId"])
				if err == nil && got == 0 {
					err = errors.New("no token was read")
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("endWorker"), State: "a worker at work",
			OperationID: "endWorker", Client: workspacesClient, Variant: "by force", Consumes: []string{"id", "name", "state", "createdAt"},
			Body: []byte(`{"force":true,"reason":"It does not answer."}`), BodyType: "application/json",
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				_, err := (&workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}).EndWorker(ctx, op.Params["workerId"], "It does not answer.", true)
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("patchWork"), State: "an agent with a saved prompt draft",
			OperationID: "getAgent", Client: workspacesClient, Consumes: []string{"agentId", "state", "entityId"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				a, err := c.AgentByID(ctx, op.Params["agentId"])
				if err == nil && (a == nil || a.DisplayName() == "" || a.Removed()) {
					err = fmt.Errorf("read %+v", a)
				}
				return err
			}},
		// A named agent's project says whether an item of this one can be its.
		contracts.GoldenRow{Trigger: contracts.OnOperation("patchWork"), State: "a running standing agent",
			OperationID: "getAgent", Variant: "a standing agent", Client: workspacesClient,
			Consumes: []string{"agentId", "state", "name", "projectSlug"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				a, err := c.AgentByID(ctx, op.Params["agentId"])
				if err == nil && (a == nil || a.ProjectSlug == "" || !a.Of(a.ProjectSlug)) {
					err = fmt.Errorf("read %+v", a)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("patchWork"), State: "no agent with that id",
			// Only this message makes an agent gone, and its work orphaned (qits-5036).
			OperationID: "getAgent", Client: workspacesClient, Consumes: []string{"message"}, Exact: []string{"message"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				a, err := c.AgentByID(ctx, op.Params["agentId"])
				if err == nil && a != nil {
					err = fmt.Errorf("read %+v", *a)
				}
				return err
			}},
		// A project's agents in qits-workspaces (qits-4854).
		contracts.GoldenRow{Trigger: contracts.OnSchedule("desk.Keeper"), State: stated,
			OperationID: "putProjectAgents", Client: workspacesClient,
			Body: namesRepository(t, gm, stated, "putProjectAgents", "invoices"), BodyType: "application/json",
			// The other fields are read too, but are null in a recorded agent that was only just created,
			// which the kit cannot match in a list of two; listProjectAgents below binds them.
			Consumes: []string{"[].agentId", "[].name", "[].runState"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				var want workspaces.ProjectAgents
				if err := json.Unmarshal(namesRepository(t, gm, stated, "putProjectAgents", "invoices"), &want); err != nil {
					return err
				}
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.WantProjectAgents(ctx, op.Params["projectSlug"], want)
				if err == nil && len(got) != len(want.Agents) {
					err = fmt.Errorf("wanted %d agents, read %+v", len(want.Agents), got)
				}
				return err
			}},
		// The desk's conversation shall end (qits-5513).
		contracts.GoldenRow{Trigger: contracts.OnSchedule("desk.Keeper"), State: ending,
			OperationID: "putProjectAgents", Variant: ending, Client: workspacesClient,
			Body: namesRepository(t, gm, ending, "putProjectAgents", "invoices"), BodyType: "application/json",
			Consumes: []string{"[].agentId", "[].name", "[].runState", "[].sessionId", "[].endSessionWaitsFor"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				var want workspaces.ProjectAgents
				if err := json.Unmarshal(namesRepository(t, gm, ending, "putProjectAgents", "invoices"), &want); err != nil {
					return err
				}
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.WantProjectAgents(ctx, op.Params["projectId"], want)
				if err == nil && (len(got) != 1 || got[0].SessionID == nil || got[0].EndSessionWaitsFor == nil) {
					err = fmt.Errorf("read %+v", got)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnSchedule("desktriggers.Service.Keep"), State: "a project with a running desk named by its slug",
			OperationID: "listProjectAgents", Client: workspacesClient,
			Consumes: []string{"[].agentId", "[].name", "[].runState", "[].sessionId", "[].commandId", "[].tokenSubject", "[].activity",
				"[].messageUnheard", "[].startRefusal"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.ProjectAgents(ctx, op.Params["projectSlug"])
				if err == nil && (len(got) != 1 || got[0].Name != "desk" || got[0].TokenSubject == nil) {
					err = fmt.Errorf("read %+v", got)
				}
				return err
			}},
		// What the harnesses can do, for the catalogue: where the project's agents run, and that
		// workspace's report.
		contracts.GoldenRow{Trigger: contracts.OnSchedule("desk.Keeper"), State: "a project with a running desk named by its slug",
			OperationID: "listProjectAgents", Client: workspacesClient, Consumes: []string{"[].name", "[].runState", "[].workspaceRowId"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.ProjectAgents(ctx, op.Params["projectSlug"])
				if err == nil && (len(got) != 1 || got[0].RunState != "RUNNING" || got[0].WorkspaceRowID == nil) {
					err = fmt.Errorf("read %+v", got)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnSchedule("desk.Keeper"), State: "a workspace slot with its daemon connected",
			OperationID: "listWorkspaceHarnesses", Client: workspacesClient,
			Consumes: []string{"imageVersion", "reportedBy", "capabilities[].harness", "capabilities[].harnessVersion", "capabilities[].models",
				"capabilities[].modelsEnumerated", "capabilities[].effortSupported", "capabilities[].effortLevels",
				"capabilities[].authenticated", "capabilities[].authDetail", "capabilities[].probeFailed", "capabilities[].probeDetail"},
			AnyLength: []string{"capabilities", "capabilities[].models", "capabilities[].effortLevels"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				workspace, err := strconv.ParseInt(op.Params["workspaceId"], 10, 64)
				if err != nil {
					return err
				}
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.WorkspaceHarnesses(ctx, workspace)
				if err == nil && (got.ImageVersion == "" || len(got.Capabilities) != 1 || got.Capabilities[0].Harness == nil) {
					err = fmt.Errorf("read %+v", got)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("getAgentLastAnswer"), State: "a project with a running desk named by its slug",
			OperationID: "getProjectAgentLastAnswer", Client: workspacesClient, Consumes: []string{"sessionId", "text", "at"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.ProjectAgentAnswer(ctx, op.Params["projectSlug"], "desk")
				if err == nil && (got.Text == nil || got.At == nil) {
					err = fmt.Errorf("read %+v", got)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnSchedule("desktriggers.Service.Keep"), State: "an agent working on a ticket",
			OperationID: "promptAgent", Client: workspacesClient, Body: []byte(`{"text":"Look."}`), BodyType: "application/json",
			Consumes: []string{"agentId"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				return c.PromptProjectAgent(ctx, op.Params["agentId"], "Look.")
			}})
}
