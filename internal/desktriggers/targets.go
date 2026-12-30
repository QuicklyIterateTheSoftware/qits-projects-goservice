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

// The events of the nodes control service that say the same of a node
// (nodes-144). A node and a target are the same machine when they
// have the same id or the same name: either can have changed on one side.
const (
	NameNodeLost               = "NodeLost"
	NameNodeBack               = "NodeBack"
	NameNodeMaintenanceStarted = "NodeMaintenanceStarted"
	NameNodeMaintenanceEnded   = "NodeMaintenanceEnded"
)

// sayer is a service that tells of the machines. Both are heard until
// qits-system is gone.
type sayer int

const (
	bySystem sayer = iota
	byNodes
	sayers
)

func (s sayer) other() sayer { return 1 - s }

// sameEnd is how far apart two services may have the end of the same
// maintenance.
const sameEnd = 2 * time.Minute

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
// maintenance windows, qits-3705). One line per event, about the platform's
// own project: targets are estate-wide, and there is one desk (qits-5058). item_ref is the target's name (its id when it has none),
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
//     17:02Z: in maintenance ("kernel upgrade", until 18:00Z), not an outage".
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
// Two services tell of the same machine (nodes-144): qits-system at once, the
// nodes control service when a node was silent for minutes, and each of its own
// maintenance windows. The desk hears each thing once:
//
//   - A machine is offline while either of them says so, and only a change of
//     that is a line.
//   - A maintenance that starts while the other service has one is a line only
//     when it ends later. The end is a line when neither has one any more.
//
// With only one of them there, all is as with that one alone.
//
// Only the latest line about a target holds in a window (Java
// supersedesOlderLinesOfItsItem): a flap, or a start followed by the
// disconnect it explains, leaves the last word.
type targetConnectivity struct {
	d *app.Deps

	mu      sync.Mutex
	targets map[string]*targetState
}

// targetState is what the source knows of one target, of each service.
type targetState struct {
	// states are the connection states; "" unknown.
	states [sayers]string
	// since is when it was last told offline or online.
	since time.Time
	// maintenances are the active ones, nil for none.
	maintenances [sayers]*maintenance
	// carried is the maintenance that the source's own newest line has, when it
	// was read after a restart: either service may have told it.
	carried *maintenance
	read    bool
	// entered: the last line about its maintenance was a start; "" unknown.
	entered string
	// remembered is the connection state that was told last, by the source's own
	// line, while neither service has said anything since a restart.
	remembered string
	// frame is the last frame applied; before what was known ahead of it,
	// so an event offered again reads the same.
	frame  string
	before *targetState
}

// The values of targetState.entered.
const (
	entered = "entered"
	left    = "left"
)

// connection is the state that the desk is told: offline while either service
// says so; "" while nothing is known.
func (s *targetState) connection() string {
	out := ""
	for _, state := range s.states {
		if state == stateDisconnected {
			return state
		}
		if out == "" {
			out = state
		}
	}
	return out
}

// maintenanceAt is a maintenance that holds at t, nil for none.
func (s *targetState) maintenanceAt(t time.Time) *maintenance {
	var out *maintenance
	for _, m := range []*maintenance{s.maintenances[bySystem], s.maintenances[byNodes], s.carried} {
		if m.activeAt(t) && (out == nil || m.later(out)) {
			out = m
		}
	}
	return out
}

// maintenance is a target's active maintenance.
type maintenance struct {
	// reason is as it was given; only a label quotes it.
	reason string
	// until is nil when only a person ends it.
	until *time.Time
}

// activeAt: the maintenance still holds at t.
func (m *maintenance) activeAt(t time.Time) bool {
	return m != nil && (m.until == nil || t.Before(*m.until))
}

// later: m ends later than o, by more than two services may differ.
func (m *maintenance) later(o *maintenance) bool {
	if m.until == nil || o.until == nil {
		return m.until == nil && o.until != nil
	}
	return m.until.Sub(*o.until) > sameEnd
}

func newTargetConnectivity(d *app.Deps) *targetConnectivity {
	return &targetConnectivity{d: d, targets: map[string]*targetState{}}
}

func (*targetConnectivity) ID() string            { return "target-connectivity" }
func (*targetConnectivity) Order() int            { return 58 }
func (*targetConnectivity) RequestedByDesk() bool { return false }
func (*targetConnectivity) Names() []string {
	return []string{NameTargetConnectionChanged, NameTargetMaintenanceStarted, NameTargetMaintenanceEnded,
		NameNodeLost, NameNodeBack, NameNodeMaintenanceStarted, NameNodeMaintenanceEnded}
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

type nodeMaintenance struct {
	Until  *time.Time `json:"until"`
	Reason string     `json:"reason"`
}

type nodeLost struct {
	NodeID        string           `json:"nodeId"`
	NodeName      string           `json:"nodeName"`
	LastContactAt string           `json:"lastContactAt"`
	Maintenance   *nodeMaintenance `json:"maintenance"`
}

type nodeBack struct {
	NodeID      string           `json:"nodeId"`
	NodeName    string           `json:"nodeName"`
	BackAt      string           `json:"backAt"`
	Maintenance *nodeMaintenance `json:"maintenance"`
}

type nodeMaintenanceStarted struct {
	NodeID     string `json:"nodeId"`
	NodeName   string `json:"nodeName"`
	Until      string `json:"until"`
	Reason     string `json:"reason"`
	Containers string `json:"containers"`
	StartedBy  string `json:"startedBy"`
}

type nodeMaintenanceEnded struct {
	NodeID   string `json:"nodeId"`
	NodeName string `json:"nodeName"`
	EndedBy  string `json:"endedBy"`
}

// change is what an event says of a machine: one of its connection, a
// maintenance that starts, or one that ended.
type change struct {
	from     sayer
	id, name string
	at       time.Time // of the event
	// state is the new connection state, since when it has it, and what the
	// line says more of it.
	state             string
	since             time.Time
	version, upgrades string
	// told is the maintenance that the event has beside the connection.
	told      *maintenance
	toldKnown bool
	// started, or endedBy with ended.
	started *maintenance
	detail  []string
	ended   bool
	endedBy string
}

func (c *targetConnectivity) Qualify(ctx context.Context, q *store.Queries, name string, f eventstream.Frame) ([]Trigger, error) {
	e, err := changeOf(name, f)
	if err != nil || e.id == "" {
		return nil, err
	}
	// One at a time, the reads included: the listener offers them so.
	c.mu.Lock()
	defer c.mu.Unlock()
	before, s := c.state(e, f.ID)
	if err := c.recall(ctx, q, before, s, e); err != nil {
		return nil, err
	}
	var label, cause string
	switch {
	case e.started != nil:
		label, cause = c.started(before, s, e)
	case e.ended:
		label, cause = c.ended(before, s, e)
	default:
		label, cause = c.connected(before, s, e)
	}
	if label == "" {
		return nil, nil
	}
	id, err := eventID(f)
	if err != nil {
		return nil, err
	}
	p, err := deskProject(ctx, q)
	if err != nil || p == nil {
		return nil, err
	}
	return []Trigger{{ProjectID: p.ID, ItemRef: e.name, ItemID: e.id, Cause: cause, Label: label,
		EventID: nameUUID(c.ID() + "|" + id + "|" + p.ID), OccurredAt: e.at}}, nil
}

// changeOf reads an event; one without an id is about nothing.
func changeOf(name string, f eventstream.Frame) (e change, err error) {
	switch name {
	case NameTargetConnectionChanged:
		var t targetConnectionChanged
		err = f.Decode(&t)
		e = change{id: t.TargetID, name: t.TargetName, at: occurred(t.OccurredAt, f), version: t.RunnerVersion, upgrades: t.UpgradingTo}
		e.state, e.since = strings.ToUpper(strings.TrimSpace(text(t.ConnectionState))), e.at
		if e.state != stateConnected && e.state != stateUpgrading && e.state != stateDisconnected {
			e.state = stateDisconnected
			if t.Connected {
				e.state = stateConnected
			}
		}
	case NameNodeLost:
		var n nodeLost
		err = f.Decode(&n)
		e = change{from: byNodes, id: n.NodeID, name: n.NodeName, at: f.OccurredAt, state: stateDisconnected, since: occurred(n.LastContactAt, f),
			told: n.Maintenance.active(), toldKnown: true}
	case NameNodeBack:
		var n nodeBack
		err = f.Decode(&n)
		e = change{from: byNodes, id: n.NodeID, name: n.NodeName, at: f.OccurredAt, state: stateConnected, since: occurred(n.BackAt, f),
			told: n.Maintenance.active(), toldKnown: true}
	case NameTargetMaintenanceStarted:
		var t targetMaintenanceStarted
		err = f.Decode(&t)
		e = change{id: t.TargetID, name: t.TargetName, at: occurred(t.OccurredAt, f), started: maintenanceUntil(t.Until, t.Reason)}
		e.detail = startDetail(t.Reason, strings.ToLower(strings.ReplaceAll(strings.TrimSpace(t.Kind), "_", " ")), t.StartedBy,
			map[string]string{"DRAIN": "running leases drain", "END": "running leases were ended"}[strings.ToUpper(strings.TrimSpace(t.Leases))])
	case NameNodeMaintenanceStarted:
		var n nodeMaintenanceStarted
		err = f.Decode(&n)
		e = change{from: byNodes, id: n.NodeID, name: n.NodeName, at: f.OccurredAt, started: maintenanceUntil(n.Until, n.Reason)}
		who := ""
		if blank(n.StartedBy) {
			who = "scheduled"
		}
		e.detail = startDetail(n.Reason, who, n.StartedBy,
			map[string]string{"stop": "its containers are stopped", "keep": "its containers run on"}[strings.TrimSpace(n.Containers)])
	case NameTargetMaintenanceEnded:
		var t targetMaintenanceEnded
		err = f.Decode(&t)
		e = change{id: t.TargetID, name: t.TargetName, at: occurred(t.OccurredAt, f), ended: true, endedBy: strings.TrimSpace(t.EndedBy)}
	case NameNodeMaintenanceEnded:
		var n nodeMaintenanceEnded
		err = f.Decode(&n)
		e = change{from: byNodes, id: n.NodeID, name: n.NodeName, at: f.OccurredAt, ended: true, endedBy: strings.TrimSpace(n.EndedBy)}
	}
	if err != nil {
		return change{}, err
	}
	e.id, e.name = strings.TrimSpace(e.id), strings.TrimSpace(e.name)
	if e.name == "" {
		e.name = e.id
	}
	return e, nil
}

func (m *nodeMaintenance) active() *maintenance {
	if m == nil {
		return nil
	}
	return &maintenance{reason: oneLine(m.Reason, detailMax), until: m.Until}
}

func maintenanceUntil(until, reason string) *maintenance {
	m := &maintenance{reason: oneLine(reason, detailMax)}
	if u, err := time.Parse(time.RFC3339Nano, until); err == nil {
		m.until = &u
	}
	return m
}

func startDetail(reason, who, by, more string) (out []string) {
	if reason = oneLine(reason, detailMax); reason != "" {
		out = append(out, quoted(reason, detailMax))
	}
	if by = strings.TrimSpace(by); by != "" {
		who = strings.TrimSpace(who + " by " + nameOf(by))
	}
	if who != "" {
		out = append(out, who)
	}
	if more != "" {
		out = append(out, more)
	}
	return out
}

// state is the machine's state as known ahead of frame, and the state the
// frame updates. An event offered again reads what was known before its
// first reading. The machine goes by its id and by its name: its node
// can have another id than its target, or another name.
func (c *targetConnectivity) state(e change, frame string) (before targetState, after *targetState) {
	s := c.targets["id "+e.id]
	if s == nil {
		s = c.targets["name "+e.name]
	}
	if s == nil {
		s = &targetState{}
	}
	c.targets["id "+e.id], c.targets["name "+e.name] = s, s
	if s.frame == frame && s.before != nil {
		*s = *s.before
	}
	prior := *s
	prior.before, prior.frame = nil, ""
	s.before, s.frame = &prior, frame
	return prior, s
}

// recall reads from the source's own lines what a restart has forgotten.
func (c *targetConnectivity) recall(ctx context.Context, q *store.Queries, before targetState, s *targetState, e change) error {
	if before.read {
		return nil
	}
	cause, _, err := c.lastLine(ctx, q, e, maintenanceCause)
	if err != nil {
		return err
	}
	s.read = true
	switch {
	case strings.HasPrefix(cause, maintenanceCause+"until "):
		s.carried, s.entered = parseMaintenance(cause), entered
	case cause != "":
		s.entered = left
	}
	if before.connection() == "" {
		state, since, err := c.lastLine(ctx, q, e, connectionCause)
		if err != nil {
			s.read = false
			return err
		}
		// Whoever told it: the next word of either service replaces it.
		s.remembered, s.since = strings.TrimPrefix(state, connectionCause), since
	}
	return nil
}

// connected is the line of a connection change, if it is a flip of
// whether the target is reachable (Java Target.reachable): online or
// upgrading against offline. "" is no line.
func (c *targetConnectivity) connected(before targetState, s *targetState, e change) (string, string) {
	was := before.connection()
	if was == "" {
		was = s.remembered
	}
	s.states[e.from], s.remembered = e.state, ""
	if e.toldKnown {
		s.maintenances[e.from] = e.told
	}
	now := s.connection()
	reachable := now != stateDisconnected
	switch {
	case was == "" && now == stateUpgrading:
		// Nothing known: an upgrade most likely follows CONNECTED.
		return "", ""
	case was != "" && (was != stateDisconnected) == reachable:
		return "", ""
	}
	s.since = e.since
	m, ref := s.maintenanceAt(e.at), c.d.Clock()
	var label string
	if reachable {
		label = "online"
		if e.state == stateUpgrading {
			label += " (upgrading from " + orUnknown(e.version) + " to " + orUnknown(e.upgrades) + ")"
		}
		label += " since " + clock(e.since, ref)
		if e.state == stateConnected && !blank(e.version) {
			label += " (runner " + strings.TrimSpace(e.version) + ")"
		}
		if m != nil {
			label += ": " + inMaintenance(m, ref) + ", taking no new leases"
		}
	} else {
		label = "offline since " + clock(e.since, ref)
		if from := s.states[e.from.other()]; e.from == byNodes && from != "" && from != stateDisconnected {
			label += " (the agent of its node does not call; the runner of qits-system is still connected)"
		} else if e.from == byNodes && m == nil {
			label += " (switched off, asleep or cut off)"
		}
		if m != nil {
			label += ": " + inMaintenance(m, ref) + ", not an outage"
		}
	}
	return label, connectionCause + now
}

// started is the line of a maintenance start; "" when the desk knows of one
// that ends no earlier.
func (c *targetConnectivity) started(before targetState, s *targetState, e change) (string, string) {
	m := e.started
	known := before.maintenances[e.from.other()]
	if !known.activeAt(e.at) {
		known = s.carried // after a restart: it may be the same service, which tells another end
		if known.activeAt(e.at) && known.later(m) {
			known = nil
		}
	}
	s.maintenances[e.from], s.carried = m, nil
	if known.activeAt(e.at) && !m.later(known) {
		return "", ""
	}
	s.entered = entered
	ref := c.d.Clock()
	label := "entered maintenance until "
	if m.until == nil {
		label += "cleared by hand"
	} else {
		label += clock(*m.until, ref)
	}
	if len(e.detail) > 0 {
		label += " (" + strings.Join(e.detail, "; ") + ")"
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
	return label, cause
}

// ended is the line of a maintenance end; one while the target is offline
// says it is an outage from now on. "" when the other service has a
// maintenance still, or its end was told.
func (c *targetConnectivity) ended(before targetState, s *targetState, e change) (string, string) {
	s.maintenances[e.from], s.carried = nil, nil
	if s.maintenances[e.from.other()].activeAt(e.at) || s.entered == left {
		return "", ""
	}
	s.entered = left
	state := before.connection()
	if state == "" {
		state = s.remembered
	}
	how := "time ran out"
	if e.endedBy != "" {
		how = "ended by " + nameOf(e.endedBy)
	}
	label := "left maintenance (" + how + ")"
	if state == stateDisconnected {
		label += " and is still offline"
		if !s.since.IsZero() {
			label += " since " + clock(s.since, c.d.Clock())
		}
		label += ": an outage"
	}
	return label, maintenanceCause + "ended (" + how + ")"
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
// machine whose cause starts with prefix, older than the event; "" for none.
func (c *targetConnectivity) lastLine(ctx context.Context, q *store.Queries, e change, prefix string) (string, time.Time, error) {
	pattern := prefix + "%"
	l, err := q.LatestDeskTriggerLineOfItem(ctx, store.LatestDeskTriggerLineOfItemParams{Source: c.ID(), ItemID: &e.id, ItemRef: e.name,
		Cause: &pattern, Before: e.at})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", time.Time{}, nil
	}
	if err != nil {
		return "", time.Time{}, err
	}
	return text(l.Cause), l.OccurredAt, nil
}

// inMaintenance is `in maintenance ("kernel upgrade", until 18:00Z)`.
func inMaintenance(m *maintenance, ref time.Time) string {
	var parts []string
	if m.reason != "" {
		parts = append(parts, quoted(m.reason, detailMax))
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
	out := map[string]bool{}
	for i, l := range lines {
		for j, o := range lines {
			same := l.ItemRef == o.ItemRef || text(l.ItemID) != "" && text(l.ItemID) == text(o.ItemID)
			if same && (o.OccurredAt.After(l.OccurredAt) || o.OccurredAt.Equal(l.OccurredAt) && j > i) {
				out[l.ID] = true
			}
		}
	}
	return out
}

// Render is "Target <target> <label>".
func (*targetConnectivity) Render(events []store.DeskTriggerEvent) []string {
	return each(events, func(e store.DeskTriggerEvent) string {
		return strings.TrimSpace("Target " + e.ItemRef + " " + text(e.Label))
	})
}
