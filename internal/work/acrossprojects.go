package work

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/githost"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The release of an item whose branches are in several projects (qits-5428). A
// branch belongs to the item by its name (app.BranchOfItem), in every project.
// Each project is asked for apart, with its own wrapper last, and none waits
// for another; the item is released when all of them are.

// errNoProject is a project that qits-workspaces names and this service has
// not: renamed or deleted a moment ago. It is not known then whose the branch is.
var errNoProject = errors.New("no project has the slug qits-workspaces has")

// itemProjects are the repositories of an item's own project and of the others
// its branches are in, each project's read once.
type itemProjects struct {
	s      Service
	own    *projectRepositories
	others map[string]*projectRepositories // by the project's id
}

func (s Service) projectsOf(e store.Entity) *itemProjects {
	return &itemProjects{s: s, own: s.repositoriesOf(e.ProjectID), others: map[string]*projectRepositories{}}
}

// other are the repositories of the project with this id.
func (p *itemProjects) other(projectID string) *projectRepositories {
	if p.others[projectID] == nil {
		p.others[projectID] = p.s.repositoriesOf(projectID)
	}
	return p.others[projectID]
}

// isOther: r is named in a project that is not the item's own. The own
// project's repositories must have been read.
func (p *itemProjects) isOther(r workspaces.Repository) bool {
	return !r.Gone && r.ProjectSlug != "" && r.ProjectSlug != p.own.slug
}

// find is the repository that r names, with those of its project; the errors are
// projectRepositories.find's. One without a project's slug is looked for in the
// item's own.
func (p *itemProjects) find(ctx context.Context, r workspaces.Repository) (*projectRepositories, githost.Repository, error) {
	if err := githost.Insist(ctx, func() error { return p.own.read(ctx) }); err != nil {
		return p.own, githost.Repository{}, err
	}
	in := p.own
	if p.isOther(r) {
		project, err := p.s.q().GetProjectBySlug(ctx, r.ProjectSlug)
		if errors.Is(err, pgx.ErrNoRows) {
			err = errNoProject
		}
		if err != nil {
			return nil, githost.Repository{}, err
		}
		in = p.other(project.ID)
	}
	repo, err := in.find(ctx, r)
	return in, repo, err
}

// verifiedItems are a VERIFIED item in its own project and in each other one
// that has a branch of it, by the project's slug.
type verifiedItems struct {
	own    app.VerifiedItem
	others []app.VerifiedItem
	// unread is what could not be read of other projects, a sentence each.
	unread app.Released
	// ledger is why it is not known which other projects have a branch.
	ledger error
	// alone: no agent was started for the item.
	alone bool
	// agents is why the item's agents are not known.
	agents error
	// swept: every repository was read for the item's branches.
	swept bool
}

// each changes the item in every project.
func (v *verifiedItems) each(change func(*app.VerifiedItem)) {
	change(&v.own)
	for i := range v.others {
		change(&v.others[i])
	}
}

// verifiedItem is the item's side of Java PhaseAdvance.releaseAgentBranches:
// e's branches, by project. When ok is false they are not known, and held says
// why. What is not known of another project alone is in unread and ledger.
//
// The release of an item that is due (qits-5420) needs no agent: the branch with
// exactly its name is asked for, wherever the ledger or, with everywhere, the git
// host has it, and the ones its agents pushed; and of these only what was there
// when it was moved to VERIFIED (releasefixed.go). again is false in that move
// alone. Any other branch of its name is Listed. Of an item that was VERIFIED
// before that, only the branches its agents pushed are asked for; one with no
// agent is ReadOnly.
func (s Service) verifiedItem(ctx context.Context, e store.Entity, again, everywhere bool) (item verifiedItems, held app.Released, ok bool) {
	due := e.ReleaseDueAt != nil
	failed := func(err error, sentence string) (verifiedItems, app.Released, bool) {
		return verifiedItems{}, app.Released{Held: []string{sentence}, Failed: true, Cause: err}, false
	}
	noun := strings.ToLower(e.Archetype)
	read, err := s.D.Agents().ReadAgents(ctx, []workspaces.Item{s.itemOf(ctx, e)})
	if err != nil && !due {
		return failed(err, "The agents of this "+noun+" could not be read from qits-workspaces, so no release was asked for.")
	}
	agents, agentsErr := s.agentsOn(ctx, e, read)
	if agentsErr != nil && !due {
		return failed(agentsErr, "The agents of this "+noun+" could not be told from others, so no release was asked for.")
	}
	if err := errors.Join(err, agentsErr); err != nil { // its DONE waits for them
		s.D.Log.Warn("the agents of a VERIFIED item could not be read; its branches are released all the same", "item", e.ID, "error", err)
		agents, item.agents = nil, err
	} else {
		item.alone = len(agents) == 0
	}
	projects := s.projectsOf(e)
	repos := projects.own
	if err := githost.Insist(ctx, func() error { return repos.read(ctx) }); err != nil {
		return failed(err, "The project's repositories could not be read from the git host, so no release was asked for.")
	}
	t, found, err := s.targetIn(ctx, e, repos)
	if err != nil {
		return failed(err, "The project's repositories could not be read from the git host, so no release was asked for.")
	}
	if !found && (due || len(agents) > 0) {
		return item, app.Released{Held: []string{"The " + noun + "'s branch cannot be named, so no release was asked for."}}, false
	}
	item.own = app.VerifiedItem{ItemID: e.ID, QualifiedID: s.qualifiedIDOf(ctx, e), Archetype: e.Archetype, ProjectID: e.ProjectID,
		WrapperRepositoryID: t.repositoryID, WrapperBranch: t.branch, ReadOnly: !due && len(agents) == 0,
		ProjectSlug: repos.slug, Repositories: repos.names()}
	given, err := s.q().ListGivenUpBranches(ctx, e.ID)
	if err != nil {
		return failed(err, "The given-up branches of this "+noun+" could not be read, so no release was asked for.")
	}
	for _, b := range given {
		item.own.GivenUp = append(item.own.GivenUp, app.ItemBranch{RepositoryID: b.RepositoryID, Branch: b.Branch})
	}
	if !found {
		return item, held, false
	}
	if len(agents) > 0 {
		newest := agents[0]
		if live := theLiveOne(agents); live != nil {
			newest = *live
		}
		// One that is not known is an error, and not the item's wrapper.
		switch wrapper, err := repos.find(ctx, newest.Repository); {
		case err == nil:
			item.own.WrapperRepositoryID = wrapper.ID
		case projects.isOther(newest.Repository): // the agent stands in another project
		case errors.Is(err, githost.ErrNotFound):
			s.D.Log.Warn("the project has no repository as the one an agent stands in; its item's wrapper is taken", "item", e.ID,
				"agent", newest.AgentID, "repository", shown(newest.Repository))
		default:
			return failed(err, "The repository the "+noun+"'s agent stands in could not be read from the git host, so no release was asked for.")
		}
	}
	unread := func(err error, sentence string) {
		if !slices.Contains(item.unread.Held, sentence) {
			item.unread.Held = append(item.unread.Held, sentence)
		}
		item.unread.Failed, item.unread.Cause = true, errors.Join(item.unread.Cause, err)
	}
	// What others do for a ticket holds its DONE (qits-5549). An epic is a
	// person's to close.
	external := ""
	if e.Archetype == apigen.ArchetypeTicket.String() && item.own.QualifiedID != "" {
		external = app.ExternalBranch(item.own.QualifiedID)
	}
	pushed := map[string][]app.ItemBranch{} // in other projects, by the project's id
	for _, a := range agents {
		for _, b := range a.Branches {
			if app.BranchOfItem(external, b.Branch) {
				continue // the ledger and the git host name it
			}
			var in *projectRepositories
			var repo githost.Repository
			err := githost.ErrNotFound
			if app.BranchOfItem(t.branch, b.Branch) {
				in, repo, err = projects.find(ctx, b.Repository)
			}
			branch := app.ItemBranch{RepositoryID: repo.ID, Branch: b.Branch}
			switch {
			case errors.Is(err, githost.ErrNotFound):
				s.D.Log.Warn("an agent reported a branch outside its scope; not released", "item", e.ID, "agent", a.AgentID,
					"branch", b.Branch, "repository", shown(b.Repository))
				if !slices.Contains(item.own.OutOfScope, b.Branch) {
					item.own.OutOfScope = append(item.own.OutOfScope, b.Branch)
				}
			case err != nil && projects.isOther(b.Repository):
				unread(err, "The repository of `"+b.Branch+"` in project `"+b.Repository.ProjectSlug+"` could not be read, so its release was not asked for.")
			case err != nil:
				// Not out of scope: with every branch left out, the ticket would be DONE unreleased (qits-4626).
				return failed(err, "The repository of `"+b.Branch+"` could not be read from the git host, so no release was asked for.")
			case in != repos:
				if !slices.Contains(pushed[in.projectID], branch) {
					pushed[in.projectID] = append(pushed[in.projectID], branch)
				}
			case !slices.Contains(item.own.Branches, branch):
				item.own.Branches = append(item.own.Branches, branch)
			}
		}
	}
	// The ledger knows the branches that no agent reports any more, too.
	listed := map[string][]app.ItemBranch{}
	rows, err := s.D.ReleasesOf().ItemBranches(ctx, t.branch)
	item.ledger = err
	if external != "" && err == nil {
		others, err := s.D.ReleasesOf().ItemBranches(ctx, external)
		item.ledger = err
		rows = append(rows, others...)
	}
	rows = projects.locate(ctx, e, rows, unread)
	// The git host knows the ones whose push the ledger missed.
	if due && everywhere {
		limit := sweepAtMove
		if again {
			limit = sweepInPass
		}
		found, err := s.branchesEverywhere(ctx, projects, t.branch, external, limit)
		item.swept = err == nil
		switch {
		case err != nil && !again && errors.Is(err, context.DeadlineExceeded):
			s.D.Log.Info("the repositories took too long to read; the next interval reads the rest", "item", e.ID, "error", err)
			item.unread.Failed, item.unread.Cause = true, err
		case err != nil:
			s.D.Log.Warn("not every repository could be asked for the branches of an item", "item", e.ID, "error", err)
			unread(err, "Not every repository could be read from the git host, so it is not known whether one of them has another branch of this "+noun+".")
		}
		rows = append(rows, found...)
	}
	for _, r := range rows {
		branch := app.ItemBranch{RepositoryID: r.RepositoryID, Branch: r.Branch}
		_, here := item.own.Repositories[r.RepositoryID]
		lost := r.RepositoryID == "" // the release looks for the branch in the whole project
		exact := due && r.Branch == t.branch && !lost
		switch {
		case r.ProjectID != e.ProjectID && exact:
			pushed[r.ProjectID] = appendNew(pushed[r.ProjectID], branch)
			projects.other(r.ProjectID)
		case r.ProjectID != e.ProjectID:
			listed[r.ProjectID] = appendNew(listed[r.ProjectID], branch)
		case due && here && exact:
			item.own.Branches = appendNew(item.own.Branches, branch)
		case (here || lost) && (due || app.IsExternal(r.Branch)):
			item.own.Listed = appendNew(item.own.Listed, branch)
		}
	}
	var fixed fixedBranches
	if due {
		if fixed, err = s.fixedOf(ctx, e, again, rows, item.ledger == nil); err != nil {
			return failed(err, "The branches this "+noun+" was VERIFIED with could not be read, so no release was asked for.")
		}
		if err := fixed.split(ctx, &item.own); err != nil {
			return failed(err, "The branches this "+noun+" was VERIFIED with could not be stored, so no release was asked for.")
		}
	}
	for id := range listed {
		projects.other(id)
	}
	for id, in := range projects.others {
		if len(pushed[id])+len(listed[id]) == 0 {
			continue // what was named there is gone, or could not be read
		}
		name := id
		err := githost.Insist(ctx, func() error {
			project, err := s.q().GetProject(ctx, id)
			if errors.Is(err, pgx.ErrNoRows) {
				return githost.ErrNotFound
			}
			if err != nil {
				return err
			}
			name = project.Slug
			return in.read(ctx)
		})
		if errors.Is(err, githost.ErrNotFound) {
			s.D.Log.Info("the release ledger names branches of an item in a project that is deleted", "item", e.ID, "project", id)
			continue
		}
		var wrapper githost.Repository
		if err == nil {
			wrapper, _, err = in.wrapper(ctx) // without one, its other repositories are released
		}
		if err != nil {
			unread(err, "The repositories of project `"+name+"` could not be read from the git host, so no release was asked for there.")
			continue
		}
		there := item.own
		there.ProjectID, there.ProjectSlug, there.InProject = id, in.slug, in.slug
		there.WrapperRepositoryID, there.Repositories = wrapper.ID, in.names()
		there.Branches, there.Listed, there.OutOfScope = pushed[id], listed[id], nil
		if due {
			if err := fixed.split(ctx, &there); err != nil {
				return failed(err, "The branches this "+noun+" was VERIFIED with could not be stored, so no release was asked for.")
			}
		}
		item.others = append(item.others, there)
	}
	slices.SortFunc(item.others, func(a, b app.VerifiedItem) int { return cmp.Compare(a.InProject, b.InProject) })
	slices.Sort(item.unread.Held)
	elsewhere := len(item.others) > 0 || item.unread.Failed || item.ledger != nil
	item.each(func(i *app.VerifiedItem) { i.Elsewhere = elsewhere })
	return item, held, true
}

// release asks for the release of v in its own project, then in each other one,
// and answers for all of them together. What is not known of one keeps the item
// from being released, and stops no other. The error is the own project's.
func (s Service) release(ctx context.Context, v verifiedItems) (app.Released, error) {
	out, err := s.D.ReleasesOf().ReleaseVerified(ctx, v.own)
	if err != nil {
		return app.Released{}, err
	}
	out.Held = slices.Clone(out.Held)
	add := func(r app.Released) {
		out.Sentence = strings.TrimSpace(out.Sentence + " " + r.Sentence)
		out.Held = append(out.Held, r.Held...)
		out.Failed, out.Cause = out.Failed || r.Failed, errors.Join(out.Cause, r.Cause)
		out.NothingToRelease = out.NothingToRelease && r.NothingToRelease
		out.Waiting, out.Taken = out.Waiting || r.Waiting, append(out.Taken, r.Taken...)
		out.Withdrawn = append(out.Withdrawn, r.Withdrawn...)
		out.Heads, out.Reopened = merged(out.Heads, r.Heads), merged(out.Reopened, r.Reopened)
	}
	if v.ledger != nil {
		unknown := app.Released{Failed: true, Cause: v.ledger}
		if !out.Failed { // else the thread hears of qits-release already
			unknown.Held = []string{"qits-release could not say in which other projects a branch of `" + v.own.WrapperBranch + "` is."}
		}
		add(unknown)
	}
	if v.unread.Failed {
		add(v.unread)
	}
	for _, there := range v.others {
		r, err := s.D.ReleasesOf().ReleaseVerified(ctx, there)
		if err != nil {
			r = app.Released{Failed: true, Cause: err, Held: []string{"qits-release could not be asked for the release in project `" + there.InProject + "`."}}
		}
		add(r)
	}
	if len(v.others) > 0 && out.NothingToRelease && out.Sentence == "" && !v.own.Again && !v.own.ReadOnly {
		out.Sentence = "Nothing was left to release for this " + strings.ToLower(v.own.Archetype) + "."
	}
	return out, nil
}

func merged(a, b map[app.ItemBranch]string) map[app.ItemBranch]string {
	out := map[app.ItemBranch]string{}
	maps.Copy(out, a)
	maps.Copy(out, b)
	return out
}

// releasedEverywhere is why e, with branches in the projects of others too, is
// DONE.
func (s Service) releasedEverywhere(ctx context.Context, e store.Entity, others []app.VerifiedItem) string {
	var in []string
	if own, err := s.q().GetProject(ctx, e.ProjectID); err == nil {
		in = append(in, "`"+own.Slug+"`")
	}
	for _, o := range others {
		in = append(in, "`"+o.InProject+"`")
	}
	return "Nothing of this ticket is left to release in any project (" + strings.Join(in, ", ") + "). The platform moves this ticket to **DONE**."
}
