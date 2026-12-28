package work

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-integrations-golib/refs"

	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
)

// What the opening message of the delivery desk says of the work items and
// their threads (qits-5515).

// deskName is the delivery desk's name among the agents, and in a mention.
const deskName = "desk"

// ByDesk tells whether an author is the delivery desk: by the subjects of its
// tokens, also the older ones, and by its agent's id.
func (s Service) ByDesk(ctx context.Context) (func(author string) bool, error) {
	var known []string
	q := s.q()
	home, err := q.GetProjectBySlug(ctx, caller.PlatformProject)
	if err == nil {
		var a store.RunnerAgent
		if a, err = q.GetRunnerAgent(ctx, store.GetRunnerAgentParams{ProjectID: home.ID, Name: deskName}); err == nil {
			known = []string{a.AgentID, deref(a.TokenSubject)}
		}
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	return func(author string) bool {
		return author != "" && (agentOfToken(author) == deskName || slices.Contains(known, author))
	}, nil
}

// Unanswered is the newest comment of a thread, oldest first, that mentions
// @desk; ok is false when there is none, or the desk wrote that one or a later
// one.
func Unanswered[C any](thread []C, body func(C) string, byDesk func(C) bool) (asked C, ok bool) {
	for _, c := range thread {
		switch {
		case byDesk(c):
			ok = false
		case slices.Contains(refs.Mentions(body(c)), deskName):
			asked, ok = c, true
		}
	}
	return asked, ok
}

// Actor is who did something: either the agent working on an item (AgentOf)
// or a named person or agent (Name). Both are empty when nobody is known.
type Actor struct {
	Name    string
	AgentOf string
}

// String is how prose names the actor: "<item>'s agent", or Name.
func (a Actor) String() string {
	if a.AgentOf != "" {
		return agentOn(a.AgentOf)
	}
	return a.Name
}

// Who is how the desk reads who did something: a name, or the item an agent
// works on. principal is a username or the subject of a token, agentID the
// agent's id when it is known. Zero Actor when no name can be found.
func (s Service) Who(ctx context.Context, projectID, principal, agentID string) Actor {
	if principal != "" {
		// A token whose agent nobody knows has only its own name, which says nothing.
		if n := deref(s.authorName(ctx, projectID, principal)); n != "" && !strings.HasPrefix(n, "tok-") {
			return Actor{Name: n}
		}
	}
	if agentID == "" && uuidShape.MatchString(principal) {
		agentID = principal
	}
	if agentID == "" {
		return Actor{}
	}
	name := ""
	if h, err := s.D.Assignees.Agent(ctx, agentID, false); err == nil && h != nil {
		name = h.Name
	}
	name = cmp.Or(name, deref(readable(ptrTo(s.D.Agents().WorkOf(ctx, agentID)))))
	if _, _, item := resolve.ParseQualified(name); item {
		return Actor{AgentOf: name}
	}
	return Actor{Name: name}
}

func ptrTo(s string) *string { return &s }

// ToDesk is a work item with something for the desk to handle.
type ToDesk struct {
	ProjectID, QualifiedID, Title string
	// By is who asked, zero when no name is known, and At when.
	By Actor
	At time.Time
	// Reason is why the item is blocked; "" for none.
	Reason string
}

// MentionsToDesk are the comments to @desk that it did not answer, one an item,
// on the items of every project that are not VERIFIED or at an end: those since
// that time, newest first, and how many are older. Who asked is looked up for
// the first named of them.
func (s Service) MentionsToDesk(ctx context.Context, since time.Time, named int) (list []ToDesk, older int, err error) {
	byDesk, err := s.ByDesk(ctx)
	if err != nil {
		return nil, 0, err
	}
	rows, err := s.q().ListThreadsToDesk(ctx)
	if err != nil {
		return nil, 0, err
	}
	threads := map[string][]store.ListThreadsToDeskRow{}
	for _, c := range rows {
		threads[c.EntityID] = append(threads[c.EntityID], c)
	}
	var asked []store.ListThreadsToDeskRow
	var works []string
	for _, thread := range threads {
		c, ok := Unanswered(thread, func(c store.ListThreadsToDeskRow) string { return c.Body },
			func(c store.ListThreadsToDeskRow) bool { return byDesk(deref(c.Author)) })
		switch {
		case ok && c.CreatedAt.Before(since):
			older++
		case ok:
			asked = append(asked, c)
			if c.AuthorWorkID != nil {
				works = append(works, *c.AuthorWorkID)
			}
		}
	}
	slices.SortFunc(asked, func(a, b store.ListThreadsToDeskRow) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	agents := s.qualifiedWorks(ctx, works)
	out := make([]ToDesk, len(asked))
	for i, c := range asked {
		var by Actor
		if of := agents[deref(c.AuthorWorkID)]; of != "" {
			by = Actor{AgentOf: of}
		} else if i < named {
			by = s.Who(ctx, c.ProjectID, deref(c.Author), "")
		}
		out[i] = ToDesk{ProjectID: c.ProjectID, QualifiedID: renderQualified(c.Slug, c.Number), Title: c.Title, By: by, At: c.CreatedAt}
	}
	return out, older, nil
}

// BlockedWork are the items of every project that somebody blocked, the newest
// change first.
func (s Service) BlockedWork(ctx context.Context) ([]ToDesk, error) {
	rows, err := s.q().ListBlockedWork(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ToDesk, len(rows))
	for i, r := range rows {
		out[i] = ToDesk{ProjectID: r.ProjectID, QualifiedID: renderQualified(r.Slug, r.Number), Title: r.Title, Reason: deref(r.BlockedReason)}
	}
	return out, nil
}

// IssuesOfDesk are the open issues of every project that the desk filed, newest
// first.
func (s Service) IssuesOfDesk(ctx context.Context) ([]ToDesk, error) {
	byDesk, err := s.ByDesk(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.q().ListOpenIssueAuthors(ctx)
	if err != nil {
		return nil, err
	}
	out := []ToDesk{}
	for _, r := range rows {
		if byDesk(r.CreatedBy) {
			out = append(out, ToDesk{ProjectID: r.ProjectID, QualifiedID: renderQualified(r.Slug, r.Number), Title: r.Title, At: r.CreatedAt})
		}
	}
	return out, nil
}
