// Package desktriggers tells the platform's one delivery desk what happened in
// any project (Java desktriggers, epic qits-1604; one desk since qits-5058). A source reads platform events and
// finds triggers in them; the listener admits each trigger into the
// desk's open window. An idle desk gets the window as one message at once; a
// desk that works gets it when its turn ends (qits-5067). Then the sweep
// confirms that the desk took it, and only then sends the next.
//
// A desk whose conversation is new gets the opening message first
// (opening.go, qits-5515).
//
// Only event-driven sources are ported. The desk has no timer of its own
// (owner ruling): nothing here finds a trigger because time passed, and no
// trigger is raised again on a schedule. That internal/desk has an old
// conversation replaced while the desk is at rest is no notification. The release request sources
// (approval-needed, request-failed, request-stalled) read qits-release's
// events, and their lines drop on qits-release's read of the request. A
// stall is qits-release's to time: it announces a request that sat in one
// state too long once, and the desk only hears the announcement.
package desktriggers

import (
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	eventstream "qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-integrations-golib/ids"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// ConsumerID keys the listener's claims and watermark. It is storage: a new
// value is a new consumer, starting at the head of the log.
const ConsumerID = "projects-goservice-desk-triggers"

// The defaults of the settings (Java qits.projects.desk-triggers.*).
const (
	DefaultSweepInterval = 30 * time.Second
	DefaultGiveUp        = 4 * time.Hour
	DefaultConfirmWithin = 60 * time.Second
	DefaultIdleWithin    = 3 * time.Minute
	// DefaultGather is just under the 20 s in which an event must reach an idle
	// desk. A wait's line comes 10 to 20 s after the event it matched: twice
	// 5 to 10 s, for qits-workspaces to read that and for this service to read
	// DeskWaitClosed.
	DefaultGather = 19 * time.Second
)

// Trigger is one thing the desk should hear about, as a source read
// it off an event (Java DeskTrigger). An empty string is a value the event
// did not carry.
type Trigger struct {
	// ProjectID is the project's id or, as an event may name it, its slug;
	// the listener rewrites it to the id.
	ProjectID string
	// deskProjectID is the project whose desk is told; the listener sets it.
	deskProjectID string
	// ItemRef is what the desk is shown; ItemID the item's own id, "" for a
	// release request, whose qualified id is its name everywhere.
	ItemRef, ItemID string
	// Cause is who or what caused it, as a person reads it.
	Cause string
	// Label is the text after ItemRef.
	Label string
	// EventID is the line's event id, a UUID.
	EventID    string
	OccurredAt time.Time
	// CommentID is the comment it came from.
	CommentID string
	// Principal is who caused it; the listener drops a trigger the desk
	// caused itself.
	Principal string
	// Shown is what a person is shown of a wait's line in place of ItemRef,
	// Label and ProjectID; empty for the other sources.
	Shown Shown
	// shared: the event names further items, so a wait it matched may be
	// about another one; the listener sets it.
	shared bool
	// tellsMore: the line says what a wait's turn does not, as the reason of a
	// failure, so it is told also after a wait on its event was.
	tellsMore bool
}

// Source is one kind of thing the desk is told about (Java
// DeskTriggerSource).
type Source interface {
	// ID is stored in desk_trigger_event.source: storage, never a label.
	ID() string
	// Order places the source's lines in the message, ascending.
	Order() int
	// Names are the events it reads.
	Names() []string
	// Qualify finds the triggers of an event. An error drops the event for this
	// source only.
	Qualify(ctx context.Context, q *store.Queries, name string, f eventstream.Frame) ([]Trigger, error)
	// RequestedByDesk: its triggers answer what the desk asked for, so they
	// are admitted with delivery off and whoever caused them.
	RequestedByDesk() bool
	// Resolved are the ids of the lines that no longer hold, among the
	// source's live lines of one window about projectID. A lookup that fails resolves
	// nothing.
	Resolved(ctx context.Context, projectID string, lines []store.DeskTriggerEvent) map[string]bool
	// Render says what happened, one text per line of the message. Each says by
	// itself what it is.
	Render(lines []store.DeskTriggerEvent) []string
}

// news is a source whose triggers report what the desk did not ask for and
// always hold.
type news struct{}

// RequestedByDesk is false.
func (news) RequestedByDesk() bool { return false }

// Resolved resolves nothing.
func (news) Resolved(context.Context, string, []store.DeskTriggerEvent) map[string]bool { return nil }

// Service is the desk triggers.
type Service struct {
	D *app.Deps
	// Sources in Order, then ID.
	Sources []Source
	// Prompter types into the platform's desk; nil types nothing.
	Prompter Prompter
	// Issues files an issue when a window never reached the desk; nil
	// files none.
	Issues Issues
	// GiveUp is how long the desk may refuse a closed window; ConfirmWithin
	// how long a desk that shows no turn after a message holds the next one up;
	// IdleWithin how long an idle desk may leave one untaken before it counts as
	// undelivered.
	GiveUp, ConfirmWithin, IdleWithin time.Duration
	// Gather is how long after its event a line stays back for the wait that
	// may match the same event (qits-5096).
	Gather time.Duration
	// wake holds what Wake asked for and Keep has not done yet.
	wake chan struct{}
}

// New builds the desk triggers with every ported source and d's settings.
func New(d *app.Deps) *Service {
	cfg := d.Config.Desk
	s := &Service{D: d, wake: make(chan struct{}, 1), GiveUp: or(cfg.TriggerGiveUp, DefaultGiveUp),
		ConfirmWithin: or(cfg.TriggerConfirmWithin, DefaultConfirmWithin), IdleWithin: or(cfg.TriggerIdleWithin, DefaultIdleWithin),
		Gather: DefaultGather}
	s.Sources = sorted([]Source{waitClosed{d: d}, deskOpening{}, workVerified{}, issueAnswered{}, deskMentioned{},
		reviewMentioned{names: func(ctx context.Context, principal string) string { return d.Assignees.UserName(ctx, principal) }}, oomKilled{},
		errorOpened{}, waitBroken{}, dialogOpen{}, newTargetConnectivity(d), connectionSuggested{d: d}, capacityOpened{d: d}, approvalNeeded{d: d}, requestFailed{d: d},
		requestStalled{d: d}})
	return s
}

func or(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func sorted(sources []Source) []Source {
	slices.SortStableFunc(sources, func(a, b Source) int {
		if a.Order() != b.Order() {
			return a.Order() - b.Order()
		}
		return strings.Compare(a.ID(), b.ID())
	})
	return sources
}

func (s *Service) q() *store.Queries { return store.New(s.D.DB) }

func (s *Service) inTx(ctx context.Context, fn func(q *store.Queries) error) error {
	tx, err := s.D.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := fn(s.q().WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) source(id string) Source {
	for _, src := range s.Sources {
		if src.ID() == id {
			return src
		}
	}
	return nil
}

// eventID is the frame's id as a UUID (Java DeskTriggerFrames.eventIdOf):
// one that is not a UUID makes the frame poison for the source asking.
func eventID(f eventstream.Frame) (string, error) {
	u, err := ids.Parse(f.ID)
	if err != nil {
		return "", fmt.Errorf("event %q has no UUID id: %w", f.ID, err)
	}
	return u.String(), nil
}

// nameUUID is Java UUID.nameUUIDFromBytes: an MD5 name-based UUID.
func nameUUID(name string) string {
	b := md5.Sum([]byte(name))
	b[6] = b[6]&0x0f | 0x30
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// project is the project idOrSlug names, by id, else by slug (Java
// DeskTriggerProjects.resolve); nil when blank or unknown.
func project(ctx context.Context, q *store.Queries, idOrSlug string) (*store.Project, error) {
	if strings.TrimSpace(idOrSlug) == "" {
		return nil, nil
	}
	p, err := resolve.Project(ctx, q, idOrSlug)
	var he *app.HTTPError
	if errors.As(err, &he) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// occurred is at when it reads as an instant, else the frame's time.
func occurred(at string, f eventstream.Frame) time.Time {
	if t, err := time.Parse(time.RFC3339Nano, at); err == nil {
		return t
	}
	return f.OccurredAt
}

func id8(s string) string {
	if len(s) <= 8 {
		return s
	}
	return s[:8]
}

func blank(s string) bool { return strings.TrimSpace(s) == "" }

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
