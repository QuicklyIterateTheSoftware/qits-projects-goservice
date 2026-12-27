package work

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// inTx runs fn in one transaction.
func (s Service) inTx(ctx context.Context, fn func(q *store.Queries) error) error {
	tx, err := s.D.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := fn(store.New(s.D.DB).WithTx(tx)); err != nil {
		return slugConflict(err)
	}
	return slugConflict(tx.Commit(ctx))
}

// The unique keys of a slug in its scope: a work item's under its parent or project, a dossier
// page's under its epic or ticket.
const (
	entitySlugKey       = "uq_entity_slug_scope_slug"
	epicPageSlugKey     = "ux_dossier_page_epic_slug"
	ticketPageSlugKey   = "ux_dossier_page_ticket_slug"
	slugAttempts        = 10
	uniqueViolationCode = "23505"
)

// slugKeyViolated is the Postgres error of err when err is a unique violation of key.
func slugKeyViolated(err error, key string) (pg *pgconn.PgError, ok bool) {
	if errors.As(err, &pg) && pg.Code == uniqueViolationCode && pg.ConstraintName == key {
		return pg, true
	}
	return nil, false
}

// slugDetail reads scope and slug from a unique violation's detail,
// "Key (slug_scope, slug)=(<scope>, <slug>) already exists.".
var slugDetail = regexp.MustCompile(`^Key \([^)]*\)=\((.*), (.*)\) already exists\.$`)

// slugTaken is the 409 of a slug already taken under scope.
func slugTaken(slug, scope string) error {
	return app.Errorf(http.StatusConflict, "the slug %s is already taken under %s", slug, scope)
}

// slugConflict answers a write that still ran into a slug key (a racing move, or retries spent)
// with a 409 naming the slug and its scope, never a 500. Any other error is returned as it is.
func slugConflict(err error) error {
	for _, key := range []string{entitySlugKey, epicPageSlugKey, ticketPageSlugKey} {
		if pg, ok := slugKeyViolated(err, key); ok {
			if m := slugDetail.FindStringSubmatch(pg.Detail); m != nil {
				return slugTaken(m[2], m[1])
			}
			return app.Errorf(http.StatusConflict, "the slug is already taken in its scope (%s)", key)
		}
	}
	return err
}

// insertWithFreeSlug inserts with the first slug of base that taken does not list, in a savepoint
// so that a failed insert leaves the transaction usable, and returns the slug the row got. A
// concurrent write may take that slug between the read and the insert (READ COMMITTED, no lock):
// on a violation of key, and only of key, the slug is picked again from a fresh read plus every
// slug that collided, slugAttempts times in all; spent attempts are a 409 (qits-4711). Each round
// of n racers lets exactly one through (the others wait on its row and then collide), so the
// last of n needs n attempts.
func insertWithFreeSlug(ctx context.Context, q *store.Queries, base, scope, key string,
	taken func(q *store.Queries) ([]string, error), insert func(q *store.Queries, slug string) error) (string, error) {
	held, err := taken(q)
	if err != nil {
		return "", err
	}
	var collided []string
	for attempt := 1; ; attempt++ {
		slug := uniqueSlug(base, append(held, collided...))
		err := q.InSavepoint(ctx, func(q *store.Queries) error { return insert(q, slug) })
		if _, ok := slugKeyViolated(err, key); !ok {
			if err != nil {
				return "", err
			}
			return slug, nil
		}
		if attempt == slugAttempts {
			return "", slugTaken(slug, scope)
		}
		collided = append(collided, slug)
		if held, err = taken(q); err != nil {
			return "", err
		}
	}
}

// slugsInScope is the taken of a work item's slug under scope.
func slugsInScope(ctx context.Context, scope string) func(q *store.Queries) ([]string, error) {
	return func(q *store.Queries) ([]string, error) { return q.SlugsInScope(ctx, scope) }
}

// save writes every changeable column of e but the assignee's (saveHolder).
func save(ctx context.Context, q *store.Queries, e store.Entity) error {
	return q.SaveEntity(ctx, store.SaveEntityParams{
		ID: e.ID, Archetype: e.Archetype, Title: e.Title, SlugScope: e.SlugScope, Description: e.Description,
		Status: e.Status, Blocked: e.Blocked, DispatchContinues: e.DispatchContinues, PreApprovedBy: e.PreApprovedBy,
		BlockedBy: e.BlockedBy, BlockedReason: e.BlockedReason, AgentWaitingSince: e.AgentWaitingSince,
		AgentWaitingCause: e.AgentWaitingCause, AgentWaitingOn: e.AgentWaitingOn, AgentActivityAt: e.AgentActivityAt,
		TicketType: e.TicketType, Impetus: e.Impetus,
		CreatedBy: e.CreatedBy, SupersededByEntityID: e.SupersededByEntityID, Outcome: e.Outcome,
		RepositoryID: e.RepositoryID, ImplementedAt: e.ImplementedAt, ImplementingAt: e.ImplementingAt,
		InspiredBy: e.InspiredBy, RelatedTo: e.RelatedTo, ErrorIssue: e.ErrorIssue, Priority: e.Priority,
		UpdatedAt: e.UpdatedAt, ReleaseDueAt: e.ReleaseDueAt, CreatedByAgentID: e.CreatedByAgentID, CreatedByWorkID: e.CreatedByWorkID,
	})
}

// saveHolder writes who holds e, whose row the transaction has locked, since
// e.UpdatedAt.
func saveHolder(ctx context.Context, q *store.Queries, e store.Entity) error {
	if err := q.SetHolder(ctx, store.SetHolderParams{ID: e.ID, Assignee: e.Assignee, AssigneeType: e.AssigneeType,
		AssigneeID: e.AssigneeID, AssigneeClaimed: e.AssigneeClaimed, ReturnedAt: e.ReturnedAt}); err != nil {
		return err
	}
	var agent *string
	if deref(e.AssigneeType) == apigen.AssigneeTypeAgent.String() {
		agent = e.AssigneeID
	}
	if err := q.EndHold(ctx, store.EndHoldParams{EntityID: e.ID, AgentID: agent, At: &e.UpdatedAt,
		GivenBack: e.Assignee == nil && e.ReturnedAt != nil}); err != nil {
		return err
	}
	return beginHold(ctx, q, e)
}

// beginHold remembers that an agent got e, if one holds it: a worker gets only
// so many items (queue.go).
func beginHold(ctx context.Context, q *store.Queries, e store.Entity) error {
	if deref(e.AssigneeType) != apigen.AssigneeTypeAgent.String() || e.AssigneeID == nil {
		return nil
	}
	return q.BeginHold(ctx, store.BeginHoldParams{EntityID: e.ID, AgentID: *e.AssigneeID, Since: e.UpdatedAt})
}

// writeCriteria replaces the row's criteria.
func writeCriteria(ctx context.Context, q *store.Queries, id string, criteria []string) error {
	if err := q.DeleteCriteria(ctx, id); err != nil {
		return err
	}
	for i, c := range criteria {
		if err := q.InsertCriterion(ctx, store.InsertCriterionParams{EntityID: id, Position: int32(i), Text: c}); err != nil {
			return err
		}
	}
	return nil
}

// writeTags replaces the row's tags.
func writeTags(ctx context.Context, q *store.Queries, id string, tags []string) error {
	if err := q.DeleteTags(ctx, id); err != nil {
		return err
	}
	for _, t := range tags {
		if err := q.InsertTag(ctx, store.InsertTagParams{EntityID: id, Tag: t}); err != nil {
			return err
		}
	}
	return nil
}

// stated is one need as stated: the name as sent, the id it resolved to
// ("" for none) and the status. A need of another kind than an item is outside.
type stated struct {
	named, id, status *string
	outside           *outsideNeed
}

// writeNeeds replaces the row's needs (Java NeedService.replaceIn): each
// needed item once, the first statement winning. One of another kind that is
// stated again keeps its state.
func writeNeeds(ctx context.Context, q *store.Queries, id string, needs []stated, at time.Time) error {
	if err := q.DeleteNeeds(ctx, id); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, n := range needs {
		if n.id == nil || seen[*n.id] {
			continue
		}
		seen[*n.id] = true
		if err := q.InsertNeed(ctx, store.InsertNeedParams{EntityID: id, NeededEntityID: *n.id, Status: deref(n.status), CreatedAt: at}); err != nil {
			return err
		}
	}
	return writeOutsideNeeds(ctx, q, id, needs, at)
}

// audit records one entry (Java AuditService.record).
func audit(ctx context.Context, q *store.Queries, at time.Time, entityType, entityID, rootID, operation string, by *string, snapshot string) error {
	return q.InsertAudit(ctx, store.InsertAuditParams{
		ID: newID(), EntityType: entityType, EntityID: entityID, EpicID: rootID, Operation: operation,
		ChangedBy: by, ChangedAt: at, Snapshot: &snapshot,
	})
}

// auditRow records an entry of r, with its snapshot.
func auditRow(ctx context.Context, q *store.Queries, at time.Time, r *row, rootID, operation string, by *string) error {
	return audit(ctx, q, at, r.Archetype, r.ID, rootID, operation, by, snapshot(r))
}

// snapshot is the row as Jackson writes the Java WorkEntity: the audit
// entry's snapshot.
func snapshot(r *row) string {
	e := r.Entity
	m := ojson.New().
		Set("id", e.ID).Set("causationId", e.CausationID).Set("projectId", e.ProjectID).
		Set("archetype", e.Archetype).Set("number", e.Number).Set("title", e.Title).Set("slug", e.Slug).
		Set("slugScope", e.SlugScope).Set("description", e.Description).Set("status", e.Status).
		Set("blocked", e.Blocked).Set("dispatchContinues", e.DispatchContinues).
		Set("preApprovedBy", e.PreApprovedBy).Set("blockedBy", e.BlockedBy).Set("blockedReason", e.BlockedReason).
		Set("ticketType", e.TicketType).Set("impetus", e.Impetus).Set("assignee", e.Assignee).
		Set("createdBy", e.CreatedBy).Set("supersededByEntityId", e.SupersededByEntityID).
		Set("outcome", e.Outcome).Set("repositoryId", e.RepositoryID).
		Set("implementedAt", events.InstantPtr(e.ImplementedAt)).
		Set("implementingAt", events.InstantPtr(e.ImplementingAt))
	if e.AssigneeID != nil {
		m.Set("assigneeType", e.AssigneeType).Set("assigneeId", *e.AssigneeID)
	}
	if e.ReturnedAt != nil {
		m.Set("returnedAt", events.InstantPtr(e.ReturnedAt))
	}
	if e.InspiredBy != nil {
		m.Set("inspiredByIdeaId", *e.InspiredBy)
	}
	if e.RelatedTo != nil {
		m.Set("relatedEntityId", *e.RelatedTo)
	}
	if e.ErrorIssue != nil {
		m.Set("errorIssue", *e.ErrorIssue)
	}
	if e.Priority != 0 {
		m.Set("priority", e.Priority)
	}
	m.Set("acceptanceCriteria", append([]string{}, r.Criteria...))
	if len(r.Tags) > 0 {
		m.Set("tags", r.Tags)
	}
	m.Set("createdAt", events.Instant(e.CreatedAt)).Set("updatedAt", events.Instant(e.UpdatedAt))
	raw, _ := ojson.Marshal(m)
	return string(raw)
}

// Slugs (Java Slugs).

const maxSlugLength = 55

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// slugify is the title's slug, or <kind>-<the id's first 8> when the
// title leaves none.
func slugify(title, id, kind string) string {
	slug := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if len(slug) > maxSlugLength {
		slug = strings.TrimRight(slug[:maxSlugLength], "-")
	}
	if slug == "" {
		n := min(8, len(id))
		return strings.ToLower(kind) + "-" + strings.ToLower(id[:n])
	}
	return slug
}

// uniqueSlug is base, or base-2, base-3, … when taken; at most 55 long.
func uniqueSlug(base string, taken []string) string {
	if !slices.Contains(taken, base) {
		return base
	}
	for n := 2; ; n++ {
		suffix := "-" + strconv.Itoa(n)
		head := base
		if len(base)+len(suffix) > maxSlugLength {
			head = strings.TrimRight(base[:maxSlugLength-len(suffix)], "-")
		}
		if c := head + suffix; !slices.Contains(taken, c) {
			return c
		}
	}
}

// requireCriteriaEditable: criteria are frozen from READY_FOR_DEV on
// (DROPPED aside).
func (s Service) requireCriteriaEditable(ctx context.Context, e store.Entity) error {
	st := e.Status
	if st == lifecycle.Dropped || lifecycle.WalkIndex(st) < 0 || !lifecycle.IsAtOrPast(st, lifecycle.ReadyForDev) {
		return nil
	}
	tail := ": they are frozen from READY_FOR_DEV on."
	if st == lifecycle.ReadyForDev {
		tail = ". Move it back to REFINED (unschedule it) to change them."
	}
	return conflict("The acceptance criteria of " + strings.ToLower(lifecycle.Noun(e.Archetype)) + " " + s.nameOf(ctx, e) +
		" are frozen: it is " + st + ", and what a person scheduled is not changed underneath them" + tail)
}

// requireReported: an epic's scope is editable only at REPORTED.
func (s Service) requireReported(ctx context.Context, epic store.Entity) error {
	if epic.Status == lifecycle.Reported {
		return nil
	}
	if lifecycle.IsTerminal(epic.Status) {
		return conflict("The scope of epic " + s.nameOf(ctx, epic) + " is frozen for good: " + lifecycle.Finality(epic.Status) + ".")
	}
	return conflict("The scope of epic " + s.nameOf(ctx, epic) + " is frozen: it is " + epic.Status +
		", and scope is editable only at REPORTED. Move the epic back to REPORTED to reopen its scope.")
}

// requireBeingImplemented: task markers move only while the epic is
// READY_FOR_DEV or IMPLEMENTING.
func (s Service) requireBeingImplemented(ctx context.Context, epic store.Entity) error {
	if epic.Status == lifecycle.ReadyForDev || epic.Status == lifecycle.Implementing {
		return nil
	}
	hint := ""
	if epic.Status == lifecycle.Refined {
		hint = " A REFINED epic waits for a person to schedule it (READY_FOR_DEV) first."
	}
	return conflict("Task markers move only while an epic is READY_FOR_DEV or IMPLEMENTING (being" +
		" implemented): epic " + s.nameOf(ctx, epic) + " is " + epic.Status + "." + hint)
}

// requireRankable: closed work takes no priority.
func (s Service) requireRankable(ctx context.Context, e store.Entity) error {
	if e.Status == lifecycle.Done || e.Status == lifecycle.Dropped {
		return conflict("The priority of " + strings.ToLower(lifecycle.Noun(e.Archetype)) + " " + s.nameOf(ctx, e) +
			" is not written: it is " + e.Status + ", and closed work takes no part in an order")
	}
	return nil
}
