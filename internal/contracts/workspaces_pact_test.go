package contracts_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
	workspacesgoldenmasters "qits.wohlben.eu/qits-workspaces-golden-masters"
)

// workspacesClient is the call site of the calls to qits-workspaces.
const workspacesClient = "internal/workspaces.Client.do"

// workspacesPact binds the agents of a work item with the ids they are joined by
// (qits-4870): the readable ones, since the technical ids leave the answers with
// qits-4915, and what this service falls back to is in no pact. It binds what says who a work item can be assigned to, and the
// fields that say whether an agent is ad-hoc, on which
// the permission to schedule hangs (qits-4863). qits-workspaces records no ad-hoc
// agent for getAgent, only a standing one: the pact binds where the kind stands,
// and that another kind schedules nothing. Not bound, as they are null in some
// recorded agents: an agent's phase, activity, waitingOn and startRefusal, and
// the workspaceRowId of a new one.
func workspacesPact(t *testing.T) contracts.ConsumerPact {
	gm := contracts.MustReadGoldenMasters(t, workspacesgoldenmasters.FS, "qits-workspaces-goservice")
	return gm.Pact(t, "qits-projects-goservice", nil,
		// The agents of a work item: the item they stand on, their wrapper, and
		// the branches they pushed.
		contracts.GoldenRow{Trigger: contracts.OnSchedule("work.Service.ReconcileVerified"), State: "a project with agents bound to work items",
			OperationID: "listAgentDispatchReferences", Client: workspacesClient,
			Consumes: []string{"entries[].agent.agentId", "entries[].agent.workspaceRowId", "entries[].agent.repositoryName",
				"entries[].agent.entityId", "entries[].agent.wrapperBranch", "entries[].agent.state",
				"entries[].agent.runState", "entries[].agent.slot", "entries[].agent.branches[].repositoryName",
				"entries[].agent.branches[].branch"},
			AnyLength: []string{"entries[].agent.branches"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.ReadAgents(ctx, []string{op.Params["bugTicketId"]})
				if err != nil {
					return err
				}
				if len(got) == 0 {
					return fmt.Errorf("read no agent")
				}
				for _, a := range got {
					if a.EntityID == nil || a.Item != *a.EntityID || a.Repository.Name == "" ||
						a.WorkspaceRowID == nil || len(a.Branches) == 0 || a.Branches[0].Repository.Name == "" {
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
				if got := c.WorkOf(ctx, op.Params["agentId"]); got == "" || got == op.Params["bugTicketId"] {
					return fmt.Errorf("the agent's work item reads %q", got)
				}
				return nil
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("dispatchWork"), State: "a wrapper repository and a ticket to dispatch",
			OperationID: "dispatchAgent", Client: workspacesClient,
			Consumes: []string{"agent.agentId", "fresh", "agentLaunch"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				var ask struct{ EntityTitle, EntityStatus, Instruction string }
				if err := json.Unmarshal(op.Body, &ask); err != nil {
					return err
				}
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient, Log: slog.New(slog.DiscardHandler)}
				got, err := c.Dispatch(ctx, op.Params["repositoryId"], op.Params["wrapperBranch"], workspaces.Subject{
					WorkID: op.Params["ticketId"], QualifiedID: op.Params["ticketQualifiedId"], Title: ask.EntityTitle,
					Status: ask.EntityStatus, Archetype: "TICKET"}, ask.Instruction)
				if err == nil && (got.AgentID == "" || got.AgentLaunch == nil) {
					err = fmt.Errorf("the dispatch reads %+v", got)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("dispatchWork"), State: "an agent working on a ticket",
			OperationID: "deliverAgentTurn", Client: workspacesClient,
			Consumes: []string{"agentId", "delivered", "launched", "resumed", "detail"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				var ask struct{ Text string }
				if err := json.Unmarshal(op.Body, &ask); err != nil {
					return err
				}
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient, Log: slog.New(slog.DiscardHandler)}
				if got := c.Turn(ctx, op.Params["ticketId"], ask.Text); !got.Spoken() {
					return fmt.Errorf("the turn reads %+v", got)
				}
				return nil
			}},
		// Whose agent runs already, as each press and each release asks it.
		contracts.GoldenRow{Trigger: contracts.OnOperation("dispatchWork"), State: "an agent working on a ticket",
			OperationID: "listAgentDispatchReferences", Client: workspacesClient,
			Consumes: []string{"entries[].agent.agentId", "entries[].agent.entityId", "entries[].agent.repositoryName", "entries[].agent.state",
				"entries[].agent.runState", "entries[].agent.slot"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.ReadAgents(ctx, []string{op.Params["ticketId"]})
				if err == nil && (len(got) != 1 || !got[0].Active() || got[0].Item == "" || got[0].Item == op.Params["ticketId"] ||
					got[0].Repository.Name == "") {
					err = fmt.Errorf("read %+v", got)
				}
				return err
			}},
		// The new state of an item, for its agent.
		contracts.GoldenRow{Trigger: contracts.OnOperation("setWorkStatus"), State: "an agent working on a ticket",
			OperationID: "markAgentDispatchEntity", Client: workspacesClient,
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				var ask struct{ Title, Status string }
				if err := json.Unmarshal(op.Body, &ask); err != nil {
					return err
				}
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				c.EntityChanged(ctx, workspaces.Signal{WorkID: op.Params["ticketId"], Title: ask.Title, Status: ask.Status})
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
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.LiveAgents(ctx, op.Params["projectId"])
				if err != nil {
					return err
				}
				for _, a := range got {
					if a.AgentID == "" || a.Item == "" || a.Item != a.EntityID || a.DisplayName() == "" || a.Removed() {
						return fmt.Errorf("read %+v", a)
					}
				}
				if len(got) == 0 {
					return fmt.Errorf("read no agent")
				}
				return nil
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
		contracts.GoldenRow{Trigger: contracts.OnSchedule("desk.Keeper"), State: "a project with no agents of its own",
			OperationID: "putProjectAgents", Client: workspacesClient,
			// The other fields are read too, but are null in a recorded agent that was only just created,
			// which the kit cannot match in a list of two; listProjectAgents below binds them.
			Consumes: []string{"[].agentId", "[].name", "[].runState"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				var want workspaces.ProjectAgents
				// The kit hands the recorded body over with its state params still as {name}.
				body := string(op.Body)
				for name, value := range op.Params {
					body = strings.ReplaceAll(body, "{"+name+"}", value)
				}
				if err := json.Unmarshal([]byte(body), &want); err != nil {
					return err
				}
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.WantProjectAgents(ctx, op.Params["projectId"], want)
				if err == nil && len(got) != len(want.Agents) {
					err = fmt.Errorf("wanted %d agents, read %+v", len(want.Agents), got)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnSchedule("desktriggers.Service.Keep"), State: "a project with a running desk",
			OperationID: "listProjectAgents", Client: workspacesClient,
			Consumes: []string{"[].agentId", "[].name", "[].runState", "[].sessionId", "[].commandId", "[].tokenSubject", "[].activity",
				"[].messageUnheard", "[].startRefusal"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.ProjectAgents(ctx, op.Params["projectId"])
				if err == nil && (len(got) != 1 || got[0].Name != "desk" || got[0].TokenSubject == nil) {
					err = fmt.Errorf("read %+v", got)
				}
				return err
			}},
		contracts.GoldenRow{Trigger: contracts.OnOperation("getAgentLastAnswer"), State: "a project with a running desk",
			OperationID: "getProjectAgentLastAnswer", Client: workspacesClient, Consumes: []string{"sessionId", "text", "at"},
			Call: func(ctx context.Context, base string, op contracts.Operation) error {
				c := &workspaces.Client{BaseURL: base, HTTP: http.DefaultClient}
				got, err := c.ProjectAgentAnswer(ctx, op.Params["projectId"], "desk")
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
