// Package events is the one place this service publishes events. Every event
// goes out under its bare name.
//
// The names and payloads are the Java service's: its records, serialised as
// the Java bus does (keys sorted, nulls left out, which the eventstream
// library does for us), and the instants written as Java's Instant.toString.
//
// A payload names a thing by its readable id beside its technical one
// (qits-4970): slug, qualifiedId, rootQualifiedId, parentQualifiedId,
// neededQualifiedId, neededByQualifiedIds, repositoryName. Such a field is
// left out when the service does not know it, never sent empty, and is absent
// in older events: a reader lives with its absence. A slug and a qualified id
// never change; repositoryName is the name at the time of the event. In the
// work, idea, pitch, refinement room and named agent events projectId is
// itself the project's slug (its id when the slug cannot be read), so they
// carry no projectSlug.
package events

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"qits.wohlben.eu/qits-eventstream-golib"
)

// Bus publishes an event. *eventstream.Bus is one.
type Bus interface {
	Publish(ctx context.Context, e eventstream.Event) (string, error)
}

// Keeps is how long qits-events keeps each event this service publishes: the
// publisher decides. What consumers rebuild their state from is for good; the
// rest is kept at least 8 days, as waits read 7 days back (qits-5391).
var Keeps = map[string]eventstream.Keep{
	NameProjectCreated:         eventstream.KeepForever,
	NameProjectChanged:         eventstream.KeepForever,
	NameProjectDeleted:         eventstream.KeepForever,
	NameEntityCreated:          month,
	NameEntityAssigned:         month,
	NameEntityTransitioned:     month,
	NameWorkNeedMet:            month,
	NameEntityBlockChanged:     month,
	NameEntityCommented:        month,
	NameIdeaCreated:            month,
	NameIdeaUpdated:            month,
	NameIdeaArchived:           month,
	NameIdeaUnarchived:         month,
	NamePitchChanged:           month,
	NameRefinementRoomChanged:  month,
	NameNamedAgentStateChanged: month,
}

var month = eventstream.KeepDays(30)

// Publisher sends this service's events.
type Publisher struct {
	Bus Bus
	Log *slog.Logger
}

// Publish sends one event, best effort: the work it reports has already been
// stored, so a failure is logged and never fails the caller, as in Java. A
// name without an entry in Keeps is not published.
func (p *Publisher) Publish(ctx context.Context, name string, at time.Time, payload any) {
	if p == nil || p.Bus == nil {
		return
	}
	keep, ok := Keeps[name]
	if !ok {
		p.log().Error("an event without a declared retention was not published", "event", name)
		return
	}
	if at.IsZero() {
		at = time.Now()
	}
	if _, err := p.Bus.Publish(ctx, eventstream.Event{Name: name, OccurredAt: at, Payload: payload, Keep: keep}); err != nil {
		p.log().Error("an event was neither delivered nor stored", "event", name, "error", err)
	}
}

func (p *Publisher) log() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}

// Instant writes t as Java's Instant.toString does: UTC, and the fraction in
// groups of three digits, none when it is zero.
func Instant(t time.Time) string {
	t = t.UTC()
	base := t.Format("2006-01-02T15:04:05")
	ns := t.Nanosecond()
	switch {
	case ns == 0:
		return base + "Z"
	case ns%1_000_000 == 0:
		return fmt.Sprintf("%s.%03dZ", base, ns/1_000_000)
	case ns%1_000 == 0:
		return fmt.Sprintf("%s.%06dZ", base, ns/1_000)
	}
	return fmt.Sprintf("%s.%09dZ", base, ns)
}

// Raw is Instant as the API has it: docs/openapi.yml hands an instant on as
// JSON, since Go's time.Time writes other digits.
func Raw(t time.Time) json.RawMessage { return json.RawMessage(`"` + Instant(t) + `"`) }

// RawPtr is Raw of t, nil for nil: null in an answer.
func RawPtr(t *time.Time) json.RawMessage {
	if t == nil {
		return nil
	}
	return Raw(*t)
}

// InstantPtr is Instant of t, nil for nil.
func InstantPtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := Instant(*t)
	return &s
}

// The project events (Java bus/ProjectCreated, ProjectChanged, ProjectDeleted).
const (
	NameProjectCreated = "ProjectCreated"
	NameProjectChanged = "ProjectChanged"
	NameProjectDeleted = "ProjectDeleted"
)

// NameSource is one source of the names under a project's subdomain
// (qits-4993): the application that answers them, and the absolute path of
// its answer.
type NameSource struct {
	Application string `json:"application"`
	Path        string `json:"path"`
}

// ProjectCreated: a project exists. Names is as in ProjectChanged.
type ProjectCreated struct {
	ProjectID            string       `json:"projectId"`
	Slug                 string       `json:"slug"`
	ProjectName          string       `json:"projectName"`
	SupportsEnvironments bool         `json:"supportsEnvironments"`
	Names                []NameSource `json:"names"`
	CreatedAt            string       `json:"createdAt"`
}

// ProjectChanged: a project's announced configuration, restated. Names are
// its name sources in the wrapper's order, the first one winning a clash; an
// empty list is a project that states none. Left out (nil), nothing is known:
// no valid project.yml was read yet, or the event is older than the field.
type ProjectChanged struct {
	ProjectID            string       `json:"projectId"`
	Slug                 string       `json:"slug"`
	ProjectName          string       `json:"projectName"`
	SupportsEnvironments bool         `json:"supportsEnvironments"`
	FrontDeskLifecycle   string       `json:"frontDeskLifecycle"`
	Names                []NameSource `json:"names"`
	ChangedAt            string       `json:"changedAt"`
}

// ProjectDeleted: a project is gone.
type ProjectDeleted struct {
	ProjectID string `json:"projectId"`
	Slug      string `json:"slug"`
	DeletedAt string `json:"deletedAt"`
}

// The work events (Java bus/EntityCreated, EntityAssigned, EntityTransitioned,
// WorkNeedMet). projectId is the project's slug, or its id when the slug
// cannot be read. neededBy are the ids of the roots whose needs name the
// item, neededByQualifiedIds their qualified ids in the same order (absent in
// events older than qits-4970, and when one of them is not known).
const (
	NameEntityCreated      = "EntityCreated"
	NameEntityAssigned     = "EntityAssigned"
	NameEntityTransitioned = "EntityTransitioned"
	NameWorkNeedMet        = "WorkNeedMet"
)

// EntityCreated: a work item exists. RootQualifiedID is the root item's, the
// item's own for a root; absent in older events (qits-4970).
type EntityCreated struct {
	EntityID        string  `json:"entityId"`
	RootEntityID    string  `json:"rootEntityId"`
	RootQualifiedID *string `json:"rootQualifiedId"`
	ProjectID       string  `json:"projectId"`
	Archetype       string  `json:"archetype"`
	Number          int64   `json:"number"`
	QualifiedID     *string `json:"qualifiedId"`
	Title           string  `json:"title"`
	Status          string  `json:"status"`
	ChangedBy       *string `json:"changedBy"`
	ChangedByName   *string `json:"changedByName"`
	CreatedAt       string  `json:"createdAt"`
}

// EntityAssigned: a work item's assignee changed. Assignee and
// PreviousAssignee are the names; who holds it is told by the ids.
type EntityAssigned struct {
	EntityID         string  `json:"entityId"`
	ProjectID        string  `json:"projectId"`
	Archetype        string  `json:"archetype"`
	Number           int64   `json:"number"`
	QualifiedID      *string `json:"qualifiedId"`
	Title            string  `json:"title"`
	Status           string  `json:"status"`
	Assignee         *string `json:"assignee"`
	PreviousAssignee *string `json:"previousAssignee"`
	// The types (USER or AGENT) and the ids of the two holders; null for
	// nobody, and for a name from before the ids (qits-5034).
	AssigneeType         *string  `json:"assigneeType"`
	AssigneeID           *string  `json:"assigneeId"`
	PreviousAssigneeType *string  `json:"previousAssigneeType"`
	PreviousAssigneeID   *string  `json:"previousAssigneeId"`
	Claimed              bool     `json:"claimed"`
	ChangedBy            *string  `json:"changedBy"`
	ChangedByName        *string  `json:"changedByName"`
	AssignedAt           string   `json:"assignedAt"`
	NeededBy             []string `json:"neededBy"`
	NeededByQualifiedIDs []string `json:"neededByQualifiedIds"`
}

// EntityTransitioned: work items moved, one entry each.
type EntityTransitioned struct {
	Entities       []TransitionedEntity `json:"entities"`
	TransitionedAt string               `json:"transitionedAt"`
}

// TransitionedEntity is one entry of EntityTransitioned.
type TransitionedEntity struct {
	EntityID             string   `json:"entityId"`
	ProjectID            string   `json:"projectId"`
	Archetype            string   `json:"archetype"`
	ParentID             *string  `json:"parentId"`
	Position             *int32   `json:"position"`
	Slug                 string   `json:"slug"`
	Title                string   `json:"title"`
	Status               string   `json:"status"`
	StatusBefore         *string  `json:"statusBefore"`
	ChangedBy            *string  `json:"changedBy"`
	Number               int64    `json:"number"`
	QualifiedID          *string  `json:"qualifiedId"`
	ParentQualifiedID    *string  `json:"parentQualifiedId"`
	ChangedByName        *string  `json:"changedByName"`
	ChangedByAdminAgent  *string  `json:"changedByAdminAgent,omitempty"`
	NeededBy             []string `json:"neededBy"`
	NeededByQualifiedIDs []string `json:"neededByQualifiedIds"`
}

// WorkNeedMet: a need flipped to met. Kind is ITEM, RELEASE_REQUEST, BRANCH or
// DATE (qits-5194); an event without it is about an item. Another kind has no
// neededEntityId. Its status is what was waited for (FINALIZED, LIVE, the
// time), and it names the request, the branch or the time in fields of its own.
type WorkNeedMet struct {
	ProjectID         string  `json:"projectId"`
	EntityID          string  `json:"entityId"`
	QualifiedID       *string `json:"qualifiedId"`
	NeededEntityID    string  `json:"neededEntityId"`
	NeededQualifiedID *string `json:"neededQualifiedId"`
	Status            string  `json:"status"`
	NeededStatus      string  `json:"neededStatus"`
	AllMet            bool    `json:"allMet"`
	MetAt             string  `json:"metAt"`
	Kind              string  `json:"kind"`
	ReleaseRequest    string  `json:"releaseRequest,omitempty"`
	NeededProject     string  `json:"neededProject,omitempty"`
	Repository        string  `json:"repository,omitempty"`
	Branch            string  `json:"branch,omitempty"`
	At                string  `json:"at,omitempty"`
}

// The thread and block events (Java bus/EntityBlockChanged, EntityCommented).
const (
	NameEntityBlockChanged = "EntityBlockChanged"
	NameEntityCommented    = "EntityCommented"
)

// EntityBlockChanged: a work item's explicit block was set or cleared.
type EntityBlockChanged struct {
	EntityID             string   `json:"entityId"`
	ProjectID            string   `json:"projectId"`
	Archetype            string   `json:"archetype"`
	Number               int64    `json:"number"`
	QualifiedID          *string  `json:"qualifiedId"`
	Status               string   `json:"status"`
	Blocked              bool     `json:"blocked"`
	Reason               *string  `json:"reason"`
	ChangedBy            *string  `json:"changedBy"`
	ChangedByName        *string  `json:"changedByName"`
	ChangedAt            string   `json:"changedAt"`
	CreatedBy            *string  `json:"createdBy"`
	NeededBy             []string `json:"neededBy"`
	NeededByQualifiedIDs []string `json:"neededByQualifiedIds"`
}

// EntityCommented: somebody wrote on a work item's thread. The body is not
// in it; mentions are. RootQualifiedID is the root item's, the item's own for
// a root; absent in older events (qits-4970).
type EntityCommented struct {
	CommentID            string   `json:"commentId"`
	EntityID             string   `json:"entityId"`
	RootEntityID         *string  `json:"rootEntityId"`
	RootQualifiedID      *string  `json:"rootQualifiedId"`
	ProjectID            string   `json:"projectId"`
	Archetype            string   `json:"archetype"`
	Number               int64    `json:"number"`
	Title                string   `json:"title"`
	Author               *string  `json:"author"`
	AuthorName           *string  `json:"authorName"`
	AuthorAgentOf        *string  `json:"authorAgentOf"`
	AuthorAdminAgent     *string  `json:"authorAdminAgent,omitempty"`
	ChangedBy            *string  `json:"changedBy"`
	QualifiedID          *string  `json:"qualifiedId"`
	ChangedByName        *string  `json:"changedByName"`
	Mentions             []string `json:"mentions"`
	CommentedAt          string   `json:"commentedAt"`
	NeededBy             []string `json:"neededBy"`
	NeededByQualifiedIDs []string `json:"neededByQualifiedIds"`
}

// NameReleaseRequestThreadCommented is qits-release's event for one comment
// written on a release request's review thread (qits-3639). This service
// only reads it, under the bare name: the release service publishes it
// under its shadow prefix until its toggle is off, and a shadow event
// wakes no desk.
const NameReleaseRequestThreadCommented = "ReleaseRequestThreadCommented"

// NamedProject is how an event of qits-release names its project: by its slug.
// projectId stands in for it in an event from before qits-4876, and is the slug
// itself in an ApprovalRequirementChanged, which has no projectSlug.
type NamedProject struct {
	ProjectSlug string `json:"projectSlug"`
	ProjectID   string `json:"projectId"`
}

// Named is the project's slug, else what stands in projectId.
func (p NamedProject) Named() string {
	return cmp.Or(strings.TrimSpace(p.ProjectSlug), strings.TrimSpace(p.ProjectID))
}

// ReleaseRequestThreadCommented is the part of it a desk reads. The body is
// not in it; the lower-cased @names of it are.
type ReleaseRequestThreadCommented struct {
	NamedProject
	ReleaseRequestQualifiedID string   `json:"releaseRequestQualifiedId"`
	ThreadID                  string   `json:"threadId"`
	CommentID                 string   `json:"commentId"`
	First                     bool     `json:"first"`
	Edited                    bool     `json:"edited"`
	Author                    string   `json:"author"`
	StartedBy                 string   `json:"startedBy"`
	Mentions                  []string `json:"mentions"`
}

// NameApprovalRequirementChanged is qits-release's event of an approval
// requirement's state on one fold (qits-3377); NameReleaseRequestStateChanged
// its event of a release request's state moving; NameReleaseRequestStalled
// its event, published once, of a request that sat in one state past a
// threshold (qits-4035). This service only reads them, under the bare name,
// as it reads NameReleaseRequestThreadCommented.
const (
	NameApprovalRequirementChanged = "ApprovalRequirementChanged"
	NameReleaseRequestStateChanged = "ReleaseRequestStateChanged"
	NameReleaseRequestStalled      = "ReleaseRequestStalled"
)

// ApprovalRequirementChanged is the part of it a desk reads.
type ApprovalRequirementChanged struct {
	NamedProject
	ReleaseRequestQualifiedID string   `json:"releaseRequestQualifiedId"`
	MergedSha                 string   `json:"mergedSha"`
	RequirementID             string   `json:"requirementId"`
	Reason                    string   `json:"reason"`
	Admits                    []string `json:"admits"`
	State                     string   `json:"state"`
	ChangedAt                 string   `json:"changedAt"`
}

// ReleaseRequestStateChanged is the part of it a desk reads. branches are the
// request's sources, main among them.
type ReleaseRequestStateChanged struct {
	NamedProject
	ReleaseRequestQualifiedID string   `json:"releaseRequestQualifiedId"`
	State                     string   `json:"state"`
	ChangedAt                 string   `json:"changedAt"`
	MergedSha                 *string  `json:"mergedSha"`
	Detail                    *string  `json:"detail"`
	Branches                  []string `json:"branches"`
}

// ReleaseRequestStalled is the part of it a desk reads. since is when the
// request entered state, stalledAt when qits-release announced the stall.
type ReleaseRequestStalled struct {
	NamedProject
	ReleaseRequestQualifiedID string  `json:"releaseRequestQualifiedId"`
	State                     string  `json:"state"`
	MergedSha                 *string `json:"mergedSha"`
	Detail                    *string `json:"detail"`
	Since                     string  `json:"since"`
	StalledAt                 string  `json:"stalledAt"`
}

// The idea events (Java bus/IdeaCreated, IdeaUpdated, IdeaArchived,
// IdeaUnarchived): one payload, four names. projectId is the project's slug,
// or its id when the slug cannot be read.
const (
	NameIdeaCreated    = "IdeaCreated"
	NameIdeaUpdated    = "IdeaUpdated"
	NameIdeaArchived   = "IdeaArchived"
	NameIdeaUnarchived = "IdeaUnarchived"
)

// IdeaChanged is the payload of every idea event: the idea as the change
// left it. QualifiedID is the idea's, <slug>-i-<n>; absent in older events
// (qits-4970).
type IdeaChanged struct {
	IdeaID        string  `json:"ideaId"`
	QualifiedID   *string `json:"qualifiedId"`
	ProjectID     string  `json:"projectId"`
	Title         string  `json:"title"`
	Status        string  `json:"status"`
	StatusBefore  *string `json:"statusBefore"`
	Archived      bool    `json:"archived"`
	ArchiveReason *string `json:"archiveReason"`
	ChangedBy     *string `json:"changedBy"`
	ChangedByName *string `json:"changedByName"`
	ChangedAt     string  `json:"changedAt"`
}

// NamePitchChanged: a pitch was created, given a version or archived (Java
// bus/PitchChanged).
const NamePitchChanged = "PitchChanged"

// PitchChanged is a pitch's change. change is CREATED, VERSION_ADDED or
// ARCHIVED; version the pitch's newest version. repositoryName is the
// repository's name when the event was written. It is absent in older events
// (qits-4970), for a repository without a name, and for VERSION_ADDED: that
// write does not read the repository, and an event never asks the githost.
type PitchChanged struct {
	ProjectID      string  `json:"projectId"`
	PitchID        string  `json:"pitchId"`
	AgentName      string  `json:"agentName"`
	RepositoryID   string  `json:"repositoryId"`
	RepositoryName *string `json:"repositoryName"`
	Route          string  `json:"route"`
	Screenshot     string  `json:"screenshot"`
	Change         string  `json:"change"`
	Version        int32   `json:"version"`
	ChangedAt      string  `json:"changedAt"`
}

// NameRefinementRoomChanged: something of a refinement room changed (Java
// bus/RefinementRoomChanged).
const NameRefinementRoomChanged = "RefinementRoomChanged"

// RefinementRoomChanged: a refinement room opened or went (kind ROOM), or
// its session, chat, draft, images or designs changed. projectId is the
// project's slug, or its id when the slug cannot be read.
type RefinementRoomChanged struct {
	EventID      string  `json:"eventId"`
	ProjectID    string  `json:"projectId"`
	WorkID       string  `json:"workId"`
	QualifiedID  *string `json:"qualifiedId"`
	RefinementID int64   `json:"refinementId"`
	Kind         string  `json:"kind"`
	ChangedAt    string  `json:"changedAt"`
}

// NameNamedAgentStateChanged: a named agent's state moved (Java
// bus/NamedAgentStateChanged).
const NameNamedAgentStateChanged = "NamedAgentStateChanged"

// NamedAgentStateChanged is a named agent's new state. projectId is the
// project's slug, or its id when the slug cannot be read.
type NamedAgentStateChanged struct {
	EventID   string  `json:"eventId"`
	ProjectID string  `json:"projectId"`
	AgentName string  `json:"agentName"`
	State     string  `json:"state"`
	CommandID *string `json:"commandId"`
	SessionID *string `json:"sessionId"`
	ChangedAt string  `json:"changedAt"`
}
