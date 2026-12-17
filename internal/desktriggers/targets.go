package desktriggers

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// The events of qits-system the target-connectivity source reads.
const (
	NameTargetConnectionChanged  = "TargetConnectionChanged"
	NameTargetMaintenanceStarted = "TargetMaintenanceStarted"
	NameTargetMaintenanceEnded   = "TargetMaintenanceEnded"
)

// The target's connection states (qits-system's connectionState,
// qits-3630).
const (
	stateConnected    = "CONNECTED"
	stateUpgrading    = "UPGRADING"
	stateDisconnected = "DISCONNECTED"
)

// The causes the source stores: they are also its memory across a restart
// (lastLine), so their start is fixed.
const (
	connectionCause  = "connection "
	maintenanceCause = "maintenance "
	untilCleared     = "cleared"
)

// targetConnectivity: a target came online or went offline, or went into
// or out of maintenance (Java TargetConnectivitySource, qits-3249;
// maintenance windows, qits-3705). One line per event and delivery-enabled
// project: targets are estate-wide, so every such project's desk is told,
// as in Java. item_ref is the target's name (its id when it has none),
// item_id its id.
//
// Java scanned qits-system's target listing on the sweep's clock and
// confirmed a flip on two passes; the desk has no timer of its own here
// (qits-1597), so the source reads qits-system's events instead:
// TargetConnectionChanged, published when a target's connection state
// changes, and TargetMaintenanceStarted and TargetMaintenanceEnded. The
// listing's slots and login are not on the events and are left out.
//
//   - An upgrading runner is online (qits-3630): CONNECTED to UPGRADING and
//     back is no line; a target that comes back UPGRADING reads "online
//     (upgrading from X to Y)".
//   - A disconnect while the target is in maintenance reads "offline since
//     17:02Z: in maintenance (kernel upgrade, until 18:00Z), not an outage".
//     One after the window's until, or after its end, is an outage like any
//     other: "offline since 18:20Z".
//   - A maintenance start or end is a line of its own; an end while the
//     target is offline says it is still offline: an outage.
//
// What the source remembers of each target (its connection state and
// maintenance) it reads off the events, in memory. A target it has heard
// nothing of since a start is read from its own newest line about the
// target (their causes), so a restart neither forgets a maintenance nor
// turns an upgrade's end into a line.
//
// Only the latest line about a target holds in a window (Java
// supersedesOlderLinesOfItsItem): a flap, or a start followed by the
// disconnect it explains, leaves the last word.
type targetConnectivity struct {
	d *app.Deps

	mu      sync.Mutex
	targets map[string]*targetState
}

// targetState is what the source knows of one target.
type targetState struct {
	// state is the connection state; "" unknown.
	state string
	// since is when it took that state.
	since time.Time
	// maintenance is the active maintenance, nil for none; maintenanceKnown
	// whether maintenance is known at all.
	maintenance      *maintenance
	maintenanceKnown bool
	// frame is the last frame applied; before what was known ahead of it,
	// so an event offered again reads the same.
	frame  string
	before *targetState
}

// maintenance is a target's active maintenance.
type maintenance struct {
	reason string
	// until is nil when only a person ends it.
	until *time.Time
}

// activeAt: the maintenance still holds at t.
func (m *maintenance) activeAt(t time.Time) bool {
	return m != nil && (m.until == nil || t.Before(*m.until))
}

func newTargetConnectivity(d *app.Deps) *targetConnectivity {
	return &targetConnectivity{d: d, targets: map[string]*targetState{}}
}

func (*targetConnectivity) ID() string            { return "target-connectivity" }
func (*targetConnectivity) Order() int            { return 58 }
func (*targetConnectivity) RequestedByDesk() bool { return false }
func (*targetConnectivity) Names() []string {
	return []string{NameTargetConnectionChanged, NameTargetMaintenanceStarted, NameTargetMaintenanceEnded}
}

type targetConnectionChanged struct {
	TargetID        string  `json:"targetId"`
	TargetName      string  `json:"targetName"`
	Connected       bool    `json:"connected"`
	ConnectionState *string `json:"connectionState"`
	UpgradingTo     string  `json:"upgradingTo"`
	RunnerVersion   string  `json:"runnerVersion"`
	OccurredAt      string  `json:"occurredAt"`
}

type targetMaintenanceStarted struct {
	TargetID   string `json:"targetId"`
	TargetName string `json:"targetName"`
	Kind       string `json:"kind"`
	Reason     string `json:"reason"`
	StartedAt  string `json:"startedAt"`
	Until      string `json:"until"`
	StartedBy  string `json:"startedBy"`
	Leases     string `json:"leases"`
	ScheduleID string `json:"scheduleId"`
	OccurredAt string `json:"occurredAt"`
}

type targetMaintenanceEnded struct {
	TargetID   string `json:"targetId"`
	TargetName string `json:"targetName"`
	StartedAt  string `json:"startedAt"`
	EndedAt    string `json:"endedAt"`
	EndedBy    string `json:"endedBy"`
	OccurredAt string `json:"occurredAt"`
}

func (c *targetConnectivity) Qualify(ctx context.Context, q *store.Queries, name string, f eventstream.Frame) ([]Trigger, error) {
	var targetID, targetName string
	var label, cause string
	var at time.Time
	var raise bool
	var err error
	switch name {
	case NameTargetConnectionChanged:
		var e targetConnectionChanged
		if err := f.Decode(&e); err != nil {
			return nil, err
		}
		targetID, targetName, at = strings.TrimSpace(e.TargetID), e.TargetName, occurred(e.OccurredAt, f)
		if targetID == "" {
			return nil, nil
		}
		label, cause, raise, err = c.connection(ctx, q, f.ID, targetID, e, at)
	case NameTargetMaintenanceStarted:
		var e targetMaintenanceStarted
		if err := f.Decode(&e); err != nil {
			return nil, err
		}
		targetID, targetName, at = strings.TrimSpace(e.TargetID), e.TargetName, occurred(e.OccurredAt, f)
		if targetID == "" {
			return nil, nil
		}
		label, cause, raise = c.started(f.ID, targetID, e, at)
	case NameTargetMaintenanceEnded:
		var e targetMaintenanceEnded
		if err := f.Decode(&e); err != nil {
			return nil, err
		}
		targetID, targetName, at = strings.TrimSpace(e.TargetID), e.TargetName, occurred(e.OccurredAt, f)
		if targetID == "" {
			return nil, nil
		}
		label, cause, raise, err = c.ended(ctx, q, f.ID, targetID, e, at)
	default:
		return nil, nil
	}
	if err != nil || !raise {
		return nil, err
	}
	id, err := eventID(f)
	if err != nil {
		return nil, err
	}
	projects, err := q.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	ref := strings.TrimSpace(targetName)
	if ref == "" {
		ref = targetID
	}
	var out []Trigger
	for _, p := range projects {
		if !p.DeliveryEnabled {
			continue
		}
		out = append(out, Trigger{ProjectID: p.ID, ItemRef: ref, ItemID: targetID, Cause: cause, Label: label,
			EventID: nameUUID(c.ID() + "|" + id + "|" + p.ID), OccurredAt: at})
	}
	return out, nil
}

// state is the target's state as known ahead of frame, and the state the
// frame updates. An event offered again reads what was known before its
// first reading.
func (c *targetConnectivity) state(targetID, frame string) (before targetState, after *targetState) {
	s := c.targets[targetID]
	if s == nil {
		s = &targetState{}
		c.targets[targetID] = s
	}
	if s.frame == frame && s.before != nil {
		*s = *s.before
	}
	prior := *s
	prior.before, prior.frame = nil, ""
	s.before, s.frame = &prior, frame
	return prior, s
}

// connection is the line of a connection change, if it is a flip of
// whether the target is reachable (Java Target.reachable): online or
// upgrading against offline.
func (c *targetConnectivity) connection(ctx context.Context, q *store.Queries, frame, targetID string,
	e targetConnectionChanged, at time.Time) (string, string, bool, error) {
	now := strings.ToUpper(strings.TrimSpace(text(e.ConnectionState)))
	if now != stateConnected && now != stateUpgrading && now != stateDisconnected {
		now = stateDisconnected
		if e.Connected {
			now = stateConnected
		}
	}
	c.mu.Lock()
	before, s := c.state(targetID, frame)
	s.state, s.since = now, at
	c.mu.Unlock()
	if before.state == "" {
		was, _, err := c.lastLine(ctx, q, targetID, connectionCause, at)
		if err != nil {
			return "", "", false, err
		}
		before.state = strings.TrimPrefix(was, connectionCause)
	}
	reachable := now != stateDisconnected
	switch {
	case before.state == "" && now == stateUpgrading:
		// Nothing known: an upgrade most likely follows CONNECTED.
		return "", "", false, nil
	case before.state != "" && (before.state != stateDisconnected) == reachable:
		return "", "", false, nil
	}
	m, err := c.maintenanceOf(ctx, q, before, s, targetID, at)
	if err != nil {
		return "", "", false, err
	}
	ref := c.d.Clock()
	var label string
	if reachable {
		label = "online"
		if now == stateUpgrading {
			label += " (upgrading from " + orUnknown(e.RunnerVersion) + " to " + orUnknown(e.UpgradingTo) + ")"
		}
		label += " since " + clock(at, ref)
		if now == stateConnected && !blank(e.RunnerVersion) {
			label += " (runner " + strings.TrimSpace(e.RunnerVersion) + ")"
		}
		if m.activeAt(at) {
			label += ": " + inMaintenance(m, ref) + ", taking no new leases"
		}
	} else {
		label = "offline since " + clock(at, ref)
		if m.activeAt(at) {
			label += ": " + inMaintenance(m, ref) + ", not an outage"
		}
	}
	return label, connectionCause + now, true, nil
}

// started is the line of a maintenance start.
func (c *targetConnectivity) started(frame, targetID string, e targetMaintenanceStarted, at time.Time) (string, string, bool) {
	m := &maintenance{reason: oneLine(e.Reason, detailMax)}
	if u, err := time.Parse(time.RFC3339Nano, e.Until); err == nil {
		m.until = &u
	}
	c.mu.Lock()
	_, s := c.state(targetID, frame)
	s.maintenance, s.maintenanceKnown = m, true
	c.mu.Unlock()
	ref := c.d.Clock()
	label := "entered maintenance until "
	if m.until == nil {
		label += "cleared by hand"
	} else {
		label += clock(*m.until, ref)
	}
	var detail []string
	if m.reason != "" {
		detail = append(detail, m.reason)
	}
	who := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(e.Kind), "_", " "))
	if by := strings.TrimSpace(e.StartedBy); by != "" {
		who = strings.TrimSpace(who + " by " + by)
	}
	if who != "" {
		detail = append(detail, who)
	}
	switch strings.ToUpper(strings.TrimSpace(e.Leases)) {
	case "DRAIN":
		detail = append(detail, "running leases drain")
	case "END":
		detail = append(detail, "running leases were ended")
	}
	if len(detail) > 0 {
		label += " (" + strings.Join(detail, "; ") + ")"
	}
	label += ": being offline until then is not an outage"
	until := untilCleared
	if m.until != nil {
		until = m.until.UTC().Format(time.RFC3339)
	}
	cause := maintenanceCause + "until " + until
	if m.reason != "" {
		cause += ": " + m.reason
	}
	return label, cause, true
}

// ended is the line of a maintenance end; one while the target is offline
// says it is an outage from now on.
func (c *targetConnectivity) ended(ctx context.Context, q *store.Queries, frame, targetID string,
	e targetMaintenanceEnded, at time.Time) (string, string, bool, error) {
	c.mu.Lock()
	before, s := c.state(targetID, frame)
	s.maintenance, s.maintenanceKnown = nil, true
	c.mu.Unlock()
	state, since := before.state, before.since
	if state == "" {
		was, line, err := c.lastLine(ctx, q, targetID, connectionCause, at)
		if err != nil {
			return "", "", false, err
		}
		state, since = strings.TrimPrefix(was, connectionCause), line
	}
	how := "time ran out"
	if by := strings.TrimSpace(e.EndedBy); by != "" {
		how = "ended by " + by
	}
	label := "left maintenance (" + how + ")"
	if state == stateDisconnected {
		label += " and is still offline"
		if !since.IsZero() {
			label += " since " + clock(since, c.d.Clock())
		}
		label += ": an outage"
	}
	return label, maintenanceCause + "ended (" + how + ")", true, nil
}

// maintenanceOf is the target's maintenance, from memory or else from the
// source's newest maintenance line about it; it is remembered once read.
func (c *targetConnectivity) maintenanceOf(ctx context.Context, q *store.Queries, before targetState, s *targetState,
	targetID string, at time.Time) (*maintenance, error) {
	if before.maintenanceKnown {
		return before.maintenance, nil
	}
	cause, _, err := c.lastLine(ctx, q, targetID, maintenanceCause, at)
	if err != nil {
		return nil, err
	}
	m := parseMaintenance(cause)
	c.mu.Lock()
	if !s.maintenanceKnown {
		s.maintenance, s.maintenanceKnown = m, true
	}
	c.mu.Unlock()
	return m, nil
}

// parseMaintenance reads a start's cause, "maintenance until
// <RFC 3339|cleared>[: <reason>]"; nil for any other.
func parseMaintenance(cause string) *maintenance {
	rest, ok := strings.CutPrefix(cause, maintenanceCause+"until ")
	if !ok {
		return nil
	}
	until, reason, _ := strings.Cut(rest, ": ")
	m := &maintenance{reason: reason}
	if until != untilCleared {
		u, err := time.Parse(time.RFC3339, until)
		if err != nil {
			return nil
		}
		m.until = &u
	}
	return m
}

// lastLine is the cause and the time of the source's newest line about the
// target whose cause starts with prefix, older than before; "" for none.
func (c *targetConnectivity) lastLine(ctx context.Context, q *store.Queries, targetID, prefix string,
	before time.Time) (string, time.Time, error) {
	pattern := prefix + "%"
	l, err := q.LatestDeskTriggerLineOfItem(ctx, store.LatestDeskTriggerLineOfItemParams{Source: c.ID(), ItemID: &targetID,
		Cause: &pattern, Before: before})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", time.Time{}, nil
	}
	if err != nil {
		return "", time.Time{}, err
	}
	return text(l.Cause), l.OccurredAt, nil
}

// inMaintenance is "in maintenance (kernel upgrade, until 18:00Z)".
func inMaintenance(m *maintenance, ref time.Time) string {
	var parts []string
	if m.reason != "" {
		parts = append(parts, m.reason)
	}
	if m.until != nil {
		parts = append(parts, "until "+clock(*m.until, ref))
	} else {
		parts = append(parts, "until cleared by hand")
	}
	return "in maintenance (" + strings.Join(parts, ", ") + ")"
}

// clock is t as "18:00Z", dated "2026-12-17T18:00Z" when more than a day
// from ref (Java TargetConnectivitySource.label).
func clock(t, ref time.Time) string {
	d := t.Sub(ref)
	if d < -24*time.Hour || d > 24*time.Hour {
		return t.UTC().Format("2006-01-02T15:04Z")
	}
	return t.UTC().Format("15:04Z")
}

func orUnknown(s string) string {
	if blank(s) {
		return "?"
	}
	return strings.TrimSpace(s)
}

// Resolved keeps the newest line about each target and drops the older
// ones in the window (Java supersedesOlderLinesOfItsItem).
func (c *targetConnectivity) Resolved(_ context.Context, _ string, lines []store.DeskTriggerEvent) map[string]bool {
	if len(lines) == 0 {
		return nil
	}
	newest := map[string]int{}
	for i, l := range lines {
		key := text(l.ItemID)
		if key == "" {
			key = l.ItemRef
		}
		if j, ok := newest[key]; !ok || !l.OccurredAt.Before(lines[j].OccurredAt) {
			newest[key] = i
		}
	}
	out := map[string]bool{}
	for i, l := range lines {
		key := text(l.ItemID)
		if key == "" {
			key = l.ItemRef
		}
		if newest[key] != i {
			out[l.ID] = true
		}
	}
	return out
}

// Render is Java's: "- <target> <label>".
func (*targetConnectivity) Render(_ string, events []store.DeskTriggerEvent) string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = "- " + e.ItemRef
		if !blank(text(e.Label)) {
			out[i] += " " + *e.Label
		}
	}
	return "Targets that came online or went offline:\n" + strings.Join(out, "\n")
}
