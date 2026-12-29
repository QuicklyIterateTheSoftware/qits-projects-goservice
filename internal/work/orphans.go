package work

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/assignees"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// Orphaned work (qits-5036): items that somebody holds who is gone. The read
// shows them at once; the sweep files one issue per project about those whose
// holder has been gone for OrphanedFor.

const (
	// OrphanSweepInterval is how often the sweep looks, unless configured.
	OrphanSweepInterval = 5 * time.Minute
	// OrphanedFor is how long a holder must be gone before the issue counts
	// the item.
	OrphanedFor = time.Hour
)

// OrphanIssueTitle is the title of a project's issue about its orphaned work.
// The delivery desk's prompt names it.
const OrphanIssueTitle = "Orphaned work needs a new holder"

// The shapes of the API, as docs/openapi.yml has them.
type (
	Orphan = apigen.OrphanedWork
)

// orphans are the project's items whose holder is gone and that no open
// external branch holds, by number; an *assignees.Unavailable when that cannot
// be known.
func (s Service) orphans(ctx context.Context, p store.Project) ([]store.Entity, error) {
	gone, err := s.holderGone(ctx, p)
	if err != nil {
		return nil, err
	}
	return s.withoutOpenExternal(ctx, p, gone)
}

// holderGone are the project's items whose holder is gone, by number, also
// those that an external branch holds.
func (s Service) holderGone(ctx context.Context, p store.Project) ([]store.Entity, error) {
	rows, err := s.q().ListHeldEntities(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	rows = slices.DeleteFunc(rows, func(e store.Entity) bool { return !permitsHolder(e.Archetype) })
	asked := make([]assignees.Held, len(rows))
	for i, e := range rows {
		asked[i] = assignees.Held{WorkID: e.ID, QualifiedID: resolve.ItemIn(p, e).QualifiedID, Type: deref(e.AssigneeType), ID: deref(e.AssigneeID),
			Name: deref(e.Assignee), Dispatched: !e.AssigneeClaimed}
	}
	gone, err := s.D.Assignees.Gone(ctx, assignees.Project{ID: p.ID, Slug: p.Slug}, asked)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(rows, func(e store.Entity) bool { return !gone[e.ID] }), nil
}

// holderOf is the gone holder that r was kept for.
func holderOf(r store.OrphanedWork) held { return held{&r.Assignee, r.AssigneeType, r.AssigneeID} }

// orphaned is GET /projects/{project}/work/orphaned, the newest change first.
func (s Service) orphaned(ctx context.Context, project string) ([]Orphan, error) {
	p, err := s.resolveProject(ctx, project)
	if err != nil {
		return nil, err
	}
	out, _, err := s.orphanedIn(ctx, p)
	return out, err
}

// orphanedAcross is GET /work/orphaned: orphaned of each project named, or of
// all, the newest change first; of one time by project, as each has them. What
// one project cannot tell, the whole cannot.
func (s Service) orphanedAcross(ctx context.Context, named []string) ([]Orphan, error) {
	projects, err := s.projectsNamed(ctx, named)
	if err != nil {
		return nil, err
	}
	type changed struct {
		orphan Orphan
		at     time.Time
	}
	var all []changed
	for _, p := range projects {
		of, gone, err := s.orphanedIn(ctx, p)
		if err != nil {
			return nil, err
		}
		for i, o := range of {
			all = append(all, changed{o, gone[i].UpdatedAt})
		}
	}
	slices.SortStableFunc(all, func(a, b changed) int { return b.at.Compare(a.at) })
	out := make([]Orphan, len(all))
	for i, c := range all {
		out[i] = c.orphan
	}
	return out, nil
}

// orphanedIn are the project's orphaned items, the newest change first, and the
// entity of each.
func (s Service) orphanedIn(ctx context.Context, p store.Project) ([]Orphan, []store.Entity, error) {
	gone, err := s.orphans(ctx, p)
	var down *assignees.Unavailable
	switch {
	case ctx.Err() != nil:
		return nil, nil, ctx.Err()
	case errors.As(err, &down):
		s.D.Log.Warn("the orphaned work of a project is not known", "project", p.Slug, "system", down.System, "error", down.Err)
		return nil, nil, &app.HTTPError{Status: http.StatusServiceUnavailable,
			Message: down.Why() + ", so it is not known which work is orphaned. Try again."}
	case err != nil:
		return nil, nil, err
	}
	out := []Orphan{}
	if len(gone) == 0 {
		return out, gone, nil
	}
	q := s.q()
	rows, err := attach(ctx, q, gone)
	if err != nil {
		return nil, nil, err
	}
	ids := make([]string, len(gone))
	for i, e := range gone {
		ids[i] = e.ID
	}
	needs, err := needsOf(ctx, q, ids)
	if err != nil {
		return nil, nil, err
	}
	kept, err := q.ListOrphanedWork(ctx, p.ID)
	if err != nil {
		return nil, nil, err
	}
	since := map[string]store.OrphanedWork{}
	for _, k := range kept {
		since[k.EntityID] = k
	}
	slices.SortStableFunc(gone, func(a, b store.Entity) int {
		return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), cmp.Compare(b.Number, a.Number))
	})
	now := s.D.Clock()
	known := make([]*row, 0, len(gone))
	sums := make([]Summary, len(gone))
	answered := make([]answer[Summary], len(gone))
	for i, e := range gone {
		known = append(known, rows[e.ID])
		sums[i] = rows[e.ID].summary(p.Slug, now, needs[e.ID])
		answered[i] = answer[Summary]{rows[e.ID], &sums[i]}
	}
	s.namedRows(ctx, map[string]string{p.ID: p.Slug}, known, answered...)
	for i, e := range gone {
		o := orphanOf(sums[i])
		if k, seen := since[e.ID]; seen && holderOf(k).same(heldBy(e)) {
			o.HolderGoneSince = events.Raw(k.GoneSince)
		}
		out = append(out, o)
	}
	return out, gone, nil
}

func orphanOf(s Summary) Orphan {
	return Orphan{Archetype: s.Archetype, ProjectSlug: s.ProjectSlug, Number: s.Number, QualifiedID: s.QualifiedID,
		Title: s.Title, Excerpt: s.Excerpt, Slug: s.Slug, Status: s.Status, StatusBefore: s.StatusBefore,
		TicketType: s.TicketType, Impetus: s.Impetus, Assignee: s.Assignee, AssigneeType: s.AssigneeType, AssigneeID: s.AssigneeID, CreatedBy: s.CreatedBy,
		SupersededByQualifiedID: s.SupersededByQualifiedID, ParentQualifiedID: s.ParentQualifiedID,
		Outcome: s.Outcome, RepositoryID: s.RepositoryID, RepositoryName: s.RepositoryName, ImplementedAt: s.ImplementedAt,
		ImplementingAt: s.ImplementingAt, Position: s.Position, Priority: s.Priority, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
		ChangedBy: s.ChangedBy, Blocked: s.Blocked, BlockSource: s.BlockSource, BlockReason: s.BlockReason, BlockedBy: s.BlockedBy, WaitingOn: s.WaitingOn,
		Tags: s.Tags, Needs: s.Needs, UnmetNeeds: s.UnmetNeeds,
		HolderGoneSince: nil}
}

// KeepSweepingOrphans runs SweepOrphans now and every interval until ctx ends.
func (s Service) KeepSweepingOrphans(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = OrphanSweepInterval
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		if err := s.SweepOrphans(ctx); err != nil && ctx.Err() == nil {
			s.D.Log.Warn("the sweep for orphaned work failed; tried again on the next one", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// SweepOrphans is one sweep over all projects. It does nothing while another
// replica sweeps. A project that fails is tried again on the next sweep.
func (s Service) SweepOrphans(ctx context.Context) error {
	return s.inTx(ctx, func(q *store.Queries) error {
		// This transaction holds the lock alone; every write has its own.
		if mine, err := q.TryOrphanedWorkSweep(ctx); err != nil || !mine {
			return err
		}
		projects, err := s.q().ListProjects(ctx)
		if err != nil {
			return err
		}
		for _, p := range projects {
			err := s.sweepOrphansOf(ctx, p)
			var down *assignees.Unavailable
			switch {
			case ctx.Err() != nil:
				return ctx.Err()
			case errors.As(err, &down):
				s.D.Log.Warn("the orphaned work of a project is not known; nothing was changed", "project", p.Slug,
					"system", down.System, "error", down.Err)
			case err != nil:
				s.D.Log.Warn("the orphaned work of a project could not be swept; tried again on the next sweep",
					"project", p.Slug, "error", err)
			}
		}
		return nil
	})
}

func (s Service) sweepOrphansOf(ctx context.Context, p store.Project) error {
	gone, err := s.orphans(ctx, p)
	if err != nil {
		return err
	}
	var kept map[string]store.OrphanedWork
	var issue *store.OrphanedWorkIssue
	err = s.inTx(ctx, func(q *store.Queries) error {
		kept, issue, err = keepOrphans(ctx, q, p.ID, gone, s.D.Clock())
		return err
	})
	if err != nil {
		return err
	}
	// due are the items the issue counts; unnamed those it does not name yet.
	var due, unnamed []store.Entity
	now := s.D.Clock()
	for _, e := range gone {
		k := kept[e.ID]
		if k.Answered || now.Before(k.GoneSince.Add(OrphanedFor)) {
			continue
		}
		due = append(due, e)
		if k.IssueID == nil {
			unnamed = append(unnamed, e)
		}
	}
	if len(due) == 0 {
		if issue == nil {
			return nil
		}
		return s.closeOrphanIssue(ctx, p, *issue)
	}
	more := issue != nil
	if issue == nil {
		if issue, err = s.openOrphanIssue(ctx, p, len(due)); err != nil {
			return err
		}
	} else if int(issue.Items) != len(due) {
		if err := s.recountOrphanIssue(ctx, p, *issue, len(due)); err != nil {
			return err
		}
	}
	if len(unnamed) == 0 {
		return nil
	}
	return s.nameOrphans(ctx, p, issue.IssueID, unnamed, more)
}

// keepOrphans brings what is remembered of the project in line with gone, the
// items whose holder is gone now. It answers what is remembered of each, and
// the project's open issue; nil for none.
func keepOrphans(ctx context.Context, q *store.Queries, projectID string, gone []store.Entity, now time.Time) (map[string]store.OrphanedWork, *store.OrphanedWorkIssue, error) {
	rows, err := q.ListOrphanedWork(ctx, projectID)
	if err != nil {
		return nil, nil, err
	}
	issue, closed, err := orphanIssueOf(ctx, q, projectID)
	if err != nil {
		return nil, nil, err
	}
	before := map[string]store.OrphanedWork{}
	for _, r := range rows {
		before[r.EntityID] = r
	}
	kept := map[string]store.OrphanedWork{}
	for _, e := range gone {
		k, seen := before[e.ID]
		delete(before, e.ID)
		was := k
		if !seen || !holderOf(k).same(heldBy(e)) {
			k = store.OrphanedWork{EntityID: e.ID, ProjectID: projectID, Assignee: *e.Assignee, AssigneeType: e.AssigneeType,
				AssigneeID: e.AssigneeID, GoneSince: now, Status: e.Status}
		}
		if closed != "" && deref(k.IssueID) == closed {
			k.Answered = true
		}
		if k.Status != e.Status {
			k.Status = e.Status
			if k.Answered {
				k.Answered, k.IssueID = false, nil
			}
		}
		kept[e.ID] = k
		if seen && k == was {
			continue
		}
		if err := q.SaveOrphanedWork(ctx, store.SaveOrphanedWorkParams(k)); err != nil {
			return nil, nil, err
		}
	}
	for id := range before {
		if err := q.DeleteOrphanedWork(ctx, id); err != nil {
			return nil, nil, err
		}
	}
	return kept, issue, nil
}

// orphanIssueOf is the project's open issue about orphaned work, nil for
// none. One that somebody closed is forgotten, and closed is its id.
func orphanIssueOf(ctx context.Context, q *store.Queries, projectID string) (open *store.OrphanedWorkIssue, closed string, err error) {
	issue, err := q.GetOrphanedWorkIssue(ctx, projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	e, err := q.GetEntity(ctx, issue.IssueID)
	if err != nil {
		return nil, "", err
	}
	if e.Status == lifecycle.Open {
		return &issue, "", nil
	}
	return nil, issue.IssueID, q.DeleteOrphanedWorkIssue(ctx, store.DeleteOrphanedWorkIssueParams{ProjectID: projectID, IssueID: issue.IssueID})
}

// openOrphanIssue files the project's issue and remembers it in the same
// transaction, so there is never a second open one.
func (s Service) openOrphanIssue(ctx context.Context, p store.Project, items int) (*store.OrphanedWorkIssue, error) {
	title, text := OrphanIssueTitle, s.orphanIssueText(p.Slug, items)
	made := &store.OrphanedWorkIssue{ProjectID: p.ID, Items: int32(items)}
	r, err := s.insert(ctx, Issues{S: s}.self(), apigen.ArchetypeIssue.String(), p.ID, newRow{title: &title, description: &text,
		also: func(q *store.Queries, id string) error {
			made.IssueID = id
			return q.InsertOrphanedWorkIssue(ctx, store.InsertOrphanedWorkIssueParams(*made))
		}}, nil)
	if err != nil {
		return nil, err
	}
	s.hint(p.ID, hints.TopicOf(apigen.ArchetypeIssue.String()))
	s.D.Log.Info("filed an issue about orphaned work", "issue", s.nameOf(ctx, r.Entity), "items", items)
	return made, nil
}

// lockOpenIssue is the issue, locked; ok is false when it is not open any
// more, so the next sweep decides anew.
func lockOpenIssue(ctx context.Context, q *store.Queries, id string) (e store.Entity, ok bool, err error) {
	e, err = q.GetEntityForUpdate(ctx, id)
	return e, err == nil && e.Status == lifecycle.Open, err
}

// recountOrphanIssue states the new number of items in the issue.
func (s Service) recountOrphanIssue(ctx context.Context, p store.Project, issue store.OrphanedWorkIssue, items int) error {
	text := s.orphanIssueText(p.Slug, items)
	err := s.inTx(ctx, func(q *store.Queries) error {
		_, open, err := lockOpenIssue(ctx, q, issue.IssueID)
		if err != nil || !open {
			return err
		}
		r, err := loadOne(ctx, q, issue.IssueID)
		if err != nil {
			return err
		}
		now := s.D.Clock()
		r.Description, r.UpdatedAt = &text, now
		if err := save(ctx, q, r.Entity); err != nil {
			return err
		}
		if err := auditRow(ctx, q, now, r, r.ID, "UPDATE", changedBy(Issues{S: s}.self())); err != nil {
			return err
		}
		return q.SetOrphanedWorkIssueItems(ctx, store.SetOrphanedWorkIssueItemsParams{ProjectID: p.ID, IssueID: issue.IssueID, Items: int32(items)})
	})
	if err == nil {
		s.hint(p.ID, hints.TopicOf(apigen.ArchetypeIssue.String()))
	}
	return err
}

var errIssueMoved = errors.New("the issue was closed, or names the items already")

// nameOrphans writes one comment on the issue that names the items, and
// remembers that in the same transaction.
func (s Service) nameOrphans(ctx context.Context, p store.Project, issueID string, items []store.Entity, more bool) error {
	issue, err := s.q().GetEntity(ctx, issueID)
	if err != nil {
		return err
	}
	ids := make([]string, len(items))
	for i, e := range items {
		ids[i] = e.ID
	}
	_, err = s.addComment(ctx, Issues{S: s}.self(), issue, orphanComment(p.Slug, items, more), func(q *store.Queries) error {
		if _, open, err := lockOpenIssue(ctx, q, issueID); err != nil || !open {
			return cmp.Or(err, errIssueMoved)
		}
		n, err := q.NameOrphanedWork(ctx, store.NameOrphanedWorkParams{IssueID: issueID, Ids: ids})
		if err == nil && int(n) != len(ids) {
			err = errIssueMoved
		}
		return err
	})
	return err
}

// orphanIssueDone is why the service resolves its issue.
const orphanIssueDone = "Nothing is left to answer: each item has a new holder or an open external branch, is unassigned, or is verified or closed."

// closeOrphanIssue resolves the project's issue: it counts no item any more.
func (s Service) closeOrphanIssue(ctx context.Context, p store.Project, issue store.OrphanedWorkIssue) error {
	if err := (Issues{S: s}).ResolveIssue(ctx, issue.IssueID, orphanIssueDone); err != nil {
		return err
	}
	return s.q().DeleteOrphanedWorkIssue(ctx, store.DeleteOrphanedWorkIssueParams{ProjectID: p.ID, IssueID: issue.IssueID})
}

// orphanIssueText is the issue's description, never longer than an issue's
// may be: a long link costs it the last sentence first.
func (s Service) orphanIssueText(slug string, items int) string {
	what := "1 item is"
	if items != 1 {
		what = strconv.Itoa(items) + " items are"
	}
	link := "/projects/" + slug + "/work/orphaned"
	if d := s.D.Config.Domain; d != "" {
		link = "https://qits." + d + link
	}
	head := what + " assigned to a user or an agent that is gone: " + link
	ask := " Answer here for each: a new holder, unassign, or drop."
	for _, text := range []string{head + ask + " To leave them all as they are, resolve this issue.", head + ask, head} {
		if utf8.RuneCountInString(text) <= lifecycle.IssueDescriptionLimit {
			return text
		}
	}
	return what + " assigned to a user or an agent that is gone." + ask
}

// orphanComment names the items, one a line. No title in it mentions anybody.
func orphanComment(slug string, items []store.Entity, more bool) string {
	var b strings.Builder
	b.WriteString("The holder of these items is gone")
	if more {
		b.WriteString(" too")
	}
	b.WriteString(":")
	for _, e := range items {
		b.WriteString("\n- " + renderQualified(slug, e.Number) + " (" + e.Status + ", held by " + goneHolder(deref(e.Assignee)) + "): " +
			quietLine(e.Title))
	}
	return b.String()
}

// tokenName is an assignee that is an agent's token, from before the ids.
var tokenName = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// goneHolder is the old holder as a person reads it: its name, never an id.
func goneHolder(name string) string {
	if tokenName.MatchString(name) {
		return "an agent without a name"
	}
	return quietLine(name)
}

// quietLine is text on one line, its @ not followed by a name.
func quietLine(text string) string {
	return strings.ReplaceAll(strings.Join(strings.Fields(text), " "), "@", "@ ")
}
