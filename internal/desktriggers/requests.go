package desktriggers

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	eventstream "qits.wohlben.eu/qits-eventstream-golib"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The release request sources read qits-release's events (qits-4031). Java
// read its own tables and raised its lines again on a timer; here only the
// events raise a line, and a line drops once qits-release's read of the
// request no longer bears it out.

// foldCause is "fold <first 8 of the sha>", "fold unknown" for none: a fold
// has no actor, and the phrase can never equal a desk's subject.
func foldCause(sha string) string {
	if blank(sha) {
		return "fold unknown"
	}
	return "fold " + id8(strings.TrimSpace(sha))
}

// foldOf is the sha8 of a "fold <sha8>" cause; "" for any other cause, or
// an unknown fold (Java ApprovalNeededSource.foldOf).
func foldOf(cause *string) string {
	c := text(cause)
	if !strings.HasPrefix(c, "fold ") {
		return ""
	}
	sha8 := strings.TrimSpace(c[len("fold "):])
	if sha8 == "unknown" {
		return ""
	}
	return sha8
}

// onOtherFold: the line names a fold, and the request is on another one.
func onOtherFold(l store.DeskTriggerEvent, r *app.RequestState) bool {
	sha8 := foldOf(l.Cause)
	return sha8 != "" && !strings.HasPrefix(r.MergedSha, sha8)
}

// requestStates reads, once each, the requests the lines name, by their
// qualified id: nil for one qits-release no longer knows, absent for one
// that could not be read.
func requestStates(ctx context.Context, d *app.Deps, projectID string, lines []store.DeskTriggerEvent) map[string]*app.RequestState {
	out := map[string]*app.RequestState{}
	failed := map[string]bool{}
	for _, l := range lines {
		if _, read := out[l.ItemRef]; read || failed[l.ItemRef] {
			continue
		}
		r, err := d.ReleasesOf().RequestState(ctx, projectID, l.ItemRef)
		if err != nil {
			d.Log.Warn("a desk trigger line of a release request is kept: the request could not be read",
				"project", projectID, "request", l.ItemRef, "error", err)
			failed[l.ItemRef] = true
			continue
		}
		out[l.ItemRef] = r
	}
	return out
}

// approvalNeeded: a release request's fold waits on an approval requirement
// the desk may satisfy (Java ApprovalNeededSource, its event half). admits
// already says whether the project lets its desk approve. One line per
// request and requirement.
type approvalNeeded struct{ d *app.Deps }

func (approvalNeeded) ID() string            { return "approval-needed" }
func (approvalNeeded) Order() int            { return 20 }
func (approvalNeeded) Names() []string       { return []string{events.NameApprovalRequirementChanged} }
func (approvalNeeded) RequestedByDesk() bool { return false }

func (approvalNeeded) Qualify(ctx context.Context, q *store.Queries, _ string, f eventstream.Frame) ([]Trigger, error) {
	var c events.ApprovalRequirementChanged
	if err := f.Decode(&c); err != nil {
		return nil, err
	}
	if c.State != "OPEN" || !slices.Contains(c.Admits, "desk") || blank(c.ReleaseRequestQualifiedID) {
		return nil, nil
	}
	p, err := project(ctx, q, c.Named())
	if err != nil || p == nil {
		return nil, err
	}
	id, err := eventID(f)
	if err != nil {
		return nil, err
	}
	label := "waits on " + strings.TrimSpace(c.RequirementID)
	if reason := quoted(c.Reason, detailMax); reason != "" {
		label += ": " + reason
	}
	return []Trigger{{ProjectID: p.ID, ItemRef: c.ReleaseRequestQualifiedID,
		Cause: foldCause(c.MergedSha), Label: label, EventID: id, OccurredAt: occurred(c.ChangedAt, f)}}, nil
}

// requirementOf is the requirement id of the label's "waits on
// <requirement>[: <reason>]" clause; "" when it carries none (Java
// ApprovalNeededSource.requirementOf). The clause Qualify writes starts the label,
// and what follows, the reason, may name any other. Only a line Java stored has a
// title before it: there the last clause after "; " counts. The id ends at
// the ": " separator, so an id containing colons, such as
// "automation:cli-tapes", comes back whole.
func requirementOf(label *string) string {
	l := text(label)
	rest, ok := strings.CutPrefix(l, "waits on ")
	if !ok {
		at := strings.LastIndex(l, "; waits on ")
		if at < 0 {
			return ""
		}
		rest = l[at+len("; waits on "):]
	}
	if colon := strings.Index(rest, ": "); colon >= 0 {
		rest = rest[:colon]
	}
	return strings.TrimSpace(rest)
}

// Resolved drops a line once its request is gone, has left PENDING and
// FOLDED, is on another fold, or no longer has the requirement the line
// names open at its fold. A request that cannot be read keeps its lines.
func (a approvalNeeded) Resolved(ctx context.Context, projectID string, lines []store.DeskTriggerEvent) map[string]bool {
	if len(lines) == 0 {
		return nil
	}
	read := requestStates(ctx, a.d, projectID, lines)
	out := map[string]bool{}
	for _, l := range lines {
		r, ok := read[l.ItemRef]
		if !ok {
			continue
		}
		if r == nil || (r.State != "PENDING" && r.State != "FOLDED") || onOtherFold(l, r) {
			out[l.ID] = true
			continue
		}
		if id := requirementOf(l.Label); id != "" {
			req := r.Requirement(id)
			out[l.ID] = req == nil || req.Satisfied
			continue
		}
		// No requirement named: it holds while any requirement is open.
		out[l.ID] = len(r.Requirements) > 0 && !slices.ContainsFunc(r.Requirements,
			func(req app.RequirementState) bool { return !req.Satisfied })
	}
	return out
}

func (approvalNeeded) Render(events []store.DeskTriggerEvent) []string {
	return each(events, func(e store.DeskTriggerEvent) string {
		return "Needs your approval: " + e.ItemRef + bracketed(strings.TrimPrefix(text(e.Label), "waits on ")) + follows(text(e.Cause))
	})
}

// failedStates are the states a request failed in (Java
// RequestFailedSource.FAILED_STATES, plus qits-release's SOURCE_MISSING,
// which Java told as a REJECTED by the fold).
var failedStates = []string{"REJECTED", "CONFLICTED", "SOURCE_MISSING", "FAILED"}

// requestFailed: a release request was rejected, conflicted or failed, and
// no active agent owns a branch it carries (Java RequestFailedSource, its
// event half). The owner is the ACTIVE agent dispatched for the item that the
// branch is named for, or holding it, whichever projects the repository, the
// item and the agent are of: the one that qits-workspaces tells (qits-5428). An agent that owns one owns the failure: its branch wait
// breaks on it (qits-4036 restores the fyi turn); the desk is the overseer
// of what nobody else owns.
type requestFailed struct{ d *app.Deps }

func (requestFailed) ID() string            { return "request-failed" }
func (requestFailed) Order() int            { return 40 }
func (requestFailed) Names() []string       { return []string{events.NameReleaseRequestStateChanged} }
func (requestFailed) RequestedByDesk() bool { return false }

// workBranch is a branch named for a work item: ticket/, epic/ or
// external/, the item's qualified id, then optionally "-<anything>".
var workBranch = regexp.MustCompile(`^(?:ticket|epic|external)/([a-z0-9][a-z0-9-]*?-[0-9]+)(?:-.+)?$`)

// branchItem is the qualified id of the work item branch is named for; ""
// for a branch named for none (main, maintenance/…, any other).
func branchItem(branch string) string {
	if m := workBranch.FindStringSubmatch(branch); m != nil {
		return m[1]
	}
	return ""
}

func (r requestFailed) Qualify(ctx context.Context, q *store.Queries, _ string, f eventstream.Frame) ([]Trigger, error) {
	var c events.ReleaseRequestStateChanged
	if err := f.Decode(&c); err != nil {
		return nil, err
	}
	if !slices.Contains(failedStates, c.State) || blank(c.ReleaseRequestQualifiedID) {
		return nil, nil
	}
	p, err := project(ctx, q, c.Named())
	if err != nil || p == nil {
		return nil, err
	}
	var branches []string
	var items []workspaces.Item
	var holders []string // the ids of the agents that hold one of items
	for _, b := range c.Branches {
		b = strings.TrimSpace(b)
		if b == "" || b == "main" || slices.Contains(branches, b) {
			continue
		}
		branches = append(branches, b)
		slug, number, ok := resolve.ParseQualified(branchItem(b))
		if !ok {
			continue
		}
		of := *p // the item may be another project's than the request (qits-5428)
		if slug != p.Slug {
			if of, err = q.GetProjectBySlug(ctx, slug); errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, err
			}
		}
		e, err := q.GetEntityByNumber(ctx, store.GetEntityByNumberParams{ProjectID: of.ID, Number: number})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if item := resolve.ItemIn(of, e); !slices.Contains(items, item) {
			items = append(items, item)
			if text(e.AssigneeType) == apigen.AssigneeTypeAgent.String() && !blank(text(e.AssigneeID)) {
				holders = append(holders, *e.AssigneeID)
			}
		}
	}
	var agents []workspaces.Agent
	var unread error
	if len(items) > 0 {
		agents, unread = r.d.Agents().ReadAgents(ctx, items)
	}
	if slices.ContainsFunc(agents, workspaces.Agent.Active) {
		return nil, nil
	}
	for _, id := range holders {
		holder, err := r.d.Assignees.Agent(ctx, id, false)
		if err != nil {
			unread = errors.Join(unread, err)
		} else if holder != nil {
			return nil, nil
		}
	}
	id, err := eventID(f)
	if err != nil {
		return nil, err
	}
	why := "its agent is gone"
	switch {
	case unread != nil:
		// The desk hears of it all the same: this event does not come again.
		r.d.Log.Warn("could not read whether an agent owns a failed release request", "request", c.ReleaseRequestQualifiedID, "error", unread)
		why = "whether an agent owns it could not be read"
	case len(branches) == 0:
		why = "no agent owns it"
	case len(agents) == 0:
		names := make([]string, len(branches))
		for i, b := range branches {
			names[i] = nameOf(b)
		}
		why = "no agent owns " + listed(names)
	}
	label := c.State
	detail := quoted(text(c.Detail), detailMax)
	if detail != "" {
		label += ": " + detail
	}
	return []Trigger{{ProjectID: p.ID, ItemRef: c.ReleaseRequestQualifiedID,
		Cause: foldCause(text(c.MergedSha)), Label: label + "; " + why, EventID: id, OccurredAt: occurred(c.ChangedAt, f),
		tellsMore: detail != ""}}, nil
}

// stateOf is the state the label opens with ("<STATE>: …" or "<STATE>; …");
// "" when it opens with none (Java RequestFailedSource.stateOf).
func stateOf(label *string) string {
	l := text(label)
	if end := strings.IndexAny(l, ":;"); end >= 0 {
		l = l[:end]
	}
	if l = strings.TrimSpace(l); slices.Contains(failedStates, l) {
		return l
	}
	return ""
}

// Resolved drops a line once its request is gone, has left the state the
// line names (or every failed state), or is on another fold. A request that
// cannot be read keeps its lines.
func (r requestFailed) Resolved(ctx context.Context, projectID string, lines []store.DeskTriggerEvent) map[string]bool {
	if len(lines) == 0 {
		return nil
	}
	read := requestStates(ctx, r.d, projectID, lines)
	out := map[string]bool{}
	for _, l := range lines {
		st, ok := read[l.ItemRef]
		if !ok {
			continue
		}
		state := stateOf(l.Label)
		out[l.ID] = st == nil || !slices.Contains(failedStates, st.State) || (state != "" && st.State != state) ||
			onOtherFold(l, st)
	}
	return out
}

func (requestFailed) Render(events []store.DeskTriggerEvent) []string {
	return each(events, func(e store.DeskTriggerEvent) string { return "Failed: " + e.ItemRef + bracketed(text(e.Label)) })
}

// requestStalled: a release request sat in one state past qits-release's
// threshold, which it announces once (qits-4035). The desk hears it whoever
// owns the request's branches: a stall is nobody's failure to answer.
type requestStalled struct{ d *app.Deps }

func (requestStalled) ID() string            { return "request-stalled" }
func (requestStalled) Order() int            { return 50 }
func (requestStalled) Names() []string       { return []string{events.NameReleaseRequestStalled} }
func (requestStalled) RequestedByDesk() bool { return false }

func (requestStalled) Qualify(ctx context.Context, q *store.Queries, _ string, f eventstream.Frame) ([]Trigger, error) {
	var c events.ReleaseRequestStalled
	if err := f.Decode(&c); err != nil {
		return nil, err
	}
	if blank(c.ReleaseRequestQualifiedID) {
		return nil, nil
	}
	p, err := project(ctx, q, c.Named())
	if err != nil || p == nil {
		return nil, err
	}
	id, err := eventID(f)
	if err != nil {
		return nil, err
	}
	label := strings.TrimSpace(c.State)
	since, errSince := time.Parse(time.RFC3339Nano, c.Since)
	at, errAt := time.Parse(time.RFC3339Nano, c.StalledAt)
	if errSince == nil && errAt == nil {
		label += " for " + human(at.Sub(since))
	}
	if detail := quoted(text(c.Detail), detailMax); detail != "" {
		label += ": " + detail
	}
	return []Trigger{{ProjectID: p.ID, ItemRef: c.ReleaseRequestQualifiedID,
		Cause: foldCause(text(c.MergedSha)), Label: label, EventID: id, OccurredAt: occurred(c.StalledAt, f)}}, nil
}

// leadingState is the label's first word ("<STATE> for …", "<STATE>: …");
// "" for a blank label.
func leadingState(label *string) string {
	if w := strings.FieldsFunc(text(label), func(r rune) bool { return r == ' ' || r == ':' || r == ';' }); len(w) > 0 {
		return w[0]
	}
	return ""
}

// Resolved drops a line once its request is gone, has left the state the
// line names, or is on another fold. A request that cannot be read keeps
// its lines.
func (r requestStalled) Resolved(ctx context.Context, projectID string, lines []store.DeskTriggerEvent) map[string]bool {
	if len(lines) == 0 {
		return nil
	}
	read := requestStates(ctx, r.d, projectID, lines)
	out := map[string]bool{}
	for _, l := range lines {
		st, ok := read[l.ItemRef]
		if !ok {
			continue
		}
		out[l.ID] = st == nil || st.State != leadingState(l.Label) || onOtherFold(l, st)
	}
	return out
}

func (requestStalled) Render(events []store.DeskTriggerEvent) []string {
	return each(events, func(e store.DeskTriggerEvent) string {
		return "Stopped moving: " + e.ItemRef + bracketed(text(e.Label))
	})
}

// human is a duration as "45m" or "2h 5m" (Java RequestStalledSource.human).
func human(d time.Duration) string {
	minutes := max(0, int64(d/time.Minute))
	if minutes < 60 {
		return strconv.FormatInt(minutes, 10) + "m"
	}
	return fmt.Sprintf("%dh %dm", minutes/60, minutes%60)
}
