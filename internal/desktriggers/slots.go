package desktriggers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/work"
)

// slots is the Slots line of the window's message, or "": the project
// has delivery off, or the section could not be made (Java
// DeskTriggerSweep.slots). A window closes whatever this answers.
func (s *Service) slots(ctx context.Context, windowID string, now time.Time) string {
	p, err := windowProject(ctx, s.q(), windowID)
	if err != nil {
		s.D.Log.Warn("a desk trigger window closes without its Slots line: it or its project could not be read",
			"window", windowID, "error", err)
		return ""
	}
	out, err := s.slotsOf(ctx, p, now)
	if err != nil {
		s.D.Log.Warn("a desk trigger window closes without its Slots line: the running items could not be read",
			"window", windowID, "project", p.ID, "error", err)
		return ""
	}
	return out
}

// slotsOf is the Slots line of the project; "" while its delivery is off,
// and while the queue gives out the work, not the desk (qits-5423).
func (s *Service) slotsOf(ctx context.Context, p store.Project, now time.Time) (string, error) {
	if !p.DeliveryEnabled {
		return "", nil
	}
	if on, err := (agentconfig.Service{D: s.D}).QueueOn(ctx); on || err != nil {
		return "", err
	}
	if s.D.Dispatch == nil {
		return "", errors.New("there is no dispatch to read the running agents from")
	}
	r, err := work.Service{D: s.D}.Slots(ctx, p.ID, "")
	if err != nil {
		return "", err
	}
	held, err := verifiedHolders(ctx, s.q(), p, r.Running)
	if err != nil {
		return "", err
	}
	return section(r, held, now), nil
}

// windowProject is the project of the window.
func windowProject(ctx context.Context, q *store.Queries, windowID string) (store.Project, error) {
	w, err := q.GetDeskTriggerWindow(ctx, windowID)
	if err != nil {
		return store.Project{}, err
	}
	return q.GetProject(ctx, w.ProjectID)
}

// holder is a running item at VERIFIED: it holds a slot until it ships.
type holder struct {
	ref   string
	since time.Time
}

// verifiedHolders are the running items at VERIFIED, longest first, each
// with when it last reached VERIFIED (Java VerifiedSlotHolders.read). The
// open release requests Java names beside each are left out: they are
// qits-release's (epic qits-3367).
func verifiedHolders(ctx context.Context, q *store.Queries, p store.Project, running []store.Entity) ([]holder, error) {
	var out []holder
	for _, e := range running {
		if e.Status != lifecycle.Verified {
			continue
		}
		ref := e.ID
		if p.Slug != "" && e.Number >= 1 {
			ref = p.Slug + "-" + strconv.FormatInt(e.Number, 10)
		}
		since, err := verifiedSince(ctx, q, e)
		if err != nil {
			return nil, err
		}
		out = append(out, holder{ref: ref, since: since})
	}
	slices.SortStableFunc(out, func(a, b holder) int {
		if c := a.since.Compare(b.since); c != 0 {
			return c
		}
		return strings.Compare(a.ref, b.ref)
	})
	return out, nil
}

// verifiedSince is the oldest entry of the newest unbroken run of the
// item's history at VERIFIED; its last change when there is none.
func verifiedSince(ctx context.Context, q *store.Queries, e store.Entity) (time.Time, error) {
	history, err := q.ListAuditOfEntity(ctx, store.ListAuditOfEntityParams{EntityType: e.Archetype, EntityID: e.ID})
	if err != nil {
		return time.Time{}, err
	}
	since := e.UpdatedAt
	for _, a := range history {
		var snap struct {
			Status string `json:"status"`
		}
		if a.Snapshot == nil || json.Unmarshal([]byte(*a.Snapshot), &snap) != nil || snap.Status != lifecycle.Verified {
			break
		}
		since = a.ChangedAt
	}
	return since, nil
}

// section is the Slots line (Java VerifiedSlotHolders.section):
//
//	Slots: running 2, other 1, free 0 of 3, 1 waiting for a workspace, 1 VERIFIED waiting to ship: qits-7 (2h 5m)
func section(r work.SlotReading, held []holder, now time.Time) string {
	out := "Slots: " + r.RunningText()
	if !r.Known() {
		out += " (the targets' workspace capacity could not be read)"
	}
	if len(r.Waiting) > 0 {
		out += fmt.Sprintf(", %d waiting for a workspace", len(r.Waiting))
	}
	if len(held) == 0 {
		return out
	}
	each := make([]string, len(held))
	for i, h := range held {
		each[i] = h.ref + " (" + human(now.Sub(h.since)) + ")"
	}
	return out + fmt.Sprintf(", %d VERIFIED waiting to ship: ", len(held)) + strings.Join(each, ", ")
}

// human is a duration as "45m" or "2h 5m" (Java RequestStalledSource.human).
func human(d time.Duration) string {
	minutes := max(0, int64(d/time.Minute))
	if minutes < 60 {
		return strconv.FormatInt(minutes, 10) + "m"
	}
	return fmt.Sprintf("%dh %dm", minutes/60, minutes%60)
}

// capacityOpened: an agent left its workspace and the project has a free
// slot with nothing waiting (Java CapacityOpenedSource, its event half).
// Java's pass that also raises a line when the targets' capacity grows
// with no agent leaving runs on the sweep's clock, and the desk has no
// timer of its own (qits-1597): it is not ported.
type capacityOpened struct{ d *app.Deps }

func (capacityOpened) ID() string            { return "capacity-opened" }
func (capacityOpened) Order() int            { return 60 }
func (capacityOpened) Names() []string       { return []string{"AgentObsolete", "AgentRemoved"} }
func (capacityOpened) RequestedByDesk() bool { return false }

// freeingRemovals are the removals that free a slot.
var freeingRemovals = []string{work.RemovedDiscarded, "UNKNOWN_TO_DAEMON"}

type agentLeft struct {
	AgentID string `json:"agentId"`
	itemNamed
	Reason      string `json:"reason"`
	OccurredAt  string `json:"occurredAt"`
	DiscardedBy string `json:"discardedBy"`
}

func (c capacityOpened) Qualify(ctx context.Context, q *store.Queries, name string, f eventstream.Frame) ([]Trigger, error) {
	if on, err := (agentconfig.Service{D: c.d}).QueueOn(ctx); on || err != nil {
		return nil, err // with the queue on, it sees the place itself
	}
	if !slices.Contains(WaitPublishers, f.Publisher) {
		return nil, fmt.Errorf("an %s published by %q, not by qits-workspaces, is not read", name, f.Publisher)
	}
	var left agentLeft
	if err := f.Decode(&left); err != nil {
		return nil, err
	}
	removed := name == "AgentRemoved"
	if blank(left.AgentID) || left.itemNamed.named() == "" || removed && !slices.Contains(freeingRemovals, left.Reason) {
		return nil, nil
	}
	if n, err := q.CountDeskTriggerLinesOfItem(ctx, store.CountDeskTriggerLinesOfItemParams{Source: c.ID(),
		ItemID: &left.AgentID}); err != nil || n > 0 {
		return nil, err
	}
	e, known, err := left.itemNamed.find(ctx, q)
	if err != nil {
		return nil, err
	}
	if !known {
		c.d.Log.Warn("an agent left a work item this service does not know, so no slot is offered for it", "event", name,
			"agent", left.AgentID, "names", left.itemNamed.named())
		return nil, nil
	}
	// A discarded agent is taken off its item, maybe before this (qits-5394).
	discarded := removed && left.Reason == work.RemovedDiscarded
	if e.Blocked || !discarded && (e.Assignee == nil || blank(*e.Assignee)) {
		return nil, nil
	}
	p, err := q.GetProject(ctx, e.ProjectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if desk, err := deskProject(ctx, q); err != nil || desk == nil {
		return nil, err
	}
	r, err := work.Service{D: c.d}.Slots(ctx, p.ID, "")
	if err != nil || !r.Open() {
		return nil, err
	}
	id, err := eventID(f)
	if err != nil {
		return nil, err
	}
	ref := e.ID
	if p.Slug != "" && e.Number >= 1 {
		ref = p.Slug + "-" + strconv.FormatInt(e.Number, 10)
	}
	how, principal := "its agent is done", ""
	if removed {
		how, principal = "its agent was removed ("+oneLine(left.Reason, detailMax)+")", strings.TrimSpace(left.DiscardedBy)
	} else if e.Status == lifecycle.Dropped {
		if principal, err = droppedBy(ctx, q, e); err != nil {
			return nil, err
		}
	}
	cause := principal
	if cause == "" {
		cause = "agent " + id8(left.AgentID)
	}
	return []Trigger{{ProjectID: p.ID, ItemRef: ref, ItemID: left.AgentID, Cause: cause, Label: how + "; " + r.RunningText(),
		EventID: id, OccurredAt: occurred(left.OccurredAt, f), Principal: principal}}, nil
}

// droppedBy is who made the item's last change.
func droppedBy(ctx context.Context, q *store.Queries, e store.Entity) (string, error) {
	history, err := q.ListAuditOfEntity(ctx, store.ListAuditOfEntityParams{EntityType: e.Archetype, EntityID: e.ID})
	if err != nil || len(history) == 0 {
		return "", err
	}
	return strings.TrimSpace(text(history[0].ChangedBy)), nil
}

// Resolved drops every line once the project's slots are known and no
// longer open; an unknown reading keeps them.
func (c capacityOpened) Resolved(ctx context.Context, projectID string, lines []store.DeskTriggerEvent) map[string]bool {
	if len(lines) == 0 || c.d.Dispatch == nil {
		return nil
	}
	r, err := work.Service{D: c.d}.Slots(ctx, projectID, "")
	if err != nil || !r.Known() || r.Open() {
		return nil
	}
	out := map[string]bool{}
	for _, l := range lines {
		out[l.ID] = true
	}
	return out
}

func (capacityOpened) Render(events []store.DeskTriggerEvent) []string {
	return each(events, func(e store.DeskTriggerEvent) string {
		return "Slot opened; your brief says what may get an agent of its own: " + e.ItemRef + bracketed(text(e.Label))
	})
}
