package contracts_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"

	"qits.wohlben.eu/qits-eventstream-golib"
	githostgoldenmasters "qits.wohlben.eu/qits-githost-golden-masters"
	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-integrations-golib/ids"
	observabilitygoldenmasters "qits.wohlben.eu/qits-observability-golden-masters"
	releasegoldenmasters "qits.wohlben.eu/qits-release-golden-masters"
	systemgoldenmasters "qits.wohlben.eu/qits-system-golden-masters"
	workspacesgoldenmasters "qits.wohlben.eu/qits-workspaces-golden-masters"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/projects"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

// The message pacts of the durable listeners (qits-5245): per name each one
// subscribes to, the payload its provider recorded, given to the listener's
// real handler. The handlers read a database, so they run over the service's
// own (testkit.Start, one for all the messages, started by the first one that
// is handled): the pacts are built without it, for the call guard.

// listenerDeps is the running service the handlers read, started once.
type listenerDeps struct {
	t    *testing.T
	once sync.Once
	env  *testkit.Env
}

func (l *listenerDeps) deps() *app.Deps {
	l.once.Do(func() { l.env = testkit.Start(l.t) })
	return l.env.Deps
}

// frame is the payload as the bus hands it to a listener.
func frame(name, publisher string, payload []byte) eventstream.Frame {
	return eventstream.Frame{ID: ids.New().String(), Name: name, Publisher: publisher, Payload: string(payload)}
}

// workListener is the listener of work.Listeners with consumerID: the
// wrapper endings, the wrapper's configuration (projects.Service.Listener) and
// the outside needs, the ended agents, the returned branches and the finished agents.
func (l *listenerDeps) workListener(consumerID string) (eventstream.Listener, error) {
	for _, li := range work.Listeners(l.deps()) {
		if li.ConsumerID == consumerID {
			return li, nil
		}
	}
	return eventstream.Listener{}, fmt.Errorf("work.Listeners has no listener %s", consumerID)
}

// handleWork gives the payload to the work listener consumerID; a listener
// with a selector must select it (selected), as the recordings name what it
// acts on. Over an empty database the handlers find nothing to change.
func (l *listenerDeps) handleWork(consumerID, name string, selected bool) func(context.Context, []byte) error {
	return func(ctx context.Context, payload []byte) error {
		li, err := l.workListener(consumerID)
		if err != nil {
			return err
		}
		f := frame(name, "", payload)
		if li.Selects != nil && li.Selects(f) != selected {
			return fmt.Errorf("%s selects the %s it reads: %v, want %v", consumerID, name, !selected, selected)
		}
		return li.Handle(ctx, nil, f)
	}
}

// workListenerPacts are the wrapper endings, the wrapper configuration, the
// outside needs, the ended agents, the returned branches and the finished agents: AgentRemoved and AgentActivityChanged of qits-workspaces, BranchDeliveryChanged and ReleaseRequestStateChanged of
// qits-release, SCMPublishCommit and RepositoryRenamed of the githost. No
// technical id of qits-release's is in them (qits-4928).
func workListenerPacts(t *testing.T, l *listenerDeps) []contracts.ConsumerPact {
	release := contracts.MustReadGoldenMasters(t, releasegoldenmasters.FS, "qits-release-service")
	githost := contracts.MustReadGoldenMasters(t, githostgoldenmasters.FS, "qits-githost-goservice")
	agents := contracts.MustReadGoldenMasters(t, workspacesgoldenmasters.FS, "qits-workspaces-goservice")
	return []contracts.ConsumerPact{
		// The items of a discarded agent: the reason is bound by value.
		agents.EventPact(t, "qits-projects-goservice",
			contracts.GoldenEvent{Event: "AgentRemoved", State: "an agent waiting for a workspace slot", OperationID: "discardAgent",
				Listener: work.EndedAgentsConsumer, Consumes: []string{"agentId", "reason", "discardedBy"}, Exact: []string{"reason"},
				Handle: l.handleWork(work.EndedAgentsConsumer, "AgentRemoved", true)},
			// The agent of an item that is not busy any more: the activity is bound by value.
			contracts.GoldenEvent{Event: "AgentActivityChanged", Scenario: "agent-idle", Listener: work.FinishedAgentsConsumer,
				Consumes: []string{"activity", "workQualifiedId"}, Exact: []string{"activity"},
				Handle: l.handleWork(work.FinishedAgentsConsumer, "AgentActivityChanged", true)}),
		release.EventPact(t, "qits-projects-goservice",
			// The wrapper endings select a LIVE ticket branch: the second
			// BranchDeliveryChanged of the release.
			contracts.GoldenEvent{Event: "BranchDeliveryChanged", Scenario: "release", Occurrence: 2, Listener: work.WrapperEndingsConsumer,
				Consumes: []string{"branch", "step"}, Exact: []string{"step"},
				Handle: l.handleWork(work.WrapperEndingsConsumer, "BranchDeliveryChanged", true)},
			// The needs read a branch by its repository's name and project, a
			// request by its qualified id.
			contracts.GoldenEvent{Event: "BranchDeliveryChanged", Scenario: "release", Occurrence: 2, Listener: work.NeedsConsumer,
				Consumes: []string{"projectSlug", "repository", "branch"},
				Handle:   l.handleWork(work.NeedsConsumer, "BranchDeliveryChanged", true)},
			contracts.GoldenEvent{Event: "ReleaseRequestStateChanged", Scenario: "release", Occurrence: 2, Listener: work.NeedsConsumer,
				Consumes: []string{"releaseRequestQualifiedId"},
				Handle:   l.handleWork(work.NeedsConsumer, "ReleaseRequestStateChanged", true)},
		),
		// The wrapper's first commit: projectId is the project's id there, as
		// the listener allows beside its slug.
		githost.EventPact(t, "qits-projects-goservice",
			contracts.GoldenEvent{Event: "SCMPublishCommit", State: "a new project", OperationID: "createProjectWrapperRepository",
				Listener: projects.ConfigConsumer, Consumes: []string{"projectId", "repoName", "branch"},
				Handle: l.handleWork(projects.ConfigConsumer, "SCMPublishCommit", true)},
			// The returned branches: a push of main is what is recorded, which that
			// listener passes over by its branch.
			contracts.GoldenEvent{Event: "SCMPublishCommit", State: "a repository with a branch to fold", OperationID: "mergeBranches",
				Listener: work.ReturnedBranchesConsumer, Consumes: []string{"repoId", "branch", "sha", "receivedAt"},
				Handle: l.handleWork(work.ReturnedBranchesConsumer, "SCMPublishCommit", false)},
			contracts.GoldenEvent{Event: "RepositoryRenamed", State: "a project with a wrapper repository", OperationID: "renameProjectRepository",
				Listener: work.NeedRenamesConsumer, Consumes: []string{"projectId", "oldName", "newName", "renamedAt"},
				Handle: l.handleWork(work.NeedRenamesConsumer, "RepositoryRenamed", true)},
		),
	}
}

// deskEvent is one name the desk triggers' listener reads, from one recording.
type deskEvent struct {
	name                         string
	scenario, state, operationID string
	occurrence                   int
	consumes, exact, anyLength   []string
	// publisher is the frame's: qits-workspaces' events are read only from it.
	publisher string
	// triggers are the ids of the sources that find a trigger in it, one per
	// trigger in the sources' order, the projects it names known; nil for none.
	triggers []string
	// unread is set for AgentActivityChanged, which no source reads.
	unread bool
}

// workspacesPublisher is the publisher the desk reads qits-workspaces' events from.
const workspacesPublisher = "qits-workspaces-goservice"

// handleDesk gives the payload to every source of the desk triggers that reads
// e.name (Source.Qualify), after the projects the payload names are made
// known, and holds their triggers to e.triggers. AgentActivityChanged is read
// by no source but by the listener itself (an idle desk wakes it), so it goes to OnFrame.
func (l *listenerDeps) handleDesk(e deskEvent) func(context.Context, []byte) error {
	return func(ctx context.Context, payload []byte) error {
		d := l.deps()
		s := desktriggers.New(d)
		f := frame(e.name, e.publisher, payload)
		if e.unread {
			return s.OnFrame(ctx, f)
		}
		q := store.New(d.DB)
		if err := knowProjects(ctx, q, payload); err != nil {
			return err
		}
		read, found := 0, []string(nil)
		for _, src := range s.Sources {
			if !slices.Contains(src.Names(), e.name) {
				continue
			}
			read++
			got, err := src.Qualify(ctx, q, e.name, f)
			if err != nil {
				return fmt.Errorf("the desk trigger source %s: %w", src.ID(), err)
			}
			for range got {
				found = append(found, src.ID())
			}
		}
		if read == 0 {
			return fmt.Errorf("no desk trigger source reads %s", e.name)
		}
		if !slices.Equal(found, e.triggers) {
			return fmt.Errorf("the desk trigger sources that find a trigger in %s are %v, want %v", e.name, found, e.triggers)
		}
		return nil
	}
}

// knowProjects stores the projects the payload names (projectId, projectSlug,
// entities[].projectId) that are not stored yet: by its id when the name is a
// UUID, else by its slug.
func knowProjects(ctx context.Context, q *store.Queries, payload []byte) error {
	var named struct {
		ProjectID, ProjectSlug string
		Entities               []struct{ ProjectID string }
	}
	if err := json.Unmarshal(payload, &named); err != nil {
		return err
	}
	names := []string{named.ProjectID, named.ProjectSlug}
	for _, e := range named.Entities {
		names = append(names, e.ProjectID)
	}
	for _, n := range names {
		if n == "" {
			continue
		}
		if _, err := resolve.Project(ctx, q, n); err == nil {
			continue
		}
		p := store.InsertProjectParams{ID: ids.New().String(), Name: n, Slug: n}
		if _, err := ids.Parse(n); err == nil {
			p.ID, p.Slug, p.Name = n, "p-"+n[len(n)-12:], "p-"+n[len(n)-12:]
		}
		if err := q.InsertProject(ctx, p); err != nil {
			return fmt.Errorf("storing the project %s: %w", n, err)
		}
	}
	return nil
}

// deskPacts are the names the desk triggers' listener reads (desktriggers'
// Listener, ConsumerID): per provider, per name, the recording whose payload
// carries what the sources read. NodeDirectConnectionSuggested is
// nodesEventPact's.
func deskPacts(t *testing.T, l *listenerDeps) []contracts.ConsumerPact {
	byProvider := []struct {
		gm     *contracts.GoldenMasters
		events []deskEvent
	}{
		{contracts.MustReadGoldenMasters(t, workspacesgoldenmasters.FS, "qits-workspaces-goservice"), []deskEvent{
			// The desk's own turn ended: no work item.
			{name: "AgentActivityChanged", scenario: "desk-idle", consumes: []string{"waitingSince"}, unread: true},
			{name: "AgentActivityChanged", scenario: "agent-idle", consumes: []string{"workQualifiedId", "workId", "waitingSince"}, unread: true},
			{name: "DeskWaitClosed", scenario: "desk-wait-matched", publisher: workspacesPublisher, triggers: []string{"wait"}, exact: []string{"subjectKind"},
				consumes: []string{"waitId", "projectSlug", "projectId", "label", "state", "eventName", "turn", "closedAt", "matchedEventId",
					"subjectKind", "subjectRef", "subjectQualifiedId"}},
			// occurredAt is not in the payload: the frame's time stands in.
			{name: "AgentWaitClosed", scenario: "agent-wait-broken", triggers: []string{"wait-broken"}, exact: []string{"state"},
				consumes: []string{"agentId", "workQualifiedId", "workId", "projectSlug", "projectId", "waitId", "state", "label", "reason"}},
			// code is bound by value: the source acts on DIALOG_OPEN alone.
			{name: "AgentAttentionChanged", scenario: "agent-dialog-open", triggers: []string{"dialog-open"}, exact: []string{"code"},
				consumes: []string{"agentId", "workQualifiedId", "workId", "projectSlug", "projectId", "code", "since"}},
			// The desk holds no work item: its line has its name.
			{name: "AgentAttentionChanged", scenario: "desk-dialog-open", triggers: []string{"dialog-open"}, exact: []string{"code"},
				consumes: []string{"agentId", "agentName", "projectSlug", "projectId", "code", "since"}},
			// A live worker asked the platform desk for more memory for one item (qits-5869).
			{name: "WorkerMemoryRequested", state: "a worker with a memory request", operationID: "requestWorkerMemory",
				triggers: []string{"worker-memory-requested"},
				consumes: []string{"requestId", "agentId", "workerName", "itemQualifiedId", "itemEntityId", "askedMb", "requestedMb",
					"initialMemoryMb", "cappedToInitial", "reason", "currentMemoryMb", "usedMemoryMb", "node", "nodeFreeMemoryMb"}},
		}},
		{contracts.MustReadGoldenMasters(t, releasegoldenmasters.FS, "qits-release-service"), []deskEvent{
			// mentions is bound by value: the source acts on "desk" in it.
			{name: "ReleaseRequestThreadCommented", state: "a release request with a review thread on a line its branch changed",
				operationID: "addReleaseRequestThreadComment", triggers: []string{"review-mentioned"}, exact: []string{"mentions"},
				consumes: []string{"projectSlug", "releaseRequestQualifiedId", "threadId", "commentId", "edited", "author", "mentions"}},
			// admits is bound by value: the source acts on "desk" in it. projectId
			// is the project's slug there, and the event has no projectSlug.
			{name: "ApprovalRequirementChanged", scenario: "approval-required", triggers: []string{"approval-needed"},
				exact:    []string{"state", "admits"},
				consumes: []string{"releaseRequestQualifiedId", "projectId", "mergedSha", "requirementId", "reason", "admits", "state", "changedAt"}},
			{name: "ReleaseRequestStateChanged", scenario: "fold-conflicts", triggers: []string{"request-failed"}, exact: []string{"state"},
				consumes: []string{"releaseRequestQualifiedId", "projectSlug", "state", "changedAt", "mergedSha", "detail", "branches"}},
			{name: "ReleaseRequestStalled", scenario: "stall", triggers: []string{"request-stalled"},
				consumes: []string{"releaseRequestQualifiedId", "projectSlug", "state", "mergedSha", "detail", "since", "stalledAt"}},
		}},
		{contracts.MustReadGoldenMasters(t, systemgoldenmasters.FS, "qits-system-goservice"), []deskEvent{
			{name: "TargetOomKilled", scenario: "lease-oom-killed", triggers: []string{"target-oom-killed"}, anyLength: []string{"projectIds", "leaseIds"},
				consumes: []string{"targetId", "targetName", "nodeOomKills", "kernelOomKills", "delta", "projectIds", "leaseIds", "occurredAt"}},
			// The desk's project is not known here: a change of a target tells
			// nobody.
			{name: "TargetConnectionChanged", scenario: "runner-upgrading",
				consumes: []string{"targetId", "targetName", "connected", "connectionState", "upgradingTo", "runnerVersion", "occurredAt"}},
			{name: "TargetMaintenanceStarted", scenario: "maintenance-started",
				consumes: []string{"targetId", "targetName", "kind", "reason", "until", "startedBy", "leases", "occurredAt"}},
			{name: "TargetMaintenanceEnded", scenario: "maintenance-cleared",
				consumes: []string{"targetId", "targetName", "endedBy", "occurredAt"}},
		}},
		// The same of a node (nodes-144). Nobody is told here either.
		{nodesControl(t), []deskEvent{
			{name: desktriggers.NameNodeLost, scenario: "node-lost", consumes: []string{"nodeId", "nodeName", "lastContactAt", "maintenance"}},
			{name: desktriggers.NameNodeBack, scenario: "node-back", consumes: []string{"nodeId", "nodeName", "backAt", "maintenance"}},
			{name: desktriggers.NameNodeMaintenanceStarted, state: "nodes, asked by an admin", operationID: "putNodeMaintenance",
				consumes: []string{"nodeId", "nodeName", "until", "reason", "containers", "startedBy"}},
			{name: desktriggers.NameNodeMaintenanceEnded, state: "a node in maintenance, asked by an admin", operationID: "endNodeMaintenance",
				consumes: []string{"nodeId", "nodeName", "endedBy"}},
			// Its time ran out: nobody ended it.
			{name: desktriggers.NameNodeMaintenanceEnded, scenario: "maintenance-over", consumes: []string{"nodeId", "nodeName"}},
			{name: desktriggers.NameNodeContainerOomKilled, scenario: "container-oom-killed",
				consumes: []string{"nodeId", "nodeName", "containerId", "reference", "consumer", "memoryMb", "runs", "killedAt"}},
		}},
		{contracts.MustReadGoldenMasters(t, observabilitygoldenmasters.FS, "qits-observability-goservice"), []deskEvent{
			{name: "ErrorIssueOpened", scenario: "error-log-flushed", triggers: []string{"error-opened"},
				consumes: []string{"fingerprint", "serviceName", "serviceVersion", "exceptionType", "location", "message", "occurredAt"}},
		}},
		// This service's own events, from its own golden masters as they stand
		// in the repository: the pact is with itself, verified by its own
		// TestConsumerPacts.
		{contracts.MustReadGoldenMasters(t, os.DirFS(contracts.RepositoryRoot(".")), "qits-projects-goservice"), []deskEvent{
			{name: "EntityTransitioned", state: "a verifying ticket", operationID: "setWorkStatus", triggers: []string{"work-verified"},
				consumes: entityTransitioned},
			// changedByName is in the payload only when the mover has a name.
			{name: "EntityTransitioned", state: "an implementing ticket an agent holds and another needs", operationID: "setWorkStatus",
				consumes: append(slices.Clone(entityTransitioned), "entities[].changedByName")},
			// mentions is bound by value, as in the review thread's comment.
			{name: "EntityCommented", state: "an implementing ticket an agent holds and another needs", operationID: "addWorkComment",
				triggers: []string{"desk-mentioned"}, exact: []string{"mentions"},
				consumes: []string{"commentId", "entityId", "projectId", "archetype", "number", "title", "author", "authorName",
					"authorAgentOf", "changedBy", "mentions", "commentedAt"}},
		}},
	}
	var out []contracts.ConsumerPact
	for _, p := range byProvider {
		events := make([]contracts.GoldenEvent, len(p.events))
		for i, e := range p.events {
			events[i] = contracts.GoldenEvent{Event: e.name, Scenario: e.scenario, State: e.state, OperationID: e.operationID,
				Occurrence: e.occurrence, Listener: desktriggers.ConsumerID, Consumes: e.consumes, Exact: e.exact, AnyLength: e.anyLength,
				Handle: l.handleDesk(e)}
		}
		out = append(out, p.gm.EventPact(t, "qits-projects-goservice", events...))
	}
	return out
}

// entityTransitioned is what the work-verified and issue-answered sources read
// of an EntityTransitioned.
var entityTransitioned = []string{"entities[].entityId", "entities[].projectId", "entities[].archetype", "entities[].title",
	"entities[].status", "entities[].statusBefore", "entities[].changedBy", "entities[].number", "transitionedAt"}

// listenerPacts are the message pacts of the listeners but the certificate
// one (certificateEventsPact) and NodeDirectConnectionSuggested's
// (nodesEventPact).
func listenerPacts(t *testing.T) []contracts.ConsumerPact {
	l := &listenerDeps{t: t}
	return append(workListenerPacts(t, l), deskPacts(t, l)...)
}
