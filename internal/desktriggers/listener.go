package desktriggers

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	eventstream "qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-integrations-golib/ids"

	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// Listener is the bus side (Java DeskTriggerListener): each event goes to
// every source that reads it, and what they find is admitted into the
// open window of the platform's desk, whichever project it is about
// (qits-5058). It starts at the head of the log: a desk is not
// told about last month.
func (s *Service) Listener() eventstream.Listener {
	var names []string
	for _, src := range s.Sources {
		for _, n := range src.Names() {
			if !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
	}
	return eventstream.Listener{ConsumerID: ConsumerID, Names: names, Handle: func(ctx context.Context, _ pgx.Tx, f eventstream.Frame) error {
		return s.OnFrame(ctx, f)
	}}
}

// OnFrame admits what the sources find in one event. A source that cannot
// read it is warned about and contributes nothing; a window that cannot be
// written fails the event, so it is offered again (a repeat is one line).
func (s *Service) OnFrame(ctx context.Context, f eventstream.Frame) error {
	now := s.D.Clock()
	for _, src := range s.Sources {
		if !slices.Contains(src.Names(), f.Name) {
			continue
		}
		triggers, err := src.Qualify(ctx, s.q(), f.Name, f)
		if err != nil {
			s.D.Log.Warn("a desk trigger source could not read an event", "event", f.Name, "id", f.ID, "source", src.ID(),
				"error", err)
			continue
		}
		if err := s.admitAll(ctx, src, triggers, now); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) admitAll(ctx context.Context, src Source, triggers []Trigger, now time.Time) error {
	for _, t := range triggers {
		admitted, ok, err := s.admissible(ctx, src, t)
		if err != nil {
			return err
		}
		if ok {
			if _, err := s.admit(ctx, src, admitted, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// deskProject is the project whose delivery desk is the platform's; nil while
// there is none, or its delivery is off.
func deskProject(ctx context.Context, q *store.Queries) (*store.Project, error) {
	p, err := q.GetProjectBySlug(ctx, caller.PlatformProject)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !p.DeliveryEnabled {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// admissible applies the drops (Java DeskTriggerListener.admissible): a
// project this service does not know; unless a session asked for it, every
// trigger while the platform's delivery is off, and what the desk caused
// itself. The trigger it answers names its project by id, and the one whose
// desk is told: the platform's, or the asker's own for what it asked for.
func (s *Service) admissible(ctx context.Context, src Source, t Trigger) (Trigger, bool, error) {
	q := s.q()
	p, err := project(ctx, q, t.ProjectID)
	if err != nil || p == nil {
		if p == nil && err == nil {
			s.D.Log.Debug("a desk trigger names no known project; dropped", "source", src.ID(), "item", t.ItemRef)
		}
		return t, false, err
	}
	t.ProjectID = p.ID
	if src.RequestedByDesk() {
		t.deskProjectID = p.ID
		return t, true, nil
	}
	to, err := deskProject(ctx, q)
	if err != nil {
		return t, false, err
	}
	if to == nil {
		s.D.Log.Debug("a desk trigger while the platform's desk has delivery off; dropped", "source", src.ID(), "item", t.ItemRef)
		return t, false, nil
	}
	t.deskProjectID = to.ID
	desk, err := q.GetFrontDesk(ctx, to.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, true, nil
	}
	if err != nil {
		return t, false, err
	}
	if t.Principal != "" && slices.Contains([]string{text(desk.DeliveryTokenSubject), text(desk.SessionTokenSubject),
		text(desk.TokenSubject)}, t.Principal) {
		s.D.Log.Debug("a desk trigger the desk caused itself; dropped", "source", src.ID(), "item", t.ItemRef)
		return t, false, nil
	}
	if t.Principal != "" {
		// The desk that runs in qits-workspaces has a token of its own (qits-4854).
		a, err := q.FindRunnerAgentBySubject(ctx, store.FindRunnerAgentBySubjectParams{ProjectID: to.ID, TokenSubject: t.Principal})
		if err == nil && a.Name == "desk" {
			s.D.Log.Debug("a desk trigger the desk caused itself; dropped", "source", src.ID(), "item", t.ItemRef)
			return t, false, nil
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return t, false, err
		}
	}
	return t, true, nil
}

// admit puts the trigger into its desk's open window. What it stores
// of the event's text, which a desk will read, is cleaned first: the item,
// the cause and the label on one line without control characters and at
// most lineMax characters; the turn of a wait the desk declared keeps its
// lines and is cut at turnMax. Java stores them as they came.
//
// It puts the trigger into its desk's open window, opening one that
// closes after Window when there is none (Java DeskTriggerWindows.admit). A
// window's close is set once and never pushed back; a trigger the desk asked
// for brings it forward to now. A repeat is one line, and a line some
// earlier window holds is not admitted again: the window opened for it is
// removed. It answers the window the line is in, "" for none.
func (s *Service) admit(ctx context.Context, src Source, t Trigger, now time.Time) (string, error) {
	at := now.UTC().Truncate(time.Microsecond)
	windowOf := t.deskProjectID
	if windowOf == "" {
		windowOf = t.ProjectID
	}
	var windowID string
	err := s.inTx(ctx, func(q *store.Queries) error {
		id, err := q.LockOpenDeskTriggerWindow(ctx, windowOf)
		opened := false
		if errors.Is(err, pgx.ErrNoRows) {
			n, err := q.OpenDeskTriggerWindow(ctx, store.OpenDeskTriggerWindowParams{ID: ids.New().String(),
				ProjectID: windowOf, OpenedAt: at, ClosesAt: at.Add(s.Window)})
			if err != nil {
				return err
			}
			opened = n == 1
			id, err = q.LockOpenDeskTriggerWindow(ctx, windowOf)
			if err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		when := t.OccurredAt
		if when.IsZero() {
			when = at
		}
		label := oneLine(t.Label, lineMax)
		if src.RequestedByDesk() {
			label = block(t.Label, turnMax)
		}
		n, err := q.AdmitDeskTriggerEvent(ctx, store.AdmitDeskTriggerEventParams{ID: ids.New().String(), WindowID: id,
			Source: src.ID(), ItemRef: oneLine(t.ItemRef, lineMax), ItemID: optional(t.ItemID), Label: optional(label),
			Cause: optional(oneLine(t.Cause, lineMax)), CommentID: optional(t.CommentID), EventID: t.EventID,
			OccurredAt: when.UTC().Truncate(time.Microsecond), AdmittedAt: at, ProjectID: &t.ProjectID})
		if err != nil {
			return err
		}
		if n == 0 && opened {
			return q.DeleteDeskTriggerWindow(ctx, id)
		}
		if src.RequestedByDesk() {
			if err := q.BringDeskTriggerWindowForward(ctx, store.BringDeskTriggerWindowForwardParams{ID: id, At: at}); err != nil {
				return err
			}
		}
		windowID = id
		return nil
	})
	if err != nil {
		return "", err
	}
	return windowID, nil
}
