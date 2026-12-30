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

// The events of the nodes control service that the target-connectivity source
// reads (nodes-144).
const (
	NameNodeLost               = "NodeLost"
	NameNodeBack               = "NodeBack"
	NameNodeMaintenanceStarted = "NodeMaintenanceStarted"
	NameNodeMaintenanceEnded   = "NodeMaintenanceEnded"
)

// calledSince: a node whose last contact is that much later than the loss the
// desk was told of has called in between, so its loss is another one.
const calledSince = 10 * time.Minute

// A node that comes and goes is told of at once the first time, there and back; then
// at most once in flapsWithin, with how often it did in flapsCounted.
const (
	flapsWithin  = 30 * time.Minute
	flapsCounted = time.Hour
)

// Whether a node is there, as the causes have it.
const (
	stateConnected    = "CONNECTED"
	stateDisconnected = "DISCONNECTED"
)

// The causes the source stores: they are also its memory across a restart
// (lastLine), so their start is fixed.
const (
	connectionCause  = "connection "
	maintenanceCause = "maintenance "
	// nodesCause follows either of them. The lines of qits-system's events, which
	// were read until qits-6007, are without it.
	nodesCause   = "(nodes) "
	untilCleared = "cleared"
)

// nodeConnectivity: a node came online or went offline, or went into or out of
// maintenance. One line per event of the nodes control service, about the
// platform's own project: the nodes are the whole platform's, and there is one
// desk (qits-5058). item_ref is the node's name (its id when it has none),
// item_id its id. The source keeps the id it had with qits-system's targets,
// under which its lines are stored.
//
//   - A node that is lost while it is in maintenance reads "offline since
//     17:02Z: in maintenance ("kernel upgrade", until 18:00Z), not an outage".
//     One after the window's until, or after its end, is an outage like any
//     other.
//   - A maintenance start or end is a line of its own; an end while the node is
//     offline says it is still offline: an outage.
//
// What the source remembers of each node (whether it is there, and its
// maintenance) it reads off the events, in memory. A node it has heard nothing
// of since a start is read from its own newest line about the node (their
// causes), so a restart does not forget a maintenance.
//
// Only the latest line about a node holds in a window (Java
// supersedesOlderLinesOfItsItem): a flap, or a start followed by the
// loss it explains, leaves the last word.
type nodeConnectivity struct {
	d *app.Deps

	mu    sync.Mutex
	nodes map[string]*nodeState // by id
}

// nodeState is what the source knows of one node.
type nodeState struct {
	// told is whether it is there, as the desk knows it, since when it was told as
	// offline or online; "" unknown.
	told  string
	since time.Time
	// maintenance is the active one, nil for none.
	maintenance *maintenance
	// entered: the last line about its maintenance was a start; "" unknown.
	entered string
	// read: the source's own lines were read.
	read bool
	// frame is the last frame applied; before what was known ahead of it,
	// so an event offered again reads the same.
	frame  string
	before *nodeState
}

// The values of nodeState.entered.
const (
	entered = "entered"
	left    = "left"
)

// maintenance is a node's active maintenance.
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

func newNodeConnectivity(d *app.Deps) *nodeConnectivity {
	return &nodeConnectivity{d: d, nodes: map[string]*nodeState{}}
}

func (*nodeConnectivity) ID() string            { return "target-connectivity" }
func (*nodeConnectivity) Order() int            { return 58 }
func (*nodeConnectivity) RequestedByDesk() bool { return false }
func (*nodeConnectivity) Names() []string {
	return []string{NameNodeLost, NameNodeBack, NameNodeMaintenanceStarted, NameNodeMaintenanceEnded}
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

// change is what an event says of a node: that it is there or not, a
// maintenance that starts, or one that ended.
type change struct {
	id, name string
	at       time.Time // of the event
	// state is whether it is there, since when, and told the maintenance that
	// the event has beside it.
	state string
	since time.Time
	told  *maintenance
	// started, or endedBy with ended.
	started *maintenance
	detail  []string
	ended   bool
	endedBy string
}

func (c *nodeConnectivity) Qualify(ctx context.Context, q *store.Queries, name string, f eventstream.Frame) ([]Trigger, error) {
	e, err := changeOf(name, f)
	if err != nil || e.id == "" {
		return nil, err
	}
	// One at a time, the reads included: the listener offers them so.
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.state(e.id, f.ID)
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
	case NameNodeLost:
		var n nodeLost
		err = f.Decode(&n)
		e = change{id: n.NodeID, name: n.NodeName, state: stateDisconnected, since: occurred(n.LastContactAt, f), told: n.Maintenance.active()}
	case NameNodeBack:
		var n nodeBack
		err = f.Decode(&n)
		e = change{id: n.NodeID, name: n.NodeName, state: stateConnected, since: occurred(n.BackAt, f), told: n.Maintenance.active()}
	case NameNodeMaintenanceStarted:
		var n nodeMaintenanceStarted
		err = f.Decode(&n)
		e = change{id: n.NodeID, name: n.NodeName, started: maintenanceUntil(n.Until, n.Reason)}
		e.detail = startDetail(n.Reason, n.StartedBy,
			map[string]string{"stop": "its containers are stopped", "keep": "its containers run on"}[strings.TrimSpace(n.Containers)])
	case NameNodeMaintenanceEnded:
		var n nodeMaintenanceEnded
		err = f.Decode(&n)
		e = change{id: n.NodeID, name: n.NodeName, ended: true, endedBy: strings.TrimSpace(n.EndedBy)}
	}
	if err != nil {
		return change{}, err
	}
	e.at, e.id, e.name = f.OccurredAt, strings.TrimSpace(e.id), strings.TrimSpace(e.name)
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

func startDetail(reason, by, more string) (out []string) {
	if reason = oneLine(reason, detailMax); reason != "" {
		out = append(out, quoted(reason, detailMax))
	}
	who := "scheduled"
	if by = strings.TrimSpace(by); by != "" {
		who = "by " + nameOf(by)
	}
	out = append(out, who)
	if more != "" {
		out = append(out, more)
	}
	return out
}

// state is the node's state, which the frame updates. An event offered again
// reads what was known before its first reading.
func (c *nodeConnectivity) state(id, frame string) *nodeState {
	s := c.nodes[id]
	if s == nil {
		s = &nodeState{}
		c.nodes[id] = s
	}
	if s.frame == frame && s.before != nil {
		*s = *s.before
	}
	prior := *s
	prior.before, prior.frame = nil, ""
	s.before, s.frame = &prior, frame
	return s
}

// recall reads from the source's own lines what a restart has forgotten.
func (c *nodeConnectivity) recall(ctx context.Context, q *store.Queries, s *nodeState, e change) error {
	if s.read {
		return nil
	}
	cause, _, err := c.lastLine(ctx, q, e, maintenanceCause)
	if err != nil {
		return err
	}
	state, since, err := c.lastLine(ctx, q, e, connectionCause)
	if err != nil {
		return err
	}
	s.read = true
	switch {
	case strings.HasPrefix(cause, "until "):
		s.maintenance, s.entered = parseMaintenance(cause), entered
	case cause != "":
		s.entered = left
	}
	s.told, s.since = state, since
	return nil
}

// connected is the line of a node that is lost or back; "" when the desk knows
// it already.
func (c *nodeConnectivity) connected(s *nodeState, e change) (string, string) {
	was := s.told
	s.told, s.maintenance = e.state, e.told
	lost := e.state == stateDisconnected
	if lost && was == stateDisconnected && e.since.Sub(s.since) > calledSince {
		was = stateConnected // it called long after the desk was told that it is offline
	}
	// Anything else that a line of old has is a state in which it was there.
	if was != "" && (was == stateDisconnected) == lost {
		return "", ""
	}
	s.since = e.since
	ref, inWindow := c.d.Clock(), s.maintenance.activeAt(e.at)
	label := "online since " + clock(e.since, ref)
	switch {
	case lost && inWindow:
		label = "offline since " + clock(e.since, ref) + ": " + inMaintenance(s.maintenance, ref) + ", not an outage"
	case lost:
		label = "offline since " + clock(e.since, ref) + " (switched off, asleep or cut off)"
	case inWindow:
		label += ": " + inMaintenance(s.maintenance, ref) + ", getting no new containers"
	}
	return label, connectionCause + nodesCause + e.state
}

// started is the line of a maintenance start.
func (c *nodeConnectivity) started(s *nodeState, e change) (string, string) {
	m := e.started
	s.maintenance, s.entered = m, entered
	label, until := "entered maintenance until cleared by hand", untilCleared
	if m.until != nil {
		label, until = "entered maintenance until "+clock(*m.until, c.d.Clock()), m.until.UTC().Format(time.RFC3339)
	}
	label += " (" + strings.Join(e.detail, "; ") + "): being offline until then is not an outage"
	cause := maintenanceCause + nodesCause + "until " + until
	if m.reason != "" {
		cause += ": " + m.reason
	}
	return label, cause
}

// ended is the line of a maintenance end; one while the node is offline says it
// is an outage from now on. "" when its end was told.
func (c *nodeConnectivity) ended(s *nodeState, e change) (string, string) {
	s.maintenance = nil
	if s.entered == left {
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
	return label, maintenanceCause + nodesCause + "ended (" + how + ")"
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

// lastLine is the source's newest line about the node whose cause starts with
// prefix, older than the event: the rest of its cause, "" for none, and when.
func (c *nodeConnectivity) lastLine(ctx context.Context, q *store.Queries, e change, prefix string) (string, time.Time, error) {
	l, err := q.LatestDeskTriggerLineOfItem(ctx, store.LatestDeskTriggerLineOfItemParams{Source: c.ID(), ItemID: &e.id, Cause: prefix, Before: e.at})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", time.Time{}, nil
	}
	if err != nil {
		return "", time.Time{}, err
	}
	return strings.TrimPrefix(strings.TrimPrefix(text(l.Cause), prefix), nodesCause), l.OccurredAt, nil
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

// Resolved keeps the newest line about each node and drops the older
// ones in the window (Java supersedesOlderLinesOfItsItem).
func (c *nodeConnectivity) Resolved(_ context.Context, _ string, lines []store.DeskTriggerEvent) map[string]bool {
	if len(lines) == 0 {
		return nil
	}
	out := map[string]bool{}
	for i, l := range lines {
		for j, o := range lines {
			same := text(l.ItemID) == text(o.ItemID) && (l.ItemID != nil || l.ItemRef == o.ItemRef)
			if same && (o.OccurredAt.After(l.OccurredAt) || o.OccurredAt.Equal(l.OccurredAt) && j > i) {
				out[l.ID] = true
			}
		}
	}
	return out
}

// Render is "Node <node> <label>".
func (*nodeConnectivity) Render(events []store.DeskTriggerEvent) []string {
	return each(events, func(e store.DeskTriggerEvent) string {
		return strings.TrimSpace("Node " + e.ItemRef + " " + text(e.Label))
	})
}
