// Package work is the work items' APIs (qits-3391): create, read, list,
// patch, delete and rank epics, tickets, features, tasks and issues, and
// the archetype registry and schemas. It is the Java WorkController,
// WorkChildrenController, ProjectWorkController and WorkArchetypesController
// over WorkEntityDoors and WorkEntityService.
package work

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-integrations-golib/ids"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// Service is the work items.
type Service struct {
	D *app.Deps
}

func (s Service) q() *store.Queries { return store.New(s.D.DB) }

// items judges what a caller may do to work items.
func (s Service) items() access.Items { return access.Items{D: s.D} }

// notFound is the answer for an id that names no work item.
func notFound(raw string) error { return resolve.EntityNotFound(raw) }

// resolve finds the work item raw names (resolve.Entity).
func (s Service) resolve(ctx context.Context, raw string) (store.Entity, error) {
	return resolve.Entity(ctx, s.q(), raw)
}

// entityID is the id named resolves to, or named itself when it names
// nothing, so the rule that reads it names it in its own words.
func (s Service) entityID(ctx context.Context, named *string) (*string, error) {
	if named == nil {
		return nil, nil
	}
	e, err := s.resolve(ctx, *named)
	if err != nil {
		var he *app.HTTPError
		if errors.As(err, &he) && he.Status == http.StatusNotFound {
			return named, nil
		}
		return nil, err
	}
	return &e.ID, nil
}

// resolveProject finds a project by its slug, then its id (resolve.Project).
func (s Service) resolveProject(ctx context.Context, raw string) (store.Project, error) {
	return resolve.Project(ctx, s.q(), raw)
}

// slugOf is the project's slug; "" when it cannot be read.
func (s Service) slugOf(ctx context.Context, projectID string) string {
	return resolve.SlugOf(ctx, s.q(), projectID)
}

// slugOrID is the project's slug, or its id when the slug cannot be read.
func (s Service) slugOrID(ctx context.Context, projectID string) string {
	return resolve.SlugOrID(ctx, s.q(), projectID)
}

func isDeskCaller(c caller.Caller) bool { return c.HasAny(caller.Desk, caller.DeskAdmin) }

// changedBy is the caller's principal name; nil for none.
func changedBy(c caller.Caller) *string {
	n := c.Name()
	if n == "" {
		return nil
	}
	return &n
}

// displayName is Java CallerDisplayName: the token's name, then
// preferred_username, then the principal, then "someone".
func displayName(c caller.Caller) string {
	for _, claim := range []string{"name", "preferred_username"} {
		if v := c.Claim(claim); v != "" {
			return v
		}
	}
	if n := c.Name(); n != "" {
		return n
	}
	return "someone"
}

// userName is the username of the person that principal is, as qits-idp
// knows it (assignees.Directory.UserName); nil for nobody, and when qits-idp
// does not say soon. Never an id.
func (s Service) userName(ctx context.Context, principal *string) *string {
	if principal == nil {
		return nil
	}
	name := s.D.Assignees.UserName(ctx, *principal)
	return blankToNil(&name)
}

// assignerName is who the caller is to a reader: the name its token states,
// else the username, the name of the desk or agent, or the principal. nil when
// all there is holds an id.
func (s Service) assignerName(ctx context.Context, c caller.Caller, principal *string) *string {
	shown := displayName(c)
	if principal != nil && (shown == "someone" || shown == *principal) {
		if n := s.userName(ctx, principal); n != nil {
			return n
		}
		if c.IsProjectAgent() {
			if n := s.projectAgentName(ctx, c, c.Claim(caller.ClaimProject)); n != "" {
				return &n
			}
		}
		if author := commentAuthor(c); author != nil && strings.HasPrefix(*principal, "tok-") {
			if n := s.authorName(ctx, c.HomeProject(), *author); n != nil {
				return n
			}
		}
	}
	return readable(&shown)
}

// readable is name, or nil when it holds an id: that says nothing to a reader.
func readable(name *string) *string {
	if blankToNil(name) == nil || assignees.HoldsID(*name) {
		return nil
	}
	return name
}

// personShown is how a text names the person that principal is.
func (s Service) personShown(ctx context.Context, principal string) string {
	if n := s.userName(ctx, &principal); n != nil {
		return *n
	}
	if n := readable(&principal); n != nil {
		return *n
	}
	return "A person"
}

// isAgentToken: principal is the subject of a token that qits-idp commissioned,
// so an agent's and no person's.
func isAgentToken(principal string) bool {
	return strings.HasPrefix(principal, "tok-") || strings.HasPrefix(principal, "dyn-")
}

// isAdminAgent: the caller is an agent with qits:admin-agent, no person.
func isAdminAgent(c caller.Caller) bool { return c.Has(caller.AdminAgent) && !c.IsPerson() }

// approverShown is how a text names who pre-approved an item, of whom only the
// principal is stored: a person as personShown, an admin agent as one, with its
// name while it lives, else with the start of its id that its token has.
func (s Service) approverShown(ctx context.Context, principal string) string {
	if !isAgentToken(principal) {
		return s.personShown(ctx, principal)
	}
	name := deref(s.authorName(ctx, "", principal))
	if name == "" || isAgentToken(name) {
		start := agentIDStart.FindString(principal)
		if name = s.D.Assignees.AgentStarting(ctx, start); name == "" {
			name = start
		}
	}
	return "An admin agent" + inBrackets(name)
}

// adminAgentName is the bare name of the admin agent c, or the start of its id
// when nobody knows its name; "" when neither is known. Never a whole id: a
// reader is shown none.
func (s Service) adminAgentName(ctx context.Context, c caller.Caller) string {
	by := changedBy(c)
	name := deref(s.assignerName(ctx, c, by))
	if name == "" || isAgentToken(name) {
		if name = agentIDStart.FindString(c.Claim(caller.ClaimAgent)); name == "" {
			name = agentIDStart.FindString(deref(by))
		}
	}
	return name
}

// adminAgentLabel is how a text for the desk or another agent names an admin
// agent: "an admin agent" or "an admin agent (<name>)".
func adminAgentLabel(name string) string {
	return "an admin agent" + inBrackets(name)
}

// agentIDStart is the start of an agent's id, as its token's subject has it.
var agentIDStart = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}`)

func inBrackets(name string) string {
	if name == "" {
		return ""
	}
	return " (" + name + ")"
}

// auditRoot is the id the audit keys a row by: the row itself for a root,
// the topmost ancestor (the epic) for a feature or a task.
func auditRoot(ctx context.Context, q *store.Queries, id string) (string, error) {
	cursor := id
	for range 8 {
		m, err := q.GetMembership(ctx, cursor)
		if errors.Is(err, pgx.ErrNoRows) {
			return cursor, nil
		}
		if err != nil {
			return "", err
		}
		cursor = m.ParentID
	}
	return cursor, nil
}

// neededBy are the distinct audit roots of the items whose needs name id,
// but id itself (Java NeededBy).
func neededBy(ctx context.Context, q *store.Queries, id string) []string {
	rows, err := q.NeedersOf(ctx, []string{id})
	if err != nil {
		return []string{}
	}
	out := []string{}
	for _, r := range rows {
		root, err := auditRoot(ctx, q, r.EntityID)
		if err != nil || root == id {
			continue
		}
		dup := false
		for _, o := range out {
			dup = dup || o == root
		}
		if !dup {
			out = append(out, root)
		}
	}
	return out
}

// neededByQualified are the qualified ids of needers, in their order; nil
// when one of them is not known, so the two lists always fit.
func (s Service) neededByQualified(ctx context.Context, needers []string) []string {
	known := s.qualifiedWorks(ctx, needers)
	out := make([]string, len(needers))
	for i, id := range needers {
		if out[i] = known[id]; out[i] == "" {
			return nil
		}
	}
	return out
}

func newID() string { return ids.New().String() }

// blankToNil is nil for a nil or blank string.
func blankToNil(s *string) *string {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil
	}
	return s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// hint tells the project's browsers that topics changed.
func (s Service) hint(projectID string, topics ...string) {
	for _, t := range topics {
		s.D.Hints.Hint(projectID, t)
	}
}

// publishAssigned announces an assignee change (Java EntityAssigned).
func (s Service) publishAssigned(ctx context.Context, c caller.Caller, e store.Entity, before held) {
	by := changedBy(c)
	s.announceAssigned(ctx, e, before, by, func() *string { return s.assignerName(ctx, c, by) })
}

// announceAssigned publishes EntityAssigned, unless before still holds e.
func (s Service) announceAssigned(ctx context.Context, e store.Entity, before held, by *string, name func() *string) {
	if before.same(heldBy(e)) {
		return
	}
	now := s.D.Clock()
	slug := s.slugOf(ctx, e.ProjectID)
	needers := neededBy(ctx, s.q(), e.ID)
	s.D.Publisher().Publish(ctx, events.NameEntityAssigned, now, events.EntityAssigned{
		EntityID: e.ID, ProjectID: s.slugOrID(ctx, e.ProjectID), Archetype: e.Archetype, Number: e.Number,
		QualifiedID: qualify(slug, e.Number), Title: e.Title, Status: e.Status, Assignee: e.Assignee,
		PreviousAssignee: before.name, AssigneeType: e.AssigneeType, AssigneeID: e.AssigneeID,
		PreviousAssigneeType: before.typ, PreviousAssigneeID: before.id, Claimed: e.AssigneeClaimed, ChangedBy: by,
		ChangedByName: name(), AssignedAt: events.Instant(now),
		NeededBy: needers, NeededByQualifiedIDs: s.neededByQualified(ctx, needers),
	})
}
