package desktriggers

import (
	"context"
	"errors"
	"fmt"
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
// (nodes-144). A node and a target are the same machine when they have the same
// id or the same name. Two nodes, or two targets, never are: a name can pass to another one.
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

// systemSilent is how long a word of qits-system about a machine stands
// against a newer one of the nodes control service. After it the newer one holds: qits-system,
// or its runner there, may be gone for good.
const systemSilent = 10 * time.Minute

// A machine that comes and goes is told of at once the first time, there and back; then
// at most once in flapsWithin, with how often it did in flapsCounted.
const (
	flapsWithin  = 30 * time.Minute
	flapsCounted = time.Hour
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
	// nodesCause follows either of them in a line of the nodes control service.
	nodesCause   = "(nodes) "
	untilCleared = "cleared"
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
//     that is a line. But a word of qits-system older than systemSilent does not stand
//     against a newer one of the nodes control service, and a node that called after the
//     desk was told of it as offline, and is lost again, is a line.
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

	mu       sync.Mutex
	machines []*targetState
}

// targetState is what the source knows of one machine, of each service.
type targetState struct {
	// ids and names are those of the node and the target; "" for one not heard of.
	ids, names [sayers]string
	// states are the connection states that each said last, and saidAt when; "" unknown.
	states [sayers]string
	saidAt [sayers]time.Time
	// told is the connection state as the desk knows it, since when it was told as
	// offline or online; "" unknown.
	told  string
	since time.Time
	// maintenances are the active ones, nil for none, and maintainedAt when each was said.
	maintenances [sayers]*maintenance
	maintainedAt [sayers]time.Time
	// entered: the last line about its maintenance was a start; "" unknown.
	entered string
	// read: the source's own lines were read.
	read bool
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

// stands: what the other service said at that time counts beside e.
func (e change) stands(said time.Time) bool {
	return e.from == bySystem || e.at.Sub(said) <= systemSilent
}

// otherMaintenance is the other service's one that holds beside e, nil for none.
func (s *targetState) otherMaintenance(e change) *maintenance {
	if m := s.maintenances[e.from.other()]; m.activeAt(e.at) && e.stands(s.maintainedAt[e.from.other()]) {
		return m
	}
	return nil
}

// maintenanceAt is a maintenance that holds at e, nil for none.
func (s *targetState) maintenanceAt(e change) *maintenance {
	own, other := s.maintenances[e.from], s.otherMaintenance(e)
	if !own.activeAt(e.at) || other != nil && other.later(own) {
		return other
	}
	return own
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
	return &targetConnectivity{d: d}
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
	s := c.state(e, f.ID)
	if err := c.recall(ctx, q, s, e); err != nil {
		return nil, err
	}
	var label, cause string
	switch {
	case e.started != nil:
		label, cause = c.started(s, e)
	case e.ended:
		label, cause = c.ended(s, e)
	default:
		label, cause = c.connected(s, e)
	}
	if label == "" {
		return nil, nil
	}
	if strings.HasPrefix(cause, connectionCause) {
		n, err := q.CountDeskTriggerChangesOfItem(ctx, store.CountDeskTriggerChangesOfItemParams{Source: c.ID(), ItemID: &e.id, ItemRef: e.name,
			Cause: connectionCause, After: e.at.Add(-flapsCounted), Before: e.at})
		if err != nil {
			return nil, err
		}
		if n >= 2 {
			label += fmt.Sprintf(" (it went or came back %d times within an hour)", n+1)
		}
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

// machine is the one that e is about: by the id, else by the name that the
// other service has for it.
func (c *targetConnectivity) machine(e change) *targetState {
	other := e.from.other()
	var byID, byName *targetState
	for _, s := range c.machines {
		switch {
		case s.ids[e.from] == e.id:
			return s
		case s.ids[e.from] != "":
		case s.ids[other] == e.id:
			byID = s
		case s.names[other] == e.name:
			byName = s
		}
	}
	if byID != nil {
		return byID
	}
	if byName == nil {
		byName = &targetState{}
		c.machines = append(c.machines, byName)
	}
	return byName
}

// state is the machine's state, which the frame updates. An event offered again
// reads what was known before its first reading.
func (c *targetConnectivity) state(e change, frame string) *targetState {
	s := c.machine(e)
	if s.frame == frame && s.before != nil {
		*s = *s.before
	}
	prior := *s
	prior.before, prior.frame = nil, ""
	s.ids[e.from], s.names[e.from] = e.id, e.name
	// What is known without an id would make it another machine the next time.
	prior.ids, prior.names = s.ids, s.names
	s.before, s.frame = &prior, frame
	return s
}

// recall reads from the source's own lines what a restart has forgotten, and
// which service said it.
func (c *targetConnectivity) recall(ctx context.Context, q *store.Queries, s *targetState, e change) error {
	if s.read {
		return nil
	}
	from, cause, at, err := c.lastLine(ctx, q, e, maintenanceCause)
	if err != nil {
		return err
	}
	fromState, state, since, err := c.lastLine(ctx, q, e, connectionCause)
	if err != nil {
		return err
	}
	s.read = true
	switch {
	case strings.HasPrefix(cause, "until "):
		s.maintenances[from], s.maintainedAt[from], s.entered = parseMaintenance(cause), at, entered
	case cause != "":
		s.entered = left
	}
	s.told, s.since = state, since
	if state != "" {
		s.states[fromState], s.saidAt[fromState] = state, since
	}
	return nil
}

// connected is the line of a connection change, if it is a flip of
// whether the target is reachable (Java Target.reachable): online or
// upgrading against offline. "" is no line.
func (c *targetConnectivity) connected(s *targetState, e change) (string, string) {
	was, now, other := s.told, e.state, e.from.other()
	s.states[e.from], s.saidAt[e.from] = e.state, e.at
	if e.toldKnown {
		s.maintenances[e.from], s.maintainedAt[e.from] = e.told, e.at
	}
	if s.states[other] == stateDisconnected && e.stands(s.saidAt[other]) {
		now = stateDisconnected
	}
	if e.from == byNodes && e.state == stateDisconnected && was == stateDisconnected && e.since.Sub(s.since) > systemSilent {
		was = stateConnected // it called long after the desk was told that it is offline
	}
	s.told = now
	reachable := now != stateDisconnected
	switch {
	case was == "" && now == stateUpgrading:
		// Nothing known: an upgrade most likely follows CONNECTED.
		return "", ""
	case was != "" && (was != stateDisconnected) == reachable:
		return "", ""
	}
	s.since = e.since
	m, ref := s.maintenanceAt(e), c.d.Clock()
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
		if e.from == byNodes && m == nil {
			label += " (switched off, asleep or cut off)"
		}
		if m != nil {
			label += ": " + inMaintenance(m, ref) + ", not an outage"
		}
	}
	return label, e.cause(connectionCause) + now
}

// cause is the start of a line's cause: which service said it.
func (e change) cause(of string) string {
	if e.from == byNodes {
		return of + nodesCause
	}
	return of
}

// started is the line of a maintenance start; "" when the desk knows of one
// that ends no earlier.
func (c *targetConnectivity) started(s *targetState, e change) (string, string) {
	m, known := e.started, s.otherMaintenance(e)
	s.maintenances[e.from], s.maintainedAt[e.from] = m, e.at
	if known != nil && !m.later(known) {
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
	cause := e.cause(maintenanceCause) + "until " + until
	if m.reason != "" {
		cause += ": " + m.reason
	}
	return label, cause
}

// ended is the line of a maintenance end; one while the target is offline
// says it is an outage from now on. "" when the other service has a
// maintenance still, or its end was told.
func (c *targetConnectivity) ended(s *targetState, e change) (string, string) {
	s.maintenances[e.from], s.maintainedAt[e.from] = nil, e.at
	if s.otherMaintenance(e) != nil || s.entered == left {
		return "", ""
	}
	s.entered = left
	how := "time ran out"
	if e.endedBy != "" {
		how = "ended by " + nameOf(e.endedBy)
	}
	label := "left maintenance (" + how + ")"
	if s.told == stateDisconnected {
		label += " and is still offline"
		if !s.since.IsZero() {
			label += " since " + clock(s.since, c.d.Clock())
		}
		label += ": an outage"
	}
	return label, e.cause(maintenanceCause) + "ended (" + how + ")"
}

// parseMaintenance reads the end of a start's cause, "until
// <RFC 3339|cleared>[: <reason>]"; nil for any other.
func parseMaintenance(cause string) *maintenance {
	rest, ok := strings.CutPrefix(cause, "until ")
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

// lastLine is the source's newest line about the machine whose cause starts
// with prefix, older than the event: who said it, the rest of its cause, "" for none, and when. A
// line that has only the name counts when the other service said it.
func (c *targetConnectivity) lastLine(ctx context.Context, q *store.Queries, e change, prefix string) (sayer, string, time.Time, error) {
	l, err := q.LatestDeskTriggerLineOfItem(ctx, store.LatestDeskTriggerLineOfItemParams{Source: c.ID(), ItemID: &e.id, ItemRef: e.name,
		Cause: prefix, OfNodes: e.from == bySystem, NodesCause: prefix + nodesCause, Before: e.at})
	if errors.Is(err, pgx.ErrNoRows) {
		return bySystem, "", time.Time{}, nil
	}
	if err != nil {
		return bySystem, "", time.Time{}, err
	}
	rest := strings.TrimPrefix(text(l.Cause), prefix)
	if of, ok := strings.CutPrefix(rest, nodesCause); ok {
		return byNodes, of, l.OccurredAt, nil
	}
	return bySystem, rest, l.OccurredAt, nil
}

// ofNodes: the nodes control service said the line.
func ofNodes(l store.DeskTriggerEvent) bool {
	return strings.HasPrefix(text(l.Cause), connectionCause+nodesCause) || strings.HasPrefix(text(l.Cause), maintenanceCause+nodesCause)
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
			same := text(l.ItemID) == text(o.ItemID) && (l.ItemID != nil || l.ItemRef == o.ItemRef) ||
				l.ItemRef == o.ItemRef && ofNodes(l) != ofNodes(o)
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
