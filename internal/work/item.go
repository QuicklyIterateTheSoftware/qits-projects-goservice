package work

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// deskPreApproval is who the delivery desk's start_refined approval names, in
// entity.pre_approved_by and on the move it schedules an item with.
const deskPreApproval = "delivery desk (start-refined, .config/qits/project.yml)"

// target is where an item's agent works: the wrapper and its branch (Java
// EntityWorkspaces.Target).
type target struct {
	projectSlug, repositoryID, repositoryName, branch string
}

// holding are the open needs that hold r back; none unless r is REFINED or
// READY_FOR_DEV (Java UnmetNeeds.holding). An impossible need does not hold the
// item back.
func (s Service) holding(ctx context.Context, r *row) ([]need, error) {
	if r.Status != lifecycle.Refined && r.Status != lifecycle.ReadyForDev {
		return nil, nil
	}
	all, err := needsOf(ctx, s.q(), []string{r.ID})
	if err != nil {
		return nil, err
	}
	var out []need
	for _, n := range all[r.ID] {
		if n.State == apigen.NeedStateOpen {
			out = append(out, n)
		}
	}
	return out, nil
}

// describeNeeds is Java UnmetNeeds.describe.
func describeNeeds(needs []need) string {
	parts := make([]string, len(needs))
	for i, n := range needs {
		if n.Kind != apigen.NeedKindItem {
			parts[i] = describeOutside(n.NeedRef)
			continue
		}
		id := n.id
		if n.QualifiedID != nil {
			id = *n.QualifiedID
		}
		now := "now " + n.CurrentStatus
		if n.State == apigen.NeedStateImpossible {
			now = "it can no longer be met: " + n.Reason
		}
		parts[i] = id + " at " + n.Status + " (" + now + ")"
	}
	return strings.Join(parts, ", ")
}

// nameOf is the item's qualified id, else its id.
func (s Service) nameOf(ctx context.Context, e store.Entity) string {
	if q := qualify(s.slugOf(ctx, e.ProjectID), e.Number); q != nil && e.Number >= 1 {
		return *q
	}
	return e.ID
}

// qualifiedIDOf is the item's qualified id; "" when it has none (Java
// EntityWorkspaces.qualifiedIdOf).
func (s Service) qualifiedIDOf(ctx context.Context, e store.Entity) string {
	if e.ProjectID == "" || e.Number < 1 {
		return ""
	}
	if q := qualify(s.slugOf(ctx, e.ProjectID), e.Number); q != nil {
		return *q
	}
	return ""
}

// itemOf is e as qits-workspaces is asked of it and told: by its id alone when
// its qualified id cannot be read now.
func (s Service) itemOf(ctx context.Context, e store.Entity) workspaces.Item {
	return workspaces.Item{ID: e.ID, QualifiedID: s.qualifiedIDOf(ctx, e)}
}

// branchOf is the item's wrapper branch (Java WorkBranches.of).
func branchOf(e store.Entity, qualifiedID string) string {
	return strings.ToLower(e.Archetype) + "/" + qualifiedID
}

// findTarget is Java EntityWorkspaces.find: the wrapper and the branch, or
// ok false when the project has no wrapper or the item no qualified id.
func (s Service) findTarget(ctx context.Context, e store.Entity) (target, bool, error) {
	return s.targetIn(ctx, e, s.repositoriesOf(e.ProjectID))
}

// targetIn is findTarget with the repositories of e's project.
func (s Service) targetIn(ctx context.Context, e store.Entity, repos *projectRepositories) (target, bool, error) {
	wrapper, found, err := repos.wrapper(ctx)
	if err != nil || !found {
		return target{}, false, err
	}
	q := s.qualifiedIDOf(ctx, e)
	if q == "" {
		return target{}, false, nil
	}
	return target{repos.slug, wrapper.ID, deref(wrapper.Name), branchOf(e, q)}, true, nil
}

// roomRefining is the id of r's refinement room when a person may be refining
// it there, an epic or a ticket at REPORTED; nil otherwise, without a read.
func (s Service) roomRefining(ctx context.Context, r *row) (*int64, error) {
	if !lifecycle.RunsPhases(r.Archetype) || r.Status != lifecycle.Reported {
		return nil, nil
	}
	room, err := s.q().GetRefinementByEntity(ctx, r.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &room.ID, nil
}

// setColumn writes one change to e's row and audits it (Java
// EntityDispatchService's setters). The row is locked, so a change of the
// assignee knows the one before it.
func (s Service) setColumn(ctx context.Context, id string, by *string, change func(r *row)) (store.Entity, error) {
	return s.setColumnIf(ctx, id, by, func(r *row) bool { change(r); return true })
}

// setColumnIf is setColumn, and writes nothing when change answers false. also
// writes in the same transaction what goes with the change.
func (s Service) setColumnIf(ctx context.Context, id string, by *string, change func(r *row) bool,
	also ...func(q *store.Queries, e store.Entity) error) (store.Entity, error) {
	var out store.Entity
	err := s.inTx(ctx, func(q *store.Queries) error {
		if _, err := q.LockEntities(ctx, []string{id}); err != nil {
			return err
		}
		r, err := loadOne(ctx, q, id)
		if err != nil {
			return err
		}
		if r == nil {
			return notFound(id)
		}
		before := heldBy(r.Entity)
		claimed := r.AssigneeClaimed
		if !change(r) {
			out = r.Entity
			return nil
		}
		now := s.D.Clock()
		r.UpdatedAt = now
		if err := save(ctx, q, r.Entity); err != nil {
			return err
		}
		if !before.same(heldBy(r.Entity)) || claimed != r.AssigneeClaimed {
			if err := saveHolder(ctx, q, r.Entity); err != nil {
				return err
			}
		}
		out = r.Entity
		for _, write := range also {
			if err := write(q, r.Entity); err != nil {
				return err
			}
		}
		return auditRow(ctx, q, now, r, r.ID, "UPDATE", by)
	})
	return out, err
}

func (s Service) setPreApprovedBy(ctx context.Context, id string, who *string, by *string) (store.Entity, error) {
	return s.setColumn(ctx, id, by, func(r *row) { r.PreApprovedBy = blankToNil(who) })
}

// readableName looks up the name people read for the principal by.
func (s Service) readableName(ctx context.Context, by *string) func() *string {
	return func() *string {
		if n := s.userName(ctx, by); n != nil {
			return n
		}
		return readable(by)
	}
}

// say writes body on e's thread as by and tells the board (Java
// PhaseAdvance.say and EntityCommentService.addComment): no event, no
// agent turn.
func (s Service) say(ctx context.Context, e store.Entity, body string, by *string) {
	if _, _, err := s.writeComment(ctx, e, by, nil, body, by); err != nil {
		s.D.Log.Warn("could not say on an item's thread what became of it", "item", e.ID, "error", err)
		return
	}
	s.hint(e.ProjectID, hints.TopicOf(e.Archetype))
}

// phaseOf is the phase e's status starts; "" for none.
func phaseOf(e store.Entity) string {
	if e.Status == "" || lifecycle.RunsNoPhase(e.Archetype) {
		return ""
	}
	return lifecycle.PhaseStartedBy(e.Status)
}
