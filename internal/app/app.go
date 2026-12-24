// Package app holds what every handler of the service shares. main builds
// one Deps; the tests build theirs.
package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-integrations-golib/db"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/config"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/idptokens"
	"qits.wohlben.eu/qits-projects-goservice/internal/systemleases"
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
	// Capacity reads the targets' workspace capacity (qits-system); nil is
	// unknown.
	Capacity systemleases.CapacityReader
	// Releases is what the phase advance asks the release requests, which
	// qits-release owns (epic qits-3367); nil is NoReleases, which knows
	// nothing.
	Releases ReleaseRequests
	// Workspaces asks qits-workspaces about agents and tells them what
	// changed; nil is NoWorkspaces, which knows no agent and tells nobody.
	Workspaces Workspaces
	// Assignees finds the users and the agents a work item can be assigned
	// to; nil finds nobody and says so: every new assignee is a 503.
	Assignees *assignees.Directory
	// NamedAgents tells which named agent a token subject is; nil is
	// NoNamedAgents, which knows none. desk.Attach sets it.
	NamedAgents NamedAgents
	// Desk is the projects' front desks, as other parts of the service
	// tell and ask them; nil is NoDesk. desk.Attach sets it.
	Desk Desk
	// Figures reads the sketches and designs of a refinement room, for an
	// epic's dossier to inline; nil is NoFigures, which knows no room.
	// refinement.Attach sets it.
	Figures Figures
	// Refinements discards the refinement room of a work item that resolves
	// or is deleted; nil is NoRooms, which knows none. refinement.Attach
	// sets it.
	Refinements Rooms
	// RoomHints tells browsers watching a refinement room what to read
	// again, keyed by the room's id.
	RoomHints *hints.Hub
	// Tokens commissions and revokes the refinement rooms' own tokens at
	// qits-idp; nil is NoTokens, which mints none (Java with no idp client
	// wired). *idptokens.Client is one.
	Tokens IdpTokens

	once sync.Once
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

// Workspaces is what this service asks and tells qits-workspaces.
// *workspaces.Client is one. No method but ReadAgents and AdhocAgent fails:
// each logs what goes wrong and answers empty.
type Workspaces interface {
	// AgentsFor are the agents of the work items, removed ones too.
	AgentsFor(ctx context.Context, workIDs []string) []workspaces.Agent
	// ReadAgents is AgentsFor for a caller that must tell no agent from an
	// answer it did not get.
	ReadAgents(ctx context.Context, workIDs []string) ([]workspaces.Agent, error)
	// WorkOf is the work item an agent works on; "" when not known.
	WorkOf(ctx context.Context, agentID string) string
	// AdhocAgent is the active ad-hoc agent of that id; nil when it is none.
	AdhocAgent(ctx context.Context, agentID string) (*workspaces.AdhocAgent, error)
	// Deliver hands the agent of a work item one turn.
	Deliver(ctx context.Context, workID, text string)
	// EntityChanged tells the agent of a work item its new state.
	EntityChanged(ctx context.Context, s workspaces.Signal)
}

// NamedAgents resolves a token subject to a named agent of a project, or
// the project's front desk (Java NamedAgentCaller).
type NamedAgents interface {
	// Resolve is the name the subject goes by in the project; ok is false
	// when it is none of the project's agents.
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
// EntityResolutions): the room of an item that resolves or is deleted goes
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

// IdpTokens is qits-idp's tokens API (Java IdpTokens): commission a token,
// delete one (true when it is gone), list this service's (ok false when the
// listing failed).
type IdpTokens interface {
	Commission(ctx context.Context, kind, contextID string, claims map[string]string, gitRefs []string) (idptokens.Issued, error)
	Delete(ctx context.Context, tokenID string) bool
	List(ctx context.Context) ([]idptokens.Live, bool)
}

// NoTokens is an idp client that is not wired: it commissions, deletes and
// lists nothing.
type NoTokens struct{}

// Commission refuses.
func (NoTokens) Commission(context.Context, string, string, map[string]string, []string) (idptokens.Issued, error) {
	return idptokens.Issued{}, idptokens.ErrNotWired
}

// Delete deletes nothing.
func (NoTokens) Delete(context.Context, string) bool { return false }

// List lists nothing.
func (NoTokens) List(context.Context) ([]idptokens.Live, bool) { return nil, false }

// IdpTokensOf are d.Tokens, NoTokens when unset.
func (d *Deps) IdpTokensOf() IdpTokens {
	if d.Tokens == nil {
		return NoTokens{}
	}
	return d.Tokens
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

// Desk is what the rest of the service tells and asks the front desks.
type Desk interface {
	// Status is the project's desk state and its detail, as a refinement
	// room shows them; ok is false when it cannot be read.
	Status(ctx context.Context, projectID string) (status, detail *string, ok bool)
	// RoomAgent is the agent at qits-workspaces that runs the refinement
	// session of the item with this qualified id; nil when none does.
	RoomAgent(ctx context.Context, projectID, qualifiedID string) *string
	// RoomsChanged: a refinement room of the project opened, went, or its
	// session became wanted or not, or its token moved.
	RoomsChanged(ctx context.Context, projectID string)
	// ProjectChanged: the project's desk lifecycle or delivery moved.
	ProjectChanged(ctx context.Context, projectID string)
	// ProjectDeleting: the project is about to go.
	ProjectDeleting(ctx context.Context, projectID string)
	// EntityChanged: an epic or a ticket moved, was blocked or unblocked,
	// or was retitled; its refinement room's session, if any, is told.
	EntityChanged(ctx context.Context, projectID, entityID string)
}

// NoDesk has no desk and does nothing.
type NoDesk struct{}

// Status reads nothing.
func (NoDesk) Status(context.Context, string) (*string, *string, bool) { return nil, nil, false }

// RoomAgent finds none.
func (NoDesk) RoomAgent(context.Context, string, string) *string { return nil }

// RoomsChanged does nothing.
func (NoDesk) RoomsChanged(context.Context, string) {}

// ProjectChanged does nothing.
func (NoDesk) ProjectChanged(context.Context, string) {}

// ProjectDeleting does nothing.
func (NoDesk) ProjectDeleting(context.Context, string) {}

// EntityChanged does nothing.
func (NoDesk) EntityChanged(context.Context, string, string) {}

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
func (NoWorkspaces) AgentsFor(context.Context, []string) []workspaces.Agent { return nil }

// ReadAgents answers none.
func (NoWorkspaces) ReadAgents(context.Context, []string) ([]workspaces.Agent, error) {
	return nil, nil
}

// WorkOf answers none.
func (NoWorkspaces) WorkOf(context.Context, string) string { return "" }

// AdhocAgent is an error: nobody can say.
func (NoWorkspaces) AdhocAgent(context.Context, string) (*workspaces.AdhocAgent, error) {
	return nil, errors.New("qits-workspaces is not configured")
}

// Deliver does nothing.
func (NoWorkspaces) Deliver(context.Context, string, string) {}

// EntityChanged does nothing.
func (NoWorkspaces) EntityChanged(context.Context, workspaces.Signal) {}

// Dispatcher is qits-workspaces' dispatch: it puts an agent on a work item
// and hands an agent its turn. *workspaces.Client is one.
type Dispatcher interface {
	// Dispatch makes or adopts the item's agent on wrapperBranch of the
	// wrapper repository; a failed exchange is a *workspaces.DispatchError.
	Dispatch(ctx context.Context, repositoryID, wrapperBranch string, s workspaces.Subject, instruction string) (workspaces.Dispatched, error)
	// Turn hands the item's agent one turn and says what became of it. It
	// never fails.
	Turn(ctx context.Context, workID, text string) workspaces.Turn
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
}

// VerifiedItem is a work item that reached VERIFIED, and what its agents
// pushed.
type VerifiedItem struct {
	ItemID, QualifiedID, Archetype, ProjectID string
	// WrapperRepositoryID and WrapperBranch are the item's wrapper branch.
	WrapperRepositoryID, WrapperBranch string
	// Branches are the branches its agents pushed in its scope: the
	// wrapper branch or <wrapper branch>-*, in a repository of its project.
	// The ones the githost lists in that scope are qits-release's to add.
	Branches []workspaces.Branch
	// OutOfScope are the branches its agents pushed outside that scope:
	// not released, only named on the thread.
	OutOfScope []string
	// Repositories are the names of the repositories by id, as far as known.
	Repositories map[string]string
	// Requester asks for the releases: who moved the item.
	Requester string
	// ReadOnly: nothing is asked for, the branches are only read.
	ReadOnly bool
	// Again: nobody moved the item now, the periodic pass asks. A request
	// that was withdrawn is not opened again then.
	Again bool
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
	// RequestID and QualifiedID name the request the row names; Version is
	// the row's version (RELEASED, LIVE). Each nil when the row has none.
	RequestID, QualifiedID, Version *string
	// Request is the request RequestID names; nil when the row names none or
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
	if r.RequestID == nil {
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
	// OpenCarrying is the qualified id of the open release request (any
	// state but FINALIZED) of repositoryID that names branch as a source;
	// "" for none.
	OpenCarrying(ctx context.Context, repositoryID, branch string) (string, error)
	// WrapperEnded is how the wrapper release request carrying the ticket's
	// wrapper branch ended (Java TicketWrapperDone.settled).
	WrapperEnded(ctx context.Context, projectID, wrapperRepositoryID, branch string) (WrapperEnding, error)
	// WrapperRow is the wrapper repository's ledger row for branch and the
	// request it names; nil when there is no row. It moves nothing.
	WrapperRow(ctx context.Context, projectID, wrapperRepositoryID, branch string) (*WrapperRow, error)
	// RequestState is the project's release request ref names (its id or
	// qualified id) as qits-release reads it now; nil when qits-release
	// knows it no more. The desk reads it to drop the lines that no longer
	// hold.
	RequestState(ctx context.Context, projectID, ref string) (*RequestState, error)
}

// RequestState is where a release request stands now: its state, the fold
// it is on, and the approval requirements of that fold.
type RequestState struct {
	QualifiedID, State string
	// MergedSha is the fold's sha; "" before the first fold.
	MergedSha string
	// Requirements are the fold's approval requirements.
	Requirements []RequirementState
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

// OpenCarrying answers ErrUnknown.
func (NoReleases) OpenCarrying(context.Context, string, string) (string, error) {
	return "", ErrUnknown
}

// WrapperEnded answers ErrUnknown.
func (NoReleases) WrapperEnded(context.Context, string, string, string) (WrapperEnding, error) {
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

// Clock is the current time, microsecond precise as Postgres keeps it.
func (d *Deps) Clock() time.Time {
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	return now().UTC().Truncate(time.Microsecond)
}

// Githost reads what this service needs of the githost. *githost.Client is
// one.
type Githost interface {
	// Repository is a repository row; githost.ErrNotFound when there is none.
	Repository(ctx context.Context, repoID string) (githost.Repository, error)
	// ProjectRepositories are a project's rows; project is its id or slug.
	ProjectRepositories(ctx context.Context, project string) ([]githost.Repository, error)
	// File is one text file at rev; githost.ErrNotFound when it is not there.
	File(ctx context.Context, repoID, rev, path string) (string, error)
}

// RepositoryRow is a repository as the Java service answers it (Java
// RepositoryDto).
type RepositoryRow struct {
	// ID is what the githost is asked with; the answer names the repository.
	ID         string  `json:"-"`
	Name       string  `json:"name"`
	BackupURL  *string `json:"backupUrl"`
	MainBranch string  `json:"mainBranch"`
	Archetype  string  `json:"archetype"`
	Component  *string `json:"component"`
	LastBackup *string `json:"lastBackup"`
	CloneURL   string  `json:"cloneUrl"`
}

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

// Problem is the error body: a message, as the Java service answers, and a
// code where the refusal has a name.
type Problem struct {
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
}

// JSON writes v as a JSON response with status.
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// Message is the Java service's error body: {"message": "..."}.
type Message struct {
	Message string `json:"message"`
}

// CodedMessage is the Java service's error body of a named refusal:
// {"message": "...", "error": "<CODE>"}.
type CodedMessage struct {
	Message string `json:"message"`
	Error   string `json:"error"`
}

// Fail writes the Java error body with status.
func Fail(w http.ResponseWriter, status int, message string) {
	JSON(w, status, Message{Message: message})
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
}

// NoSuchEntity is the Missing of a work item's 404.
const NoSuchEntity = "NO_SUCH_ENTITY"

func (e *HTTPError) Error() string { return e.Message }

// Errorf is an HTTPError with a formatted message.
func Errorf(status int, format string, args ...any) *HTTPError {
	return &HTTPError{Status: status, Message: fmt.Sprintf(format, args...)}
}

// WriteError answers err: an *HTTPError with its status and body, anything
// else as a 500 that names no detail (the detail goes to the log, with the
// method and path of r). When r's own caller went away and err is that
// cancellation, nothing is broken, so it is logged at debug (qits-4773). A
// call beneath that was cancelled or timed out while the caller waits stays
// an error.
func WriteError(w http.ResponseWriter, r *http.Request, log *slog.Logger, err error) {
	var he *HTTPError
	if errors.As(err, &he) {
		if he.Code != "" {
			JSON(w, he.Status, CodedMessage{Message: he.Message, Error: he.Code})
			return
		}
		if he.Missing != "" {
			JSON(w, he.Status, Problem{Message: he.Message, Code: he.Missing})
			return
		}
		Fail(w, he.Status, he.Message)
		return
	}
	if log != nil {
		method, path, write := "", "", log.Error
		if r != nil {
			method, path = r.Method, r.URL.Path
			if errors.Is(r.Context().Err(), context.Canceled) && errors.Is(err, context.Canceled) {
				write = log.Debug
			}
		}
		write("a request failed", "method", method, "path", path, "error", err)
	}
	Fail(w, http.StatusInternalServerError, "Internal Server Error")
}

// MaxBody is the largest request body any API reads: the Java service's
// quarkus.http.limits.max-body-size, 64M.
const MaxBody = 64 << 20

// ReadBody reads the request body, at most MaxBody bytes: a larger one is a
// 413, a body that cannot be read a 400. Every API reads its body here.
func ReadBody(r *http.Request) ([]byte, error) {
	raw, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, MaxBody))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return nil, Errorf(http.StatusRequestEntityTooLarge, "The request body is larger than %d bytes.", MaxBody)
	case err != nil:
		return nil, Errorf(http.StatusBadRequest, "The request body could not be read: %v", err)
	}
	return raw, nil
}

// ReadJSON decodes the request body into v. An empty body leaves v as it is;
// a body that is not JSON of v's shape is a 400.
func ReadJSON(r *http.Request, v any) error {
	raw, err := ReadBody(r)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return Errorf(http.StatusBadRequest, "The request body is not valid JSON: %v", err)
	}
	return nil
}
