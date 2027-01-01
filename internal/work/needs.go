package work

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	eventstream "qits.wohlben.eu/qits-eventstream-golib"
	"qits.wohlben.eu/qits-integrations-golib/refs"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// The needs that are no work items (qits-5194): a release request, a branch
// and a date. They hold an item as a needed item does.
//
// What the states of a request and a branch mean is what they mean to
// `qits wait` (qits-workspaces, internal/waits):
//   - A request is met at FINALIZED, a branch at LIVE, also when that was so
//     before the need was stated.
//   - REJECTED, CONFLICTED and FAILED are not met yet: a push or a rerun goes on.
//   - WITHDRAWN is the end, and so is a branch deleted unreleased. The need can
//     no longer be met then. It does not count as met (so it still holds a
//     VERIFIED release), but it no longer holds the item out of the queue, and
//     the holder and the desk hear of it. Should such a branch be pushed again,
//     the need is open again.
//   - An OBSOLETE request's branches moved to its successor, so the need follows
//     them there.
//
// The state is read from qits-release, never taken from an event: right after
// the write, on each event about the request or the branch, and by a sweep, for
// the events that are missed. A need that is MET stays met.

// The states of qits-release that matter here.
const (
	requestFinalized = "FINALIZED"
	requestWithdrawn = "WITHDRAWN"
	requestObsolete  = "OBSOLETE"
	branchLive       = "LIVE"
	branchWithdrawn  = "WITHDRAWN"
)

const (
	// NeedsConsumer keys the listener's claims and watermark. It is storage: a
	// new value is a new consumer.
	NeedsConsumer = "projects-goservice-outside-needs"
	// NeedRenamesConsumer is that of needRenamesListener.
	NeedRenamesConsumer = "projects-goservice-need-renames"
	// NeedsSweepInterval is how often the requests and branches are read again;
	// needsRetryAfter how soon when one could not be read.
	NeedsSweepInterval = 10 * time.Minute
	needsRetryAfter    = time.Minute
	// maxFollowed bounds the successors followed from one request.
	maxFollowed = 20
	// maxNeedDetail is how much of a request's detail a reason quotes.
	maxNeedDetail = 160
)

// --- the wire form ------------------------------------------------------------------------

// The members of a need.
const (
	needItem       = "item"
	needStatus     = "status"
	needRequest    = "releaseRequest"
	needProject    = "project"
	needRepository = "repository"
	needBranch     = "branch"
	needAt         = "at"
)

var needMembers = map[string]string{needItem: needItem, needStatus: needItem, needRequest: needRequest, needProject: needBranch,
	needRepository: needBranch, needBranch: needBranch, needAt: needAt}

// needShapeRefusals are what is wrong with the members of one need: one that
// is unknown, one that must be a text, or members of two kinds.
func needShapeRefusals(where string, members ojson.Object) []string {
	var out, kinds []string
	for _, m := range members {
		kind, known := needMembers[m.Name]
		if !known {
			out = append(out, where+"."+m.Name+" is not a member of a need: item and status; releaseRequest; repository, branch"+
				" and project; or at")
			continue
		}
		if kind == needItem {
			if !slices.Contains(kinds, kind) {
				kinds = append(kinds, kind)
			}
			continue
		}
		if ojson.Kind(m.Value) == "null" {
			continue
		}
		if _, isText := ojson.Text(m.Value); !isText {
			out = append(out, where+"."+m.Name+" must be a string")
		}
		if !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	if len(kinds) > 1 {
		out = append(out, where+" names more than one kind of need; state each as an entry of its own")
	}
	return out
}

// outsideEntry is a need that is no item, as sent.
type outsideEntry struct {
	request, project, repository, branch, at string
	isRequest, isBranch                      bool
}

// outsideEntryOf reads a well-shaped need; nil for one of an item.
func outsideEntryOf(o ojson.Object) *outsideEntry {
	text := func(name string) (string, bool) {
		raw, ok := o.Get(name)
		if !ok {
			return "", false
		}
		s, isText := ojson.Text(raw)
		return strings.TrimSpace(s), isText
	}
	var e outsideEntry
	var isAt, a, b, c bool
	e.request, e.isRequest = text(needRequest)
	e.project, a = text(needProject)
	e.repository, b = text(needRepository)
	e.branch, c = text(needBranch)
	e.at, isAt = text(needAt)
	e.isBranch = a || b || c
	if !e.isRequest && !e.isBranch && !isAt {
		return nil
	}
	return &e
}

// outsideNeed is a stated need that is no item: its row, or a refusal, which
// follows the place of the need in the list.
type outsideNeed struct {
	row     store.WorkNeedOutside
	refusal string
}

func (o outsideNeed) words() string { return outsideWords(o.row) }

// outsideNeeds resolves the needs of one write.
type outsideNeeds struct {
	s                 Service
	projectID, selfID string
	read              bool
	held              []store.WorkNeedOutside
}

func (s Service) outsideNeeds(projectID, selfID string) *outsideNeeds {
	return &outsideNeeds{s: s, projectID: projectID, selfID: selfID}
}

// existing is the need the item has already that is like; it is not asked
// for again, so that a list can be written while a service is away.
func (o *outsideNeeds) existing(ctx context.Context, like func(store.WorkNeedOutside) bool) (*store.WorkNeedOutside, error) {
	if !o.read && o.selfID != "" {
		var err error
		if o.held, err = o.s.q().ListOutsideNeedsOf(ctx, []string{o.selfID}); err != nil {
			return nil, err
		}
	}
	o.read = true
	if i := slices.IndexFunc(o.held, like); i >= 0 {
		return &o.held[i], nil
	}
	return nil, nil
}

func (o *outsideNeeds) resolve(ctx context.Context, e outsideEntry) (outsideNeed, error) {
	switch {
	case e.isRequest:
		return o.request(ctx, e.request)
	case e.isBranch:
		return o.branch(ctx, e)
	}
	return dateNeed(e.at), nil
}

var requestID = regexp.MustCompile(`(?i)^[a-z0-9][a-z0-9-]{0,78}-rr-[0-9]{1,18}$`)

// request is a need of the release request ref names. It may be of another
// project: qits-release answers every reader for every project, so naming one
// tells the caller nothing they could not read there.
func (o *outsideNeeds) request(ctx context.Context, ref string) (outsideNeed, error) {
	if !requestID.MatchString(ref) && !uuidShape.MatchString(ref) {
		return outsideNeed{refusal: "." + needRequest + " " + shortened(ref) + " is not a release request's id, such as qits-ci-service-rr-12"}, nil
	}
	held, err := o.existing(ctx, func(n store.WorkNeedOutside) bool { return strings.EqualFold(deref(n.ReleaseRequest), ref) })
	if err != nil {
		return outsideNeed{}, err
	}
	if held != nil {
		return outsideNeed{row: *held}, nil
	}
	r, err := o.s.D.ReleasesOf().NeededRequest(ctx, ref)
	if err != nil {
		return outsideNeed{}, o.s.unread(ctx, "The release request "+ref+" could not be read from qits-release", err)
	}
	if r == nil {
		return outsideNeed{refusal: "." + needRequest + " " + ref + " is not a release request of this platform"}, nil
	}
	return outsideNeed{row: store.WorkNeedOutside{Kind: apigen.NeedKindReleaseRequest.String(), Key: "release-request " + r.QualifiedID, ReleaseRequest: &r.QualifiedID,
		CurrentStatus: r.State}}, nil
}

func (o *outsideNeeds) branch(ctx context.Context, e outsideEntry) (outsideNeed, error) {
	switch {
	case e.repository == "":
		return outsideNeed{refusal: "." + needRepository + " is missing: a branch of the same name can be in several repositories"}, nil
	case e.branch == "":
		return outsideNeed{refusal: "." + needBranch + " is missing: the branch's whole name, like ticket/qits-123"}, nil
	case len(e.branch) > 255 || strings.ContainsFunc(e.branch, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }):
		return outsideNeed{refusal: "." + needBranch + " " + shortened(e.branch) + " is not the name of a branch"}, nil
	}
	project := e.project
	if project == "" {
		project = o.projectID
	}
	held, err := o.existing(ctx, func(n store.WorkNeedOutside) bool {
		return n.Kind == apigen.NeedKindBranch.String() && *n.Branch == e.branch && (*n.Repository == e.repository || *n.RepositoryID == e.repository) &&
			(*n.ProjectID == project || *n.ProjectSlug == project)
	})
	if err != nil {
		return outsideNeed{}, err
	}
	if held != nil {
		return outsideNeed{row: *held}, nil
	}
	p, err := o.s.resolveProject(ctx, project)
	if err != nil {
		if transient(err) == nil {
			return outsideNeed{refusal: "." + needProject + " " + shortened(project) + " is not a project of this platform"}, nil
		}
		return outsideNeed{}, err
	}
	repo, err := resolve.Repository(ctx, o.s.D.Githost, p.Slug, e.repository)
	if err != nil {
		if transient(err) == nil {
			return outsideNeed{refusal: "." + needRepository + " " + shortened(e.repository) + " is not a repository of project " + p.Slug}, nil
		}
		return outsideNeed{}, o.s.unread(ctx, "The repository "+shortened(e.repository)+" could not be read from the git host", err)
	}
	if e.branch == repo.Main() || unfollowed.MatchString(e.branch) {
		return outsideNeed{refusal: "." + needBranch + " " + e.branch + " never becomes live by itself: qits-release follows the branches of" +
			" a request, not main, release/*, rel/*, maintenance/* or a tag. Need the release request instead."}, nil
	}
	name := deref(repo.Name)
	if name == "" {
		name = repo.ID
	}
	return outsideNeed{row: store.WorkNeedOutside{Kind: apigen.NeedKindBranch.String(), Key: "branch " + e.branch + " in " + repo.ID, ProjectID: &p.ID,
		ProjectSlug: &p.Slug, RepositoryID: &repo.ID, Repository: &name, Branch: &e.branch}}, nil
}

// unfollowed are the branches no delivery is recorded of (qits-release's
// trackedBranch), but the main branch.
var unfollowed = regexp.MustCompile(`^(?:release/|rel/|maintenance/|refs/)`)

func dateNeed(at string) outsideNeed {
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return outsideNeed{refusal: "." + needAt + " " + shortened(at) + " is not a time with its zone, such as 2026-12-25T11:34:00Z or" +
			" 2026-12-25T12:34:00+01:00"}
	}
	t = t.UTC().Truncate(time.Microsecond)
	return outsideNeed{row: store.WorkNeedOutside{Kind: apigen.NeedKindDate.String(), Key: "date " + events.Instant(t), DueAt: &t}}
}

// unread is the answer when a service that has to say what a need names does
// not: the write is refused, because a name that is wrong would hold the item
// for ever.
func (s Service) unread(ctx context.Context, what string, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.D.Log.Warn("a need could not be checked, so it is refused", "what", what, "error", err)
	return app.Errorf(http.StatusServiceUnavailable, "%s, so the need was not checked and nothing was written. Try again.", what)
}

// shortened is a caller's text in a refusal.
func shortened(s string) string {
	if s == "" {
		return "''"
	}
	if r := []rune(s); len(r) > 100 {
		return string(r[:100]) + "…"
	}
	return s
}

// --- the rows -----------------------------------------------------------------------------

// writeOutsideNeeds replaces the item's needs that are no items.
func writeOutsideNeeds(ctx context.Context, q *store.Queries, id string, needs []stated, at time.Time) error {
	keys := []string{}
	for _, n := range needs {
		if n.outside != nil {
			keys = append(keys, n.outside.row.Key)
		}
	}
	if err := q.DeleteOutsideNeedsBut(ctx, store.DeleteOutsideNeedsButParams{EntityID: id, Keys: keys}); err != nil {
		return err
	}
	for _, n := range needs {
		if n.outside == nil {
			continue
		}
		r := n.outside.row
		if err := q.InsertOutsideNeed(ctx, store.InsertOutsideNeedParams{EntityID: id, Key: r.Key, Kind: r.Kind,
			ReleaseRequest: r.ReleaseRequest, ProjectID: r.ProjectID, ProjectSlug: r.ProjectSlug, RepositoryID: r.RepositoryID,
			Repository: r.Repository, Branch: r.Branch, DueAt: r.DueAt, CurrentStatus: r.CurrentStatus, CreatedAt: at}); err != nil {
			return err
		}
	}
	return nil
}

func withOutside(all map[string][]need, rows []store.WorkNeedOutside) map[string][]need {
	for _, r := range rows {
		all[r.EntityID] = append(all[r.EntityID], need{NeedRef: outsideRef(r), branch: app.ItemBranch{RepositoryID: deref(r.RepositoryID), Branch: deref(r.Branch)}})
	}
	return all
}

// outsideRef is the row as an answer has it.
func outsideRef(r store.WorkNeedOutside) NeedRef {
	n := NeedRef{QualifiedID: r.ReleaseRequest, Title: capital(outsideWords(r)), CurrentStatus: r.CurrentStatus,
		Status: wantedOf(r), Met: r.State == apigen.NeedStateMet.String(), Kind: enum.Of(apigen.ParseNeedKind, r.Kind), State: enum.Of(apigen.ParseNeedState, r.State),
		Reason: deref(r.Reason), ReleaseRequest: deref(r.ReleaseRequest), Project: deref(r.ProjectSlug), Repository: deref(r.Repository),
		Branch: deref(r.Branch), At: r.DueAt}
	if r.DueAt != nil {
		at := r.DueAt.UTC()
		n.At = &at
	}
	return n
}

func wantedOf(r store.WorkNeedOutside) string {
	switch r.Kind {
	case apigen.NeedKindReleaseRequest.String():
		return requestFinalized
	case apigen.NeedKindBranch.String():
		return branchLive
	}
	return events.Instant(*r.DueAt)
}

// outsideWords is the need in words, in a sentence.
func outsideWords(r store.WorkNeedOutside) string {
	switch r.Kind {
	case apigen.NeedKindReleaseRequest.String():
		out := "release request " + *r.ReleaseRequest
		if r.Follows != nil {
			out += " (now " + *r.Follows + ")"
		}
		return out
	case apigen.NeedKindBranch.String():
		return "branch " + *r.Branch + " in " + *r.ProjectSlug + "/" + *r.Repository
	}
	return "date " + dateWords(*r.DueAt)
}

func dateWords(t time.Time) string {
	t = t.UTC()
	if t.Truncate(time.Minute).Equal(t) {
		return t.Format("2006-01-02 15:04 UTC")
	}
	return t.Format("2006-01-02 15:04:05 UTC")
}

func capital(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

// describeOutside is the need in a list of what is unmet.
func describeOutside(n NeedRef) string {
	what := strings.ToLower(n.Title[:1]) + n.Title[1:]
	if n.Kind == apigen.NeedKindDate {
		return "the " + what
	}
	now := n.CurrentStatus
	if now == "" {
		now = "in no release request yet"
	}
	if n.State == apigen.NeedStateImpossible {
		now = "it can no longer be met: " + n.Reason
	} else {
		now = "now " + now
	}
	return what + " at " + n.Status + " (" + now + ")"
}

// --- what a need's state is now -----------------------------------------------------------

// reading is a need as it is now.
type reading struct {
	state, current, reason string
	follows                *string
}

// readNeed reads the state of r. An error says nothing about it.
func (s Service) readNeed(ctx context.Context, r store.WorkNeedOutside, now time.Time) (reading, error) {
	switch r.Kind {
	case apigen.NeedKindReleaseRequest.String():
		return s.readRequest(ctx, *r.ReleaseRequest)
	case apigen.NeedKindBranch.String():
		return s.readBranch(ctx, r)
	}
	if now.Before(*r.DueAt) {
		return reading{state: apigen.NeedStateOpen.String()}, nil
	}
	return reading{state: apigen.NeedStateMet.String()}, nil
}

func (s Service) readRequest(ctx context.Context, ref string) (reading, error) {
	first, err := s.D.ReleasesOf().NeededRequest(ctx, ref)
	if err != nil {
		return reading{}, err
	}
	if first == nil {
		return reading{state: apigen.NeedStateImpossible.String(), reason: "qits-release knows no release request " + ref + " any more"}, nil
	}
	at := first
	var out reading
	name := "release request " + first.QualifiedID
	for followed := 0; at.State == requestObsolete && at.SupersededBy != ""; followed++ {
		if followed == maxFollowed {
			return reading{}, fmt.Errorf("release request %s has more than %d successors", ref, maxFollowed)
		}
		next, err := s.D.ReleasesOf().NeededRequest(ctx, at.SupersededBy)
		if err != nil {
			return reading{}, err
		}
		if next == nil {
			break // it stays OBSOLETE, with no successor to follow
		}
		at = next
		out.follows = &at.QualifiedID
		name = "release request " + first.QualifiedID + " was replaced by " + at.QualifiedID + ", which"
	}
	out.state, out.current = apigen.NeedStateOpen.String(), at.State
	switch at.State {
	case requestFinalized:
		for _, b := range first.Branches {
			if out.follows != nil && b != "main" && !slices.Contains(at.Branches, b) {
				out.state, out.reason = apigen.NeedStateImpossible.String(), name+" was released without its branch "+b
				return out, nil
			}
		}
		out.state = apigen.NeedStateMet.String()
	case requestWithdrawn:
		out.state, out.reason = apigen.NeedStateImpossible.String(), name+" was withdrawn"+quotedDetail(at.Detail)
	case requestObsolete:
		out.state, out.reason = apigen.NeedStateImpossible.String(), name+" is obsolete, and no other one took its branches over"
	}
	return out, nil
}

// quotedDetail is qits-release's own text in a reason: one line, cut short,
// with nothing in it that a comment would read as a mention or as markup.
func quotedDetail(detail string) string {
	detail = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r):
			return ' '
		case r == '@' || r == '`':
			return -1
		}
		return r
	}, detail)), " ")
	if r := []rune(detail); len(r) > maxNeedDetail {
		detail = string(r[:maxNeedDetail]) + "…"
	}
	if detail == "" {
		return ""
	}
	return " (" + detail + ")"
}

func (s Service) readBranch(ctx context.Context, r store.WorkNeedOutside) (reading, error) {
	b, err := s.D.ReleasesOf().NeededBranch(ctx, app.NeededBranch{ProjectID: *r.ProjectID, ProjectSlug: *r.ProjectSlug,
		Repository: *r.Repository, Branch: *r.Branch})
	if err != nil {
		return reading{}, err
	}
	out := reading{state: apigen.NeedStateOpen.String(), current: b.Step}
	switch {
	case b.Step == branchLive:
		out.state = apigen.NeedStateMet.String()
	case b.Step == branchWithdrawn:
		out.state, out.reason = apigen.NeedStateImpossible.String(), "branch "+*r.Branch+" was withdrawn from its release request"
		if b.Request != "" {
			out.reason = "branch " + *r.Branch + " was withdrawn from release request " + b.Request
		}
	case b.Dropped:
		out.state, out.reason = apigen.NeedStateImpossible.String(), "branch "+*r.Branch+" was deleted before it was released"
	}
	return out, nil
}

// --- settling -----------------------------------------------------------------------------

// checkNeeds reads the needs and settles them, one item at a time. atWrite: a
// caller states them just now, and sees in the answer what is met. It answers
// whether each could be read; an error is the database's.
func (s Service) checkNeeds(ctx context.Context, rows []store.WorkNeedOutside, atWrite bool) (all bool, err error) {
	now := s.D.Clock()
	type answer struct {
		r   reading
		err error
	}
	read := map[string]answer{} // several items can need the same
	var order []string
	items := map[string]map[string]reading{}
	all = true
	for _, r := range rows {
		a, known := read[r.Key]
		if !known {
			a.r, a.err = s.readNeed(ctx, r, now)
			read[r.Key] = a
			if a.err != nil {
				s.D.Log.Warn("a need could not be read; it is asked for again", "need", r.Key, "error", a.err)
			}
		}
		if a.err != nil {
			all = false
			continue
		}
		if items[r.EntityID] == nil {
			items[r.EntityID] = map[string]reading{}
			order = append(order, r.EntityID)
		}
		items[r.EntityID][r.Key] = a.r
	}
	for _, id := range order {
		err = errors.Join(err, s.settle(ctx, id, items[id], atWrite))
	}
	return all, err
}

// settle writes what was read of the item's needs, tells the holder when the
// last need is met now or one can no longer be met, publishes WorkNeedMet, and
// resumes the run the needs held. The item's row is locked meanwhile, so of
// two needs that are met at once the second is the last one. The comment is
// written with the state: a restart neither loses nor repeats it.
func (s Service) settle(ctx context.Context, id string, read map[string]reading, atWrite bool) error {
	now := s.D.Clock()
	var e store.Entity
	var said *toldComment
	var met, ended []store.WorkNeedOutside
	allMet, noOpen, changed := false, false, false
	err := s.inTx(ctx, func(q *store.Queries) error {
		var err error
		if e, err = q.GetEntityForUpdate(ctx, id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil // it was deleted meanwhile
			}
			return err
		}
		rows, err := q.ListOutsideNeedsOf(ctx, []string{id})
		if err != nil {
			return err
		}
		for _, r := range rows {
			n, ok := read[r.Key]
			if !ok || r.State == apigen.NeedStateMet.String() {
				continue
			}
			before := r.State
			if before == n.state && r.CurrentStatus == n.current && deref(r.Reason) == n.reason && deref(r.Follows) == deref(n.follows) {
				continue
			}
			changed = true
			r.State, r.CurrentStatus, r.Reason, r.Follows = n.state, n.current, nil, n.follows
			if n.reason != "" {
				r.Reason = &n.reason
			}
			if err := q.SetOutsideNeed(ctx, store.SetOutsideNeedParams{EntityID: id, Key: r.Key, State: r.State,
				CurrentStatus: r.CurrentStatus, Reason: r.Reason, Follows: r.Follows, ChangedAt: now}); err != nil {
				return err
			}
			switch {
			case n.state == apigen.NeedStateMet.String():
				met = append(met, r)
			case n.state == apigen.NeedStateImpossible.String() && before != apigen.NeedStateImpossible.String():
				ended = append(ended, r)
			}
		}
		if len(met) == 0 && len(ended) == 0 {
			return nil
		}
		needs, err := needsOf(ctx, q, []string{id})
		if err != nil {
			return err
		}
		allMet = unmet(needs[id]) == 0
		remainingOpen := openNeeds(needs[id])
		noOpen = remainingOpen == 0
		if noOpen {
			if err := q.SetOutsideNeedsTold(ctx, store.SetOutsideNeedsToldParams{Ids: []string{id}, ToldAt: &now}); err != nil {
				return err
			}
		}
		if closed(e) {
			return nil
		}
		switch {
		case len(ended) > 0:
			said, err = s.writeToHolder(ctx, q, e, true, impossibleText(e, remainingOpen, ended))
		case noOpen && !atWrite:
			said, err = s.writeToHolder(ctx, q, e, false, metText(e, met, allMet))
		}
		return err
	})
	if err != nil {
		return err
	}
	if changed {
		s.hint(e.ProjectID, hints.TopicOf(e.Archetype))
	}
	s.announce(ctx, said)
	if atWrite || closed(e) {
		return nil // who wrote it resumes the run
	}
	for _, r := range met {
		s.publishMet(ctx, e, r, allMet, now)
	}
	if len(met) > 0 && allMet && lifecycle.RunsPhases(e.Archetype) && !blockOf(e, now, nil).blocked {
		s.signalTheAgent(ctx, e, now)
	}
	if noOpen && (len(met) > 0 || len(ended) > 0) {
		s.resumeHeld(ctx, id, platform)
	}
	return nil
}

func closed(e store.Entity) bool {
	return e.Status == lifecycle.Dropped || lifecycle.IsTerminal(e.Status)
}

func (s Service) publishMet(ctx context.Context, e store.Entity, r store.WorkNeedOutside, allMet bool, now time.Time) {
	ev := events.WorkNeedMet{ProjectID: s.slugOrID(ctx, e.ProjectID), EntityID: e.ID, QualifiedID: qualify(s.slugOf(ctx, e.ProjectID), e.Number),
		NeededQualifiedID: r.ReleaseRequest, Status: wantedOf(r), NeededStatus: r.CurrentStatus, AllMet: allMet, MetAt: events.Instant(now),
		Kind: r.Kind, ReleaseRequest: deref(r.ReleaseRequest), NeededProject: deref(r.ProjectSlug), Repository: deref(r.Repository),
		Branch: deref(r.Branch)}
	if r.Kind == apigen.NeedKindDate.String() {
		ev.NeededStatus, ev.At = ev.Status, ev.Status
	}
	s.D.Publisher().Publish(ctx, events.NameWorkNeedMet, now, ev)
}

// readStatedNeeds reads the needs a write stated just now, once they are
// stored: what happens to them from here on comes as an event. What cannot be
// read is asked for again.
func (s Service) readStatedNeeds(ctx context.Context, id string, needs []stated) {
	if !slices.ContainsFunc(needs, func(n stated) bool { return n.outside != nil }) {
		return
	}
	rows, err := s.q().ListOutsideNeedsOf(ctx, []string{id})
	all := false
	if err == nil {
		rows = slices.DeleteFunc(rows, func(r store.WorkNeedOutside) bool { return r.State == apigen.NeedStateMet.String() })
		all, err = s.checkNeeds(ctx, rows, true)
	}
	if err != nil {
		s.D.Log.Warn("the needs just stated could not be settled; they are read again", "item", id, "error", err)
	}
	s.D.NeedsChanged(!all || err != nil)
}

// --- who is told --------------------------------------------------------------------------

// toldComment is a comment of the platform's that is stored and not announced yet.
type toldComment struct {
	e    store.Entity
	cm   store.EntityComment
	root string
}

// writeToHolder stores the platform's comment about e's needs, for whoever holds e: the
// thread is where people read, and an agent that holds the item, or is
// mentioned, gets a turn of it. An item that nobody holds is the desk's.
func (s Service) writeToHolder(ctx context.Context, q *store.Queries, e store.Entity, desk bool, text string) (*toldComment, error) {
	root, err := auditRoot(ctx, q, e.ID)
	if err != nil {
		return nil, err
	}
	holder := e
	if strings.TrimSpace(deref(e.Assignee)) == "" && root != e.ID {
		if holder, err = q.GetEntity(ctx, root); err != nil {
			return nil, err
		}
	}
	to := ""
	switch name := strings.TrimSpace(deref(holder.Assignee)); {
	case name == "":
		desk = true
		text += " Nobody holds this " + strings.ToLower(e.Archetype) + "."
	case len(refs.Mentions("@"+name)) == 1 && strings.EqualFold(refs.Mentions("@" + name)[0], name):
		to = "@" + name + " "
	default:
		to = name + ": "
	}
	if desk && !strings.EqualFold(to, "@desk ") {
		to = "@desk " + to
	}
	self := caller.Self(platform)
	now := s.D.Clock()
	w := &toldComment{e: e, cm: store.EntityComment{ID: newID(), EntityID: e.ID, Author: commentAuthor(self), Body: to + text, CreatedAt: now, UpdatedAt: now}}
	return w, s.insertComment(ctx, q, w.cm, changedBy(self), &w.root)
}

func (s Service) announce(ctx context.Context, w *toldComment) {
	if w != nil {
		s.announceComment(ctx, caller.Self(platform), w.e, w.cm, w.root)
	}
}

func metText(e store.Entity, last []store.WorkNeedOutside, allMet bool) string {
	parts := make([]string, len(last))
	for i, r := range last {
		switch r.Kind {
		case apigen.NeedKindReleaseRequest.String():
			parts[i] = outsideWords(r) + " is FINALIZED"
		case apigen.NeedKindBranch.String():
			parts[i] = outsideWords(r) + " is live"
		default:
			parts[i] = "the " + outsideWords(r) + " has passed"
		}
	}
	noun := strings.ToLower(e.Archetype)
	if !allMet {
		return "No open need holds this " + noun + " any more: " + strings.Join(parts, ", ") + " (another need can no longer be met)."
	}
	return "All that this " + noun + " waits for is met now: " + strings.Join(parts, ", ") + "."
}

func impossibleText(e store.Entity, remainingOpen int, ended []store.WorkNeedOutside) string {
	parts := make([]string, len(ended))
	for i, r := range ended {
		parts[i] = outsideWords(r) + " (" + deref(r.Reason) + ")"
	}
	return inVainText(e, remainingOpen, parts...)
}

func inVainText(e store.Entity, remainingOpen int, parts ...string) string {
	noun := strings.ToLower(e.Archetype)
	head := "This " + noun + " waits for something that can no longer be met: " + strings.Join(parts, ", ") + "."
	switch {
	case e.Status == lifecycle.Verified:
		return head + " It does not count as met, so the release of this " + noun + " stays held until its needs are changed."
	case remainingOpen > 0:
		return head + " It does not count as met and no longer holds the " + noun + " out of the queue, though other open needs still do."
	default:
		return head + " It does not count as met and no longer holds the " + noun + " out of the queue — reassess whether it can proceed, or set a new need and give it back."
	}
}

// tellMetByItem tells the holder of an item whose last open need was a work
// item that no open need remains. An agent hears of each needed item's moves
// already, so it is told only when the item also waits for something else; a
// person always. An item that was given back has no holder who would hear of
// it: the desk does. A note is always told, also while other needs are open.
func (s Service) tellMetByItem(ctx context.Context, id, note string) {
	var said *toldComment
	err := s.inTx(ctx, func(q *store.Queries) error {
		e, err := q.GetEntityForUpdate(ctx, id)
		if err != nil || closed(e) {
			return err
		}
		needs, err := needsOf(ctx, q, []string{id})
		if err != nil {
			return err
		}
		if openNeeds(needs[id]) > 0 {
			if note != "" {
				said, err = s.writeToHolder(ctx, q, e, false, note)
			}
			return err
		}
		rows, err := q.ListOutsideNeedsOf(ctx, []string{id})
		if err != nil {
			return err
		}
		untold := slices.ContainsFunc(rows, func(r store.WorkNeedOutside) bool { return r.ToldAt == nil })
		person := deref(e.AssigneeType) == apigen.AssigneeTypeUser.String() && strings.TrimSpace(deref(e.Assignee)) != ""
		returned := e.ReturnedAt != nil && blank(e.Assignee)
		if note == "" && !returned && (len(rows) > 0 && !untold || len(rows) == 0 && !person) {
			return nil
		}
		now := s.D.Clock()
		if err := q.SetOutsideNeedsTold(ctx, store.SetOutsideNeedsToldParams{Ids: []string{id}, ToldAt: &now}); err != nil {
			return err
		}
		text := "All that this " + strings.ToLower(e.Archetype) + " waits for is met now."
		if unmet(needs[id]) > 0 {
			text = "No open need holds this " + strings.ToLower(e.Archetype) + " any more (another need can no longer be met)."
		}
		if note != "" {
			text += " " + note
		}
		said, err = s.writeToHolder(ctx, q, e, false, text)
		return err
	})
	if err != nil {
		s.D.Log.Warn("the holder of an item was not told that its needs are met", "item", id, "error", err)
		return
	}
	s.announce(ctx, said)
}

// --- when they are read again -------------------------------------------------------------

// needsListener reads the needs a release request's or a branch's event is
// about. A state that cannot be read is no failure of the event, which would
// hold up all that follow it: the loop asks again soon.
func (s Service) needsListener() eventstream.Listener {
	return eventstream.Listener{
		ConsumerID: NeedsConsumer,
		Names:      []string{events.NameReleaseRequestStateChanged, "BranchDeliveryChanged"},
		Handle: func(ctx context.Context, _ pgx.Tx, f eventstream.Frame) error {
			rows, err := s.needsNamedBy(ctx, f)
			if err != nil || len(rows) == 0 {
				return err
			}
			all, err := s.checkNeeds(ctx, rows, false)
			if !all {
				s.D.NeedsChanged(true)
			}
			return err
		},
	}
}

func (s Service) needsNamedBy(ctx context.Context, f eventstream.Frame) ([]store.WorkNeedOutside, error) {
	if f.Name == events.NameReleaseRequestStateChanged {
		var ev events.ReleaseRequestStateChanged
		if err := f.Decode(&ev); err != nil || ev.ReleaseRequestQualifiedID == "" {
			s.D.Log.Warn("an unreadable ReleaseRequestStateChanged is skipped", "event", f.ID, "error", err)
			return nil, nil
		}
		return s.q().ListOutsideNeedsOfRequest(ctx, &ev.ReleaseRequestQualifiedID)
	}
	var ev branchDeliveryChanged
	if err := f.Decode(&ev); err != nil || ev.Named() == "" || ev.Repository == "" || ev.Branch == "" {
		s.D.Log.Warn("an unreadable BranchDeliveryChanged is skipped", "event", f.ID, "error", err)
		return nil, nil
	}
	project := ev.Named()
	return s.q().ListOutsideNeedsOfBranch(ctx, store.ListOutsideNeedsOfBranchParams{Project: &project, Repository: &ev.Repository, Branch: &ev.Branch})
}

// needRenamesListener has the needs of a branch follow the name of its
// repository: qits-release's events and rows have the new one from then on
// (qits-5157). Until both have heard of the rename the need finds no delivery
// and stays open; the sweep reads it again.
func (s Service) needRenamesListener() eventstream.Listener {
	return eventstream.Listener{
		ConsumerID: NeedRenamesConsumer,
		Names:      []string{"RepositoryRenamed"},
		Handle: func(ctx context.Context, _ pgx.Tx, f eventstream.Frame) error {
			var ev struct {
				ProjectID string `json:"projectId"` // the project's slug
				OldName   string `json:"oldName"`
				NewName   string `json:"newName"`
				RenamedAt string `json:"renamedAt"`
			}
			if err := f.Decode(&ev); err != nil || ev.ProjectID == "" || ev.OldName == "" || ev.NewName == "" {
				s.D.Log.Warn("an unreadable RepositoryRenamed is skipped", "event", f.ID, "error", err)
				return nil
			}
			at, err := time.Parse(time.RFC3339Nano, ev.RenamedAt)
			if err != nil {
				at = f.OccurredAt
			}
			n, err := s.q().RenameNeededRepository(ctx, store.RenameNeededRepositoryParams{Project: &ev.ProjectID,
				OldName: &ev.OldName, NewName: &ev.NewName, RenamedAt: at})
			if err == nil && n > 0 {
				s.D.Log.Info("needs follow their renamed repository", "project", ev.ProjectID, "from", ev.OldName, "to", ev.NewName, "needs", n)
			}
			return err
		},
	}
}

// SweepNeeds reads every open need of a request or a branch again, for the
// events that were missed. It answers whether each could be read.
func (s Service) SweepNeeds(ctx context.Context) bool {
	rows, err := s.q().ListOpenOutsideNeeds(ctx)
	all := false
	if err == nil {
		all, err = s.checkNeeds(ctx, rows, false)
	}
	if err != nil {
		s.D.Log.Warn("the sweep of the needs failed; it runs again soon", "error", err)
	}
	return all && err == nil
}

// settleDates settles the dates that have passed and answers when the next one
// is due; nil for none.
func (s Service) settleDates(ctx context.Context) (*time.Time, error) {
	now := s.D.Clock()
	rows, err := s.q().ListDueNeeds(ctx, &now)
	if err != nil {
		return nil, err
	}
	if _, err := s.checkNeeds(ctx, rows, false); err != nil {
		return nil, err
	}
	next, err := s.q().NextDueNeed(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return next, err
}

// KeepNeeds settles each date when it is due, and sweeps the other needs at the
// start and every interval, until ctx ends. It sleeps until the next of the two;
// a write that states a date wakes it (Deps.NeedsChanged). The dates are rows,
// so one that passes while the service is down is settled at the start.
func (s Service) KeepNeeds(ctx context.Context, interval time.Duration) {
	wake, unread := s.D.NeedsWake()
	soon := min(needsRetryAfter, interval)
	sweepAt := s.D.Clock()
	for {
		if now := s.D.Clock(); !now.Before(sweepAt) {
			sweepAt = now.Add(interval)
			if !s.SweepNeeds(ctx) {
				sweepAt = now.Add(soon)
			}
		}
		until := sweepAt
		next, err := s.settleDates(ctx)
		if err != nil && ctx.Err() == nil {
			s.D.Log.Warn("the dates that items wait for could not be settled; tried again soon", "error", err)
			unreadAt := s.D.Clock().Add(soon)
			next = &unreadAt
		}
		if next != nil && next.Before(until) {
			until = *next
		}
		timer := time.NewTimer(max(until.Sub(s.D.Clock()), time.Millisecond))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		case <-wake:
			timer.Stop()
		}
		if at := s.D.Clock().Add(soon); unread() && at.Before(sweepAt) {
			sweepAt = at
		}
	}
}
