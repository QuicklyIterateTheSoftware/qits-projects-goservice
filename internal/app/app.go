// Package app holds what every handler of the service shares. main builds
// one Deps; the tests build theirs.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/deployments"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemtargets"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// Mux is what the routes register on. *http.ServeMux is one; so is the
// recorder the OpenAPI check (contracts.CheckOpenAPI) registers them on.
type Mux interface {
	Handle(pattern string, handler http.Handler)
	HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request))
}

// Guard checks the caller's bearer and roles. *auth.Validator of
// qits-integrations-golib is one: 401 without a valid bearer, 403 with the
// wrong roles, 503 when the idp cannot be reached, and qits:system always
// admitted.
type Guard interface {
	Middleware(roles ...string) func(http.Handler) http.Handler
}

// Bus publishes events. *eventstream.Bus is one.
type Bus interface {
	Publish(ctx context.Context, e eventstream.Event) (string, error)
}

// Deps is everything a handler may use.
type Deps struct {
	Config config.Config
	DB     *db.Pool
	Auth   Guard
	Bus    Bus
	Log    *slog.Logger
	// Events publishes this service's events. Built from Bus when nil.
	Events *events.Publisher
	// Githost reads repository rows and files from the githost.
	Githost Githost
	// Repositories creates and removes repositories. The githost does that
	// part since epic qits-3368; until qits-3396 calls it, a stub stands in.
	Repositories Repositories
	// Registrar re-asserts a project's dns record; nil when none is wired.
	Registrar DomainRegistrar
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Hints tells browsers watching a project what to read again.
	Hints *hints.Hub
	// Dispatch puts agents on work items and hands them their phases'
	// turns. nil is none: a dispatch press answers 503 and a phase advance
	// tells no agent.
	Dispatch Dispatcher
	// Capacity reads the targets' workspace capacity (qits-workspaces, which
	// counts qits-system's leases and the nodes' memory, qits-5341); nil is
	// unknown.
	Capacity systemleases.CapacityReader
	// Suggestions reads the state of each direct connection that the nodes
	// control service suggests, by its id; nil is unknown, and the desk is
	// told of each.
	Suggestions interface {
		SuggestionStates(ctx context.Context) (map[string]string, error)
	}
	// Releases is what the phase advance asks the release requests, which
	// qits-release owns (epic qits-3367); nil is NoReleases, which knows
	// nothing.
	Releases ReleaseRequests
	// Deployments reads the deployments that wait for a start; nil is
	// NoDeployments, which cannot say.
	Deployments Deployments
	// Targets reads qits-system's targets; nil is NoTargets, which cannot
	// say.
	Targets Targets
	// Workspaces asks qits-workspaces about agents and tells them what
	// changed; nil is NoWorkspaces, which knows no agent and tells nobody.
	Workspaces Workspaces
	// Workers are the platform's workers at qits-workspaces (qits-5422); nil
	// is none.
	Workers interface {
		// Workers are the workers, with the ended ones when ended.
		Workers(ctx context.Context, ended bool) (workspaces.WorkerList, error)
		// CreateWorker makes one; the same key answers the same worker.
		// What is refused is a *workspaces.WorkerRefused.
		CreateWorker(ctx context.Context, prompt, requestKey string, perWorkspace int, harness string) (workspaces.Worker, error)
		// EndWorker asks a worker to finish and go, or with force ends it at once.
		EndWorker(ctx context.Context, id, reason string, force bool) (workspaces.Worker, error)
		// UsedTokens is how many tokens the agent used so far. It rises within a
		// turn too.
		UsedTokens(ctx context.Context, id string) (int64, error)
		// Quotas is how much of the harnesses' usage limits is used.
		Quotas(ctx context.Context) (workspaces.Quotas, error)
	}
	// Assignees finds the users and the agents a work item can be assigned
	// to; nil finds nobody and says so: every new assignee is a 503.
	Assignees *assignees.Directory
	// NamedAgents tells which named agent a token subject is; nil is
	// NoNamedAgents, which knows none. desk.Attach sets it.
	NamedAgents NamedAgents
	// Desk is the platform's front desk, as other parts of the service
	// tell and ask them; nil is NoDesk. desk.Attach sets it.
	Desk Desk
	// Figures reads the sketches and designs of a refinement room, for an
	// epic's dossier to inline; nil is NoFigures, which knows no room.
	// refinement.Attach sets it.
	Figures Figures
	// Refinements discards the refinement room of a work item that closes
	// or is deleted; nil is NoRooms, which knows none. refinement.Attach
	// sets it.
	Refinements Rooms
	// RoomHints tells browsers watching a refinement room what to read
	// again, keyed by the room's id.
	RoomHints *hints.Hub

	once  sync.Once
	names repositoryNames

	needsOnce   sync.Once
	needs       chan struct{}
	needsUnread atomic.Bool

	verified verifiedChecks
}

// Publisher is d.Events, built on first use when not set.
func (d *Deps) Publisher() *events.Publisher {
	d.once.Do(func() {
		if d.Events == nil {
			d.Events = &events.Publisher{Bus: d.Bus, Log: d.Log}
		}
	})
	return d.Events
}

// ReleasesOf are d.Releases, NoReleases when unset.
func (d *Deps) ReleasesOf() ReleaseRequests {
	if d.Releases == nil {
		return NoReleases{}
	}
	return d.Releases
}

// Agents are d.Workspaces, NoWorkspaces when unset.
func (d *Deps) Agents() Workspaces {
	if d.Workspaces == nil {
		return NoWorkspaces{}
	}
	return d.Workspaces
}

// Deployments is what this service asks qits-deployments. *deployments.Client
// is one.
type Deployments interface {
	// HeldDeployments are the deployments of every project that wait for
	// somebody to start them.
	HeldDeployments(ctx context.Context) ([]deployments.Held, error)
}

// NoDeployments cannot say which deployments are held.
type NoDeployments struct{}

// HeldDeployments is an error: nobody can say.
func (NoDeployments) HeldDeployments(context.Context) ([]deployments.Held, error) {
	return nil, errors.New("qits-deployments is not configured")
}

// DeploymentsOf are d.Deployments, NoDeployments when unset.
func (d *Deps) DeploymentsOf() Deployments {
	if d.Deployments == nil {
		return NoDeployments{}
	}
	return d.Deployments
}

// Targets is what this service asks qits-system. *systemtargets.Client is one.
type Targets interface {
	// Targets are all targets, with their maintenance.
	Targets(ctx context.Context) ([]systemtargets.Target, error)
}

// NoTargets knows no target, and says so.
type NoTargets struct{}

// Targets is an error: nobody can say.
func (NoTargets) Targets(context.Context) ([]systemtargets.Target, error) {
	return nil, errors.New("qits-system is not configured")
}

// TargetsOf are d.Targets, NoTargets when unset.
func (d *Deps) TargetsOf() Targets {
	if d.Targets == nil {
		return NoTargets{}
	}
	return d.Targets
}

// Workspaces is what this service asks and tells qits-workspaces.
// *workspaces.Client is one. No method but ReadAgents, AgentBranches, LiveAgents,
// DeskWaits and AdhocAgent fails:
// each logs what goes wrong and answers empty.
type Workspaces interface {
	// AgentsFor are the agents of the work items, removed ones too.
	AgentsFor(ctx context.Context, items []workspaces.Item) []workspaces.Agent
	// ReadAgents is AgentsFor for a caller that must tell no agent from an
	// answer it did not get.
	ReadAgents(ctx context.Context, items []workspaces.Item) ([]workspaces.Agent, error)
	// AgentBranches are the names of the branches that the ACTIVE agents of
	// every project stand on, or pushed after since.
	AgentBranches(ctx context.Context, since time.Time) (map[string]bool, error)
	// LiveAgents are the ACTIVE agents of the project with this slug, of every
	// kind, or of all projects for "", with what says whether they have a turn.
	LiveAgents(ctx context.Context, projectSlug string) ([]workspaces.LiveAgent, error)
	// DeskWaits are the open waits of the desk of the project with this slug.
	DeskWaits(ctx context.Context, project string) ([]workspaces.DeskWait, error)
	// WorkOf is the work item an agent works on, by its qualified id or its
	// technical one; "" when not known.
	WorkOf(ctx context.Context, agentID string) string
	// AdhocAgent is the active ad-hoc agent of that id; nil when it is none.
	AdhocAgent(ctx context.Context, agentID string) (*workspaces.AdhocAgent, error)
	// Deliver hands the agent of a work item one turn.
	Deliver(ctx context.Context, item workspaces.Item, text string)
	// EntityChanged tells the agent of a work item its new state.
	EntityChanged(ctx context.Context, s workspaces.Signal)
}

// NamedAgents resolves a token subject to a named agent of a project, or
// its front desk (Java NamedAgentCaller).
type NamedAgents interface {
	// Resolve is the name the subject goes by in the project; ok is false
	// when it is none of the project's agents. A projectID of "" looks among
	// the agents of every project.
	Resolve(ctx context.Context, projectID, subject string) (name string, ok bool)
}

// Figure is a refinement room's sketch or design, as an epic's dossier
// copies it.
type Figure struct {
	ID       string
	MimeType string
	Label    string
	Bytes    []byte
}

// Figures reads the figure sourceID of the epic's refinement room: kind is
// IMAGE (a sketch) or DESIGN (Java DossierFigures). An epic without a room,
// or a room without the figure, is a 404 HTTPError.
type Figures interface {
	Figure(ctx context.Context, epicID, sourceID, kind string) (Figure, error)
}

// NoFigures knows no refinement room.
type NoFigures struct{}

// Figure answers the Java 404 for an epic without a room.
func (NoFigures) Figure(_ context.Context, epicID, _, _ string) (Figure, error) {
	return Figure{}, Errorf(http.StatusNotFound, "No refinement is open for epic %s", epicID)
}

// Sources are d.Figures, NoFigures when unset.
func (d *Deps) Sources() Figures {
	if d.Figures == nil {
		return NoFigures{}
	}
	return d.Figures
}

// Rooms are the refinement rooms as the work APIs need them (Java
// EntityResolutions): the room of an item that closes or is deleted goes
// first. DiscardOf never fails: it logs what goes wrong.
type Rooms interface {
	DiscardOf(ctx context.Context, entityID string)
}

// NoRooms knows no room.
type NoRooms struct{}

// DiscardOf does nothing.
func (NoRooms) DiscardOf(context.Context, string) {}

// RoomsOf are d.Refinements, NoRooms when unset.
func (d *Deps) RoomsOf() Rooms {
	if d.Refinements == nil {
		return NoRooms{}
	}
	return d.Refinements
}

// NoNamedAgents knows no named agent.
type NoNamedAgents struct{}

// Resolve answers none.
func (NoNamedAgents) Resolve(context.Context, string, string) (string, bool) { return "", false }

// Named are d.NamedAgents, NoNamedAgents when unset.
func (d *Deps) Named() NamedAgents {
	if d.NamedAgents == nil {
		return NoNamedAgents{}
	}
	return d.NamedAgents
}

// Desk is what the rest of the service tells and asks the platform's one front
// desk, which runs the UI builder and the rooms of all projects too (qits-5404).
type Desk interface {
	// RoomAgent is the agent at qits-workspaces that runs the refinement
	// session of the item with this qualified id; nil when none does.
	RoomAgent(ctx context.Context, projectID, qualifiedID string) *string
	// RoomAgents is RoomAgent of many items at once, of any project, by the qualified ids it is given.
	RoomAgents(ctx context.Context, qualifiedIDs []string) map[string]string
	// RoomsChanged: a refinement room of the project opened, went, or its
	// session became wanted or not.
	RoomsChanged(ctx context.Context, projectID string)
	// ProjectChanged: the project's desk lifecycle or delivery moved.
	ProjectChanged(ctx context.Context, projectID string)
	// ProjectDeleting: the project is about to go; its rooms go with it.
	ProjectDeleting(ctx context.Context, projectID string)
}

// NoDesk has no desk and does nothing.
type NoDesk struct{}

// RoomAgent finds none.
func (NoDesk) RoomAgent(context.Context, string, string) *string { return nil }

// RoomAgents finds none.
func (NoDesk) RoomAgents(context.Context, []string) map[string]string { return nil }

// RoomsChanged does nothing.
func (NoDesk) RoomsChanged(context.Context, string) {}

// ProjectChanged does nothing.
func (NoDesk) ProjectChanged(context.Context, string) {}

// ProjectDeleting does nothing.
func (NoDesk) ProjectDeleting(context.Context, string) {}

// Desks is d.Desk, NoDesk when unset.
func (d *Deps) Desks() Desk {
	if d.Desk == nil {
		return NoDesk{}
	}
	return d.Desk
}

// NoWorkspaces knows no agent and tells nobody.
type NoWorkspaces struct{}

// AgentsFor answers none.
func (NoWorkspaces) AgentsFor(context.Context, []workspaces.Item) []workspaces.Agent { return nil }

// ReadAgents answers none.
func (NoWorkspaces) ReadAgents(context.Context, []workspaces.Item) ([]workspaces.Agent, error) {
	return nil, nil
}

// AgentBranches is an error: nobody can say.
func (NoWorkspaces) AgentBranches(context.Context, time.Time) (map[string]bool, error) {
	return nil, errors.New("qits-workspaces is not configured")
}

// LiveAgents is an error: nobody can say.
func (NoWorkspaces) LiveAgents(context.Context, string) ([]workspaces.LiveAgent, error) {
	return nil, errors.New("qits-workspaces is not configured")
}

// DeskWaits is an error: nobody can say.
func (NoWorkspaces) DeskWaits(context.Context, string) ([]workspaces.DeskWait, error) {
	return nil, errors.New("qits-workspaces is not configured")
}

// WorkOf answers none.
func (NoWorkspaces) WorkOf(context.Context, string) string { return "" }

// AdhocAgent is an error: nobody can say.
func (NoWorkspaces) AdhocAgent(context.Context, string) (*workspaces.AdhocAgent, error) {
	return nil, errors.New("qits-workspaces is not configured")
}

// Deliver does nothing.
func (NoWorkspaces) Deliver(context.Context, workspaces.Item, string) {}

// EntityChanged does nothing.
func (NoWorkspaces) EntityChanged(context.Context, workspaces.Signal) {}

// Dispatcher is qits-workspaces' dispatch: it puts an agent on a work item
// and hands an agent its turn. *workspaces.Client is one.
type Dispatcher interface {
	// Dispatch makes or adopts the item's agent on wrapperBranch of the
	// wrapper repository; a failed exchange is a *workspaces.DispatchError.
	Dispatch(ctx context.Context, wrapper workspaces.Wrapper, wrapperBranch string, s workspaces.Subject, instruction string) (workspaces.Dispatched, error)
	// Turn hands the item's agent one turn and says what became of it. It
	// never fails.
	Turn(ctx context.Context, item workspaces.Item, text string) workspaces.Turn
}

// ErrUnknown is a release request read that has no answer: no release
// requests service is connected, or it could not be asked.
var ErrUnknown = errors.New("the release requests are not known")

// Released is what the release requests answer about a VERIFIED item.
type Released struct {
	// Sentence is said on the item's thread; "" says nothing.
	Sentence string
	// Held is why branches of the item are not on their way, a sentence per
	// branch and kind of reason. It names no detail that differs from one
	// attempt to the next, so the thread hears each once (qits-4666).
	Held []string
	// Failed: a sentence of Held is a failure, so asking again may help.
	Failed bool
	// Cause is what the failures were, for the log.
	Cause error
	// NothingToRelease: every branch of the item is released, or is known not
	// to need it, so a ticket is DONE now.
	NothingToRelease bool
	// Waiting: a branch is not asked for because the item is held (VerifiedItem.Wait).
	Waiting bool
	// Taken are the branches that a request carries now or that are released.
	Taken []ItemBranch
	// Heads are the commits of VerifiedItem.Branches, as they were read.
	Heads map[ItemBranch]string
	// Reopened are the withdrawn requests, by qualified id, that this move to
	// VERIFIED may ask for anew: VerifiedItem.Reopen of the passes after it.
	Reopened map[ItemBranch]string
	// Withdrawn are those of Held that a withdrawn request is the reason of, or
	// one that ended without the branch: somebody has to act.
	Withdrawn []string
}

// ItemBranch is a branch of a work item, in the repository with this id.
type ItemBranch struct {
	RepositoryID, Branch string
}

// VerifiedItem is a work item that reached VERIFIED, and what its agents
// pushed, in one project: an item with branches in several is asked for once
// in each (qits-5428).
type VerifiedItem struct {
	ItemID, QualifiedID, Archetype, ProjectID string
	// WrapperRepositoryID and WrapperBranch are the item's wrapper branch.
	WrapperRepositoryID, WrapperBranch string
	// Branches are the branches its agents pushed in its scope: the
	// wrapper branch or <wrapper branch>-*, in a repository of ProjectID.
	// The ones the githost lists in that scope are qits-release's to add.
	Branches []ItemBranch
	// OutOfScope are the branches its agents pushed outside that scope:
	// not released, only named on the thread.
	OutOfScope []string
	// GivenUp are the branches somebody gave up (qits-5025). One of them that
	// is gone needs no release; one that is there again is like any other.
	GivenUp []ItemBranch
	// ProjectSlug and Repositories are the project's slug and all its
	// repositories, their names by id, as the githost has them: "" for one
	// without a name.
	ProjectSlug  string
	Repositories map[string]string
	// InProject is the slug of ProjectID when that is not the item's own
	// project: the sentences name it then. "" is the item's own.
	InProject string
	// Elsewhere: the item has, or may have, branches in other projects, which
	// are asked for apart. So nothing left here is not nothing left of it.
	Elsewhere bool
	// Listed are branches of the item that the delivery ledger names in the
	// project. They are only looked at, unless they are in Branches too.
	Listed []ItemBranch
	// Late are branches of the item that were not there when it was moved to
	// VERIFIED, or whose release was asked for since. They are only looked at.
	Late []ItemBranch
	// FirstTime are those of Branches that this move is the first one for: a
	// request that somebody else than Requester withdrew stays so. A later move asks anew.
	FirstTime []ItemBranch
	// Reopen is Released.Reopened of the move.
	Reopen map[ItemBranch]string
	// Commits are where Branches and Late were when the item was moved to VERIFIED,
	// as far as that was read. One of Branches that is elsewhere now is like Late.
	Commits map[ItemBranch]string
	// Fixed: Branches are all that may be asked for, the wrapper branch too.
	Fixed bool
	// Wait: nothing is asked for now, as the item is held.
	Wait bool
	// Requester asks for the releases: who moved the item.
	Requester string
	// ReadOnly: nothing is asked for, the branches are only read.
	ReadOnly bool
	// Again: nobody moved the item now, the periodic pass asks. A request
	// that was withdrawn is not opened again then.
	Again bool
}

// BranchOfItem tells whether branch belongs, by its name, to the work item
// with this wrapper branch: it is that branch, or <wrapper branch>-<at least
// one character>. ticket/x-54 has ticket/x-54-pact, never ticket/x-540.
func BranchOfItem(wrapperBranch, branch string) bool {
	suffix, ok := strings.CutPrefix(branch, wrapperBranch)
	return ok && wrapperBranch != "" && (suffix == "" || len(suffix) > 1 && suffix[0] == '-')
}

// externalPrefix begins the branches that a person or an ad-hoc agent works on.
const externalPrefix = "external/"

// ExternalBranch is to the branches of others for the item with this qualified
// id what the wrapper branch is to its own: external/x-54, external/x-54-pact.
func ExternalBranch(qualifiedID string) string { return externalPrefix + qualifiedID }

// IsExternal tells whether branch is one the platform never releases by itself.
func IsExternal(branch string) bool { return strings.HasPrefix(branch, externalPrefix) }

// ListedBranch is a row of qits-release's delivery ledger: a branch of a work
// item in a repository of any project, and where it stands.
type ListedBranch struct {
	// ProjectSlug and Repository, a name or the id of a repository without one,
	// say in which repository it is.
	ProjectSlug, Repository, Branch string
	// ProjectID and RepositoryID are this platform's ids of the two. The ledger's
	// rows have none, but for the ProjectID of one without a slug: internal/work
	// looks them up.
	ProjectID, RepositoryID string
	Row                     WrapperRow
	// ChangedAt is when the ledger wrote the row; Commit is the branch's, when the
	// git host was asked. The other one is not known.
	ChangedAt time.Time
	Commit    string
}

// WrapperEnding is how the wrapper release request carrying a ticket's
// branch ended (Java WrapperBranchEndings.Ended).
type WrapperEnding struct {
	// Ending is FINALIZED, EMPTY, DELETED_MERGED or NO_BRANCH; "" when it
	// has not ended.
	Ending string
	// QualifiedID is the request's id; Version its release; DeletedSha the
	// deleted branch's head. Each "" when not known.
	QualifiedID, Version, DeletedSha string
}

// WrapperRow is the wrapper repository's delivery ledger row for a ticket's
// wrapper branch, as qits-release's branch deliveries answer it, and the
// request it names (Java TicketWrapperDone.Facts: held and request).
type WrapperRow struct {
	// Step is the row's step: PUSHED, JOINED, MOVED, FAILED, CONFLICTED,
	// WITHDRAWN, RELEASED or LIVE.
	Step string
	// QualifiedID is the request the row names; Version is the row's version
	// (RELEASED, LIVE). Each nil when the row has none.
	QualifiedID, Version *string
	// Request is the request QualifiedID names; nil when the row names none or
	// qits-release knows it no more.
	Request *WrapperRequest
}

// WrapperRequest is the release request a wrapper ledger row names.
type WrapperRequest struct {
	QualifiedID, State, ApprovalState string
	// WithdrawnEmpty is the request withdrawn as the empty wrapper: its fold
	// added nothing to main (Java ReleaseRequests.EMPTY_WRAPPER_WITHDRAWN).
	WithdrawnEmpty bool
}

// Ended is how the ledger alone says the wrapper delivery ended (Java
// TicketWrapperDone.endedOnTheLedger): the row LIVE is FINALIZED at its
// version; the row WITHDRAWN with its request withdrawn as the empty
// wrapper is EMPTY. ok is false for every other row.
func (r WrapperRow) Ended() (ending WrapperEnding, ok bool) {
	if r.QualifiedID == nil {
		return WrapperEnding{}, false
	}
	switch {
	case r.Step == "LIVE":
		return WrapperEnding{Ending: "FINALIZED", QualifiedID: r.qualifiedID(), Version: deref(r.Version)}, true
	case r.Step == "WITHDRAWN" && r.Request != nil && r.Request.State == "WITHDRAWN" && r.Request.WithdrawnEmpty:
		return WrapperEnding{Ending: "EMPTY", QualifiedID: r.qualifiedID()}, true
	}
	return WrapperEnding{}, false
}

// RowEnded is Java TicketWrapperDone.rowEnded: the row is WITHDRAWN, or
// names a request WITHDRAWN or OBSOLETE, so the branch reached no
// successor. Only the git host can still prove such an ending.
func (r WrapperRow) RowEnded() bool {
	if r.Step == "WITHDRAWN" {
		return true
	}
	return r.Request != nil && (r.Request.State == "WITHDRAWN" || r.Request.State == "OBSOLETE")
}

// qualifiedID is the request's qualified id, else the row's.
func (r WrapperRow) qualifiedID() string {
	if r.Request != nil && r.Request.QualifiedID != "" {
		return r.Request.QualifiedID
	}
	return deref(r.QualifiedID)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ReleaseRequests are the reads and asks the phase advance makes of the
// release requests (Java PhaseAdvance and TicketWrapperDone over the
// release tables). qits-release-service (epic qits-3367) is to answer them;
// until it is connected, NoReleases answers ErrUnknown to each.
type ReleaseRequests interface {
	// ReleaseVerified asks for the release of a VERIFIED item's branches,
	// the wrapper branch last (Java PhaseAdvance.releaseAgentBranches). A
	// branch a release request carries, or whose commit is released, is not
	// asked for again.
	ReleaseVerified(ctx context.Context, item VerifiedItem) (Released, error)
	// ItemBranches are the branches of the work item with this wrapper branch
	// (BranchOfItem), in every project, as the delivery ledger names them: each
	// one that was ever pushed, also when nobody asked for its release.
	ItemBranches(ctx context.Context, wrapperBranch string) ([]ListedBranch, error)
	// OpenCarrying is the qualified id of the open release request (any
	// state but FINALIZED) of repositoryID that names branch as a source;
	// "" for none.
	OpenCarrying(ctx context.Context, repositoryID, branch string) (string, error)
	// WrapperEnded is how the wrapper release request carrying the ticket's
	// wrapper branch ended (Java TicketWrapperDone.settled). qits-release is
	// asked by the ids and the wrapper's name, the githost by the project's slug
	// and that name.
	WrapperEnded(ctx context.Context, projectID, projectSlug, wrapperRepositoryID, branch string) (WrapperEnding, error)
	// WrapperRow is the wrapper repository's ledger row for branch and the
	// request it names; nil when there is no row. It moves nothing.
	WrapperRow(ctx context.Context, projectID, projectSlug, branch string) (*WrapperRow, error)
	// RequestState is the project's release request ref names (its id or
	// qualified id) as qits-release reads it now; nil when qits-release
	// knows it no more. The desk reads it to drop the lines that no longer
	// hold.
	RequestState(ctx context.Context, projectID, ref string) (*RequestState, error)
	// NeededRequest is the release request ref names (its id or qualified id),
	// of any project; nil when qits-release knows none. A work item can need it,
	// and a held deployment names it: its Hold says who holds it, and why.
	NeededRequest(ctx context.Context, ref string) (*NeededRequest, error)
	// NeededBranch is where a branch that a work item needs stands.
	NeededBranch(ctx context.Context, b NeededBranch) (BranchStanding, error)
	// OpenRequests are the open release requests of the project with this slug,
	// in every repository, in the order they run.
	OpenRequests(ctx context.Context, project string) ([]OpenRequest, error)
	// RequestComments are the comments of the review threads of the release
	// request ref names (its id or qualified id), of any project: thread by
	// thread, oldest first. A request that is not known is an error.
	RequestComments(ctx context.Context, ref string) ([]RequestComment, error)
}

// DeployHold is a release request's deploy, held until somebody starts it.
type DeployHold struct {
	// By is who holds it; ByAgentID that agent's id, "" when it is no agent or
	// not known.
	By, ByAgentID string
	// At is when it was held.
	At *time.Time
	// Reason is "" when none was given.
	Reason string
}

// OpenRequest is a release request that has not ended.
type OpenRequest struct {
	QualifiedID, State string
	// Repository is its repository's name.
	Repository string
	// Detail says more about the state; "" for nothing.
	Detail string
	// ApprovalState is "" when it needs no approval.
	ApprovalState string
	// Hold is nil when its deploy is not held.
	Hold *DeployHold
}

// RequestComment is a comment in a review thread of a release request.
type RequestComment struct {
	ThreadID string
	// Resolved: the thread is.
	Resolved bool
	ID       string
	// Author is the principal that wrote it; AuthorAgentID that agent's id, ""
	// when it is no agent or not known.
	Author, AuthorAgentID string
	// Body is its text; whom it mentions is only said there.
	Body      string
	CreatedAt time.Time
}

// NeededRequest is a release request that a work item needs, as it stands.
type NeededRequest struct {
	QualifiedID, State, Detail string
	// ProjectSlug is the slug of the request's project.
	ProjectSlug string
	// SupersededBy is the qualified id of the request that took the branches of
	// an OBSOLETE one over; "" for none.
	SupersededBy string
	// Branches are the branches the request carries, or carried.
	Branches []string
	// Hold is nil when its deploy is not held.
	Hold *DeployHold
}

// NeededBranch names a branch of a repository, which may be of another project
// than the work item that needs it. Repository is the name it has now.
type NeededBranch struct {
	ProjectID, ProjectSlug, Repository, Branch string
}

// BranchStanding is where a branch is on its way to production.
type BranchStanding struct {
	// Step is qits-release's delivery step (PUSHED to LIVE); "" while no
	// request carried the branch.
	Step string
	// Request is the qualified id of the request that carries it; "" for none.
	Request string
	// Dropped: it was deleted on the git host with nothing of it released.
	Dropped bool
}

// RequestState is where a release request stands now: its state, the fold
// it is on, and the approval requirements of that fold.
type RequestState struct {
	QualifiedID, State string
	// MergedSha is the fold's sha; "" before the first fold.
	MergedSha string
	// Requirements are the fold's approval requirements.
	Requirements []RequirementState
	// Hold is nil when its deploy is not held.
	Hold *DeployHold
}

// RequirementState is one approval requirement of a fold.
type RequirementState struct {
	ID        string
	Satisfied bool
}

// Requirement is the fold's requirement id; nil when the fold has none.
func (r RequestState) Requirement(id string) *RequirementState {
	for i := range r.Requirements {
		if r.Requirements[i].ID == id {
			return &r.Requirements[i]
		}
	}
	return nil
}

// NoReleases knows no release request: every read answers ErrUnknown.
type NoReleases struct{}

// ReleaseVerified answers ErrUnknown.
func (NoReleases) ReleaseVerified(context.Context, VerifiedItem) (Released, error) {
	return Released{}, ErrUnknown
}

// ItemBranches answers ErrUnknown.
func (NoReleases) ItemBranches(context.Context, string) ([]ListedBranch, error) {
	return nil, ErrUnknown
}

// OpenCarrying answers ErrUnknown.
func (NoReleases) OpenCarrying(context.Context, string, string) (string, error) {
	return "", ErrUnknown
}

// WrapperEnded answers ErrUnknown.
func (NoReleases) WrapperEnded(context.Context, string, string, string, string) (WrapperEnding, error) {
	return WrapperEnding{}, ErrUnknown
}

// WrapperRow answers ErrUnknown.
func (NoReleases) WrapperRow(context.Context, string, string, string) (*WrapperRow, error) {
	return nil, ErrUnknown
}

// RequestState answers ErrUnknown.
func (NoReleases) RequestState(context.Context, string, string) (*RequestState, error) {
	return nil, ErrUnknown
}

// NeededRequest answers ErrUnknown.
func (NoReleases) NeededRequest(context.Context, string) (*NeededRequest, error) {
	return nil, ErrUnknown
}

// NeededBranch answers ErrUnknown.
func (NoReleases) NeededBranch(context.Context, NeededBranch) (BranchStanding, error) {
	return BranchStanding{}, ErrUnknown
}

// OpenRequests answers ErrUnknown.
func (NoReleases) OpenRequests(context.Context, string) ([]OpenRequest, error) {
	return nil, ErrUnknown
}

// RequestComments answers ErrUnknown.
func (NoReleases) RequestComments(context.Context, string) ([]RequestComment, error) {
	return nil, ErrUnknown
}

// NeedsChanged has the loop that keeps the work items' needs (work.KeepNeeds)
// look again now: a date was stated, or a need could not be read (unread), so
// that it is asked for again soon. It never waits.
func (d *Deps) NeedsChanged(unread bool) {
	if unread {
		d.needsUnread.Store(true)
	}
	select {
	case d.needsWake() <- struct{}{}:
	default:
	}
}

// NeedsWake is told by NeedsChanged; unread says whether a need could not be
// read since the last call.
func (d *Deps) NeedsWake() (wake <-chan struct{}, unread func() bool) {
	return d.needsWake(), func() bool { return d.needsUnread.Swap(false) }
}

func (d *Deps) needsWake() chan struct{} {
	d.needsOnce.Do(func() { d.needs = make(chan struct{}, 1) })
	return d.needs
}

// Clock is the current time, microsecond precise as Postgres keeps it.
func (d *Deps) Clock() time.Time {
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	return now().UTC().Truncate(time.Microsecond)
}

// Githost is what this service needs of the githost, the row of a repository
// and its files, and the giving up of a branch. *githost.Client is one.
type Githost interface {
	// Repository is the row of the repository with this id;
	// githost.ErrNotFound when there is none.
	Repository(ctx context.Context, repoID string) (githost.Repository, error)
	// ProjectRepositories are the rows of the project with this slug.
	ProjectRepositories(ctx context.Context, slug string) ([]githost.Repository, error)
	// File is one text file at rev of the project's repository with this name;
	// githost.ErrNotFound when it is not there.
	File(ctx context.Context, slug, repository, rev, path string) (string, error)
	// BranchHead is the commit a branch stands at; githost.ErrNotFound when
	// the repository has no such branch.
	BranchHead(ctx context.Context, slug, repository, branch string) (string, error)
	// GiveUpBranch deletes a branch at a commit, which the githost keeps; the
	// errors are those of githost.Client.
	GiveUpBranch(ctx context.Context, slug, repository, branch, sha string) error
	// Keeps tells whether the githost keeps that commit.
	Keeps(ctx context.Context, slug, repository, branch, sha string) (bool, error)
	// ListBranches are the branches of a repository, and UnmergedCommits the
	// commits of one that the main branch lacks, newest first.
	ListBranches(ctx context.Context, slug, repository string) ([]githost.Branch, error)
	UnmergedCommits(ctx context.Context, slug, repository, rev string) ([]githost.Commit, error)
}

// RepositoryRow is a repository the git host made, as the API answers it.
type RepositoryRow = apigen.RepositoryDto

// Repositories creates and removes a project's repositories: the writes the
// githost owns since epic qits-3368. qits-3396 implements it against the
// githost's APIs.
type Repositories interface {
	// CreateWrapper makes the project's wrapper repository, named
	// <slug>-<slug>, from upstream when it is not empty.
	CreateWrapper(ctx context.Context, projectID, slug, upstream string) (RepositoryRow, error)
	// DeleteProjectRepositories removes every repository of the project,
	// the wrapper included.
	DeleteProjectRepositories(ctx context.Context, projectID, slug string) error
	// EnsureAgentConfig makes the project's qits-agent-config, seeded from
	// the agent configuration template, or answers the one it has; created
	// says which (Java ProjectService.ensureAgentConfigRepository).
	EnsureAgentConfig(ctx context.Context, projectID, slug string) (row RepositoryRow, created bool, err error)
}

// DomainRegistrar re-asserts a project's dns record (Java
// ProjectDomainRegistrar). outcome is REGISTERED, NO_MATCHING_ZONE,
// NOT_CONFIGURED or FAILED.
type DomainRegistrar interface {
	RegisterNow(ctx context.Context, projectID, slug, domain, recordType, value string) (outcome, detail string, err error)
}

// JSON writes v as a JSON response with status.
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// HTTPError is an error with the status and body a route answers it with.
type HTTPError struct {
	Status  int
	Message string
	// Code, when set, is the refusal's name ({"error": Code}).
	Code string
	// Missing, when set, names the thing a 404 says is not there ({"code": Missing}): callers end
	// what they hold for it on that code, so a 404 for any other reason leaves it out (qits-4385).
	Missing string
	// Holder and SendAgainWith go with the Code of a write that would take a work item from its
	// holder: who that is, and the query parameter with which the same request goes through.
	Holder, SendAgainWith string
}

// NoSuchEntity is the Missing of a work item's 404.
const NoSuchEntity = "NO_SUCH_ENTITY"

func (e *HTTPError) Error() string { return e.Message }

// Errorf is an HTTPError with a formatted message.
func Errorf(status int, format string, args ...any) *HTTPError {
	return &HTTPError{Status: status, Message: fmt.Sprintf(format, args...)}
}

// refusal is the body of the answer.
func (e *HTTPError) refusal() apigen.Refusal {
	if e.Code != "" {
		return apigen.Refusal{Message: e.Message, Error: e.Code, Holder: e.Holder, SendAgainWith: e.SendAgainWith}
	}
	return apigen.Refusal{Message: e.Message, Code: e.Missing}
}

// WriteError answers err: an *HTTPError with its status and body, anything
// else as Failed's 500. The operations of docs/openapi.yml answer through
// Refusals; this is for what comes before one, and for the raw ones.
func WriteError(w http.ResponseWriter, r *http.Request, log *slog.Logger, err error) {
	var he *HTTPError
	if errors.As(err, &he) {
		JSON(w, he.Status, he.refusal())
		return
	}
	JSON(w, http.StatusInternalServerError, Failed(log)(r, err))
}

// MaxBody is the largest request body any API reads: the Java service's
// quarkus.http.limits.max-body-size, 64M.
const MaxBody = 64 << 20

// ReadBody reads the body of an operation that answers itself, at most MaxBody
// bytes: a larger one is a 413, one that cannot be read a 400.
func ReadBody(r *http.Request) ([]byte, error) {
	raw, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, MaxBody))
	return raw, unread(err)
}
