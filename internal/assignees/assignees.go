// Package assignees finds who a work item can be assigned to (qits-5034): a
// user, whom qits-idp knows, or a live agent of any project, which
// qits-workspaces knows. A name means the item's own project first. It is the one place that turns a name into an id.
package assignees

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// Types are the types of a holder.
var Types = []string{apigen.AssigneeTypeUser.String(), apigen.AssigneeTypeAgent.String()}

// The prefixes that say which of the two a name means.
const (
	userPrefix  = "user:"
	agentPrefix = "agent:"
)

// TTL is how long an answer of the other services is used again.
const TTL = 3 * time.Second

// Holder is who a work item is assigned to: ID is a user's subject or an
// agent's id, Name what a person reads.
type Holder struct {
	Type, ID, Name string
}

// Person is one user of qits-idp.
type Person struct {
	Subject  string `json:"subject"`
	Username string `json:"username"`
}

// Users reads the users. *IdpUsers is one.
type Users interface {
	Users(ctx context.Context) ([]Person, error)
}

// Agents reads the agents. *workspaces.Client is one.
type Agents interface {
	// LiveAgents are the ACTIVE agents of the project with this slug, or of all
	// projects for "".
	LiveAgents(ctx context.Context, projectSlug string) ([]workspaces.LiveAgent, error)
	// AgentByID is the agent in any state; nil when there is none.
	AgentByID(ctx context.Context, agentID string) (*workspaces.LiveAgent, error)
}

// Project is the item's project.
type Project struct {
	ID, Slug string
}

// Refused is an assignee that names nobody, or more than one.
type Refused struct{ Message string }

func (e *Refused) Error() string { return e.Message }

// Unavailable is a lookup that got no answer from System.
type Unavailable struct {
	System string
	Err    error
}

func (e *Unavailable) Error() string {
	return e.System + " does not answer, so the assignee could not be checked. Nothing was written; try again."
}
func (e *Unavailable) Unwrap() error { return e.Err }

// Why says in plain words why System could not be asked.
func (e *Unavailable) Why() string {
	if errors.Is(e.Err, errNoUsers) {
		return e.System + " lists no users at all, which cannot be right"
	}
	return e.System + " does not answer"
}

// Directory looks holders up. The zero value knows no system to ask, so
// every lookup is Unavailable.
type Directory struct {
	Users  Users
	Agents Agents
	// Now is the clock; time.Now when nil.
	Now func() time.Time

	mu    sync.Mutex
	users answer[Person]
	// agents are by the project's slug; "" for those of all projects.
	agents map[string]answer[workspaces.LiveAgent]
	// asked is the running question for names; unanswered when the last one failed.
	asked      *asking
	unanswered time.Time
}

// answer is what a system said, and when.
type answer[T any] struct {
	at   time.Time
	rows []T
}

func (d *Directory) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d *Directory) recent(at time.Time) bool { return !at.IsZero() && d.now().Sub(at) < TTL }

var errNotConfigured = errors.New("it is not configured")

// persons are the users as qits-idp lists them; fresh asks again.
func (d *Directory) persons(ctx context.Context, fresh bool) ([]Person, error) {
	if d == nil || d.Users == nil {
		return nil, &Unavailable{"qits-idp", errNotConfigured}
	}
	d.mu.Lock()
	known := d.users
	d.mu.Unlock()
	if fresh || !d.recent(known.at) {
		at := d.now()
		rows, err := d.Users.Users(ctx)
		if err != nil {
			return nil, &Unavailable{"qits-idp", err}
		}
		known = answer[Person]{at, rows}
		d.mu.Lock()
		d.users = known
		d.mu.Unlock()
	}
	return known.rows, nil
}

// people are the users as holders, by name; fresh asks again.
func (d *Directory) people(ctx context.Context, fresh bool) ([]Holder, error) {
	rows, err := d.persons(ctx, fresh)
	if err != nil {
		return nil, err
	}
	return peopleOf(rows), nil
}

func peopleOf(rows []Person) []Holder {
	out := make([]Holder, 0, len(rows))
	for _, p := range rows {
		if p.Username != "" && p.Subject != "" {
			out = append(out, Holder{apigen.AssigneeTypeUser.String(), p.Subject, p.Username})
		}
	}
	return out
}

// live are the project's live agents, or all for ""; fresh asks again.
func (d *Directory) live(ctx context.Context, slug string, fresh bool) ([]workspaces.LiveAgent, error) {
	if d == nil || d.Agents == nil {
		return nil, &Unavailable{"qits-workspaces", errNotConfigured}
	}
	d.mu.Lock()
	known := d.agents[slug]
	d.mu.Unlock()
	if !fresh && d.recent(known.at) {
		return known.rows, nil
	}
	at := d.now()
	rows, err := d.Agents.LiveAgents(ctx, slug)
	if err != nil {
		return nil, &Unavailable{"qits-workspaces", err}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.agents == nil {
		d.agents = map[string]answer[workspaces.LiveAgent]{}
	}
	d.agents[slug] = answer[workspaces.LiveAgent]{at, rows}
	return rows, nil
}

// AgentStarting is the name of the one live agent whose id starts with start;
// "" for none, for more than one, and when qits-workspaces does not say.
func (d *Directory) AgentStarting(ctx context.Context, start string) string {
	if start == "" {
		return ""
	}
	rows, err := d.live(ctx, "", false)
	if err != nil {
		return ""
	}
	name, found := "", 0
	for _, a := range rows {
		if len(a.AgentID) >= len(start) && strings.EqualFold(a.AgentID[:len(start)], start) {
			name, found = a.Name, found+1
		}
	}
	if found != 1 {
		return ""
	}
	return name
}

// machines are the project's live agents as holders. An agent without a name
// is none.
func (d *Directory) machines(ctx context.Context, slug string, fresh bool) ([]Holder, error) {
	rows, err := d.live(ctx, slug, fresh)
	if err != nil {
		return nil, err
	}
	return machinesOf(rows), nil
}

func machinesOf(rows []workspaces.LiveAgent) []Holder {
	var out []Holder
	for _, a := range rows {
		if n := a.DisplayName(); n != "" {
			out = append(out, Holder{apigen.AssigneeTypeAgent.String(), a.AgentID, n})
		}
	}
	return out
}

// SplitName is the name without its prefix, and the type the prefix says;
// "" for none.
func SplitName(stated string) (typ, name string) {
	stated = strings.TrimSpace(stated)
	for prefix, t := range map[string]string{userPrefix: apigen.AssigneeTypeUser.String(), agentPrefix: apigen.AssigneeTypeAgent.String()} {
		if len(stated) >= len(prefix) && strings.EqualFold(stated[:len(prefix)], prefix) {
			return t, strings.TrimSpace(stated[len(prefix):])
		}
	}
	return "", stated
}

// named are the holders of that name: the exact ones, else those that differ
// in case only.
func named(all []Holder, name string) []Holder {
	var exact, folded []Holder
	for _, h := range all {
		switch {
		case h.Name == name:
			exact = append(exact, h)
		case strings.EqualFold(h.Name, name):
			folded = append(folded, h)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return folded
}

// candidates are all who could be meant: users, agents, or both when typ is
// "".
func (d *Directory) candidates(ctx context.Context, p Project, typ string, fresh bool) (users, agents []Holder, err error) {
	if typ != apigen.AssigneeTypeAgent.String() {
		if users, err = d.people(ctx, fresh); err != nil {
			return nil, nil, err
		}
	}
	if typ != apigen.AssigneeTypeUser.String() {
		if agents, err = d.machines(ctx, p.Slug, fresh); err != nil {
			return nil, nil, err
		}
	}
	return users, agents, nil
}

// ByName is the one user or live agent that stated names: a name, user:<name>
// or agent:<name>. An agent of p comes first; the agents of the other projects
// count only when p has none of that name.
func (d *Directory) ByName(ctx context.Context, p Project, stated string) (Holder, error) {
	return d.byName(ctx, p, stated, true)
}

// ByNameWithin is ByName without the agents of the other projects.
func (d *Directory) ByNameWithin(ctx context.Context, p Project, stated string) (Holder, error) {
	return d.byName(ctx, p, stated, false)
}

func (d *Directory) byName(ctx context.Context, p Project, stated string, everywhere bool) (Holder, error) {
	typ, name := SplitName(stated)
	var users, agents, u, a []Holder
	for _, fresh := range []bool{false, true} {
		var err error
		if users, agents, err = d.candidates(ctx, p, typ, fresh); err != nil {
			return Holder{}, err
		}
		u, a = named(users, name), named(agents, name)
		if len(u)+len(a) > 0 {
			break
		}
	}
	if len(u)+len(a) == 0 && everywhere && typ != apigen.AssigneeTypeUser.String() {
		if h, err := d.elsewhere(ctx, name); h != nil || err != nil {
			return deref(h), err
		}
	}
	switch {
	case len(u)+len(a) == 0:
		what := "neither a user nor a live agent of " + p.Slug
		switch typ {
		case apigen.AssigneeTypeUser.String():
			what = "no user"
		case apigen.AssigneeTypeAgent.String():
			what = "no live agent of " + p.Slug
		}
		return Holder{}, &Refused{"assignee " + name + " is " + what + ". " + valid(typ, p, users, agents)}
	case len(u) > 0 && len(a) > 0:
		return Holder{}, &Refused{"assignee " + name + " is both a user and an agent: write " + userPrefix + name + " or " + agentPrefix + name}
	case len(u) > 1:
		return Holder{}, &Refused{"assignee " + name + " names more than one user: " + names(u) + ". Write the name exactly"}
	case len(a) > 1:
		return Holder{}, &Refused{"assignee " + name + " names more than one live agent of " + p.Slug +
			": state assigneeType " + apigen.AssigneeTypeAgent.String() + " and the agent's id as assigneeId"}
	}
	return append(u, a...)[0], nil
}

// elsewhere is the one live agent of all projects with that name; nil for
// none. More than one is Refused, for only the id says which is meant.
func (d *Directory) elsewhere(ctx context.Context, name string) (*Holder, error) {
	for _, fresh := range []bool{false, true} {
		rows, err := d.live(ctx, "", fresh)
		if err != nil {
			return nil, err
		}
		found := named(machinesOf(rows), name)
		switch len(found) {
		case 0:
			continue
		case 1:
			return &found[0], nil
		}
		which := make([]string, len(found))
		for i, h := range found {
			which[i] = h.Name + " of an unknown project"
			at := slices.IndexFunc(rows, func(a workspaces.LiveAgent) bool { return a.AgentID == h.ID })
			if slug := rows[at].Project(); slug != "" {
				which[i] = h.Name + " of " + slug
			}
		}
		slices.Sort(which)
		return nil, &Refused{"assignee " + name + " names more than one live agent: " + strings.Join(which, ", ") +
			". State assigneeType " + apigen.AssigneeTypeAgent.String() + " and the agent's id as assigneeId"}
	}
	return nil, nil
}

func deref(h *Holder) Holder {
	if h == nil {
		return Holder{}
	}
	return *h
}

// ByID is the user with that subject, or the agent with that id: one of p that
// is not removed, or an ACTIVE one of any other project.
func (d *Directory) ByID(ctx context.Context, p Project, typ, id string) (Holder, error) {
	if typ == apigen.AssigneeTypeAgent.String() {
		return d.agentByID(ctx, p, id)
	}
	var users []Holder
	for _, fresh := range []bool{false, true} {
		var err error
		if users, err = d.people(ctx, fresh); err != nil {
			return Holder{}, err
		}
		if i := slices.IndexFunc(users, func(h Holder) bool { return strings.EqualFold(h.ID, id) }); i >= 0 {
			return users[i], nil
		}
	}
	return Holder{}, &Refused{"assigneeId names no user. " + valid(apigen.AssigneeTypeUser.String(), p, users, nil)}
}

func (d *Directory) agentByID(ctx context.Context, p Project, id string) (Holder, error) {
	if d == nil || d.Agents == nil {
		return Holder{}, &Unavailable{"qits-workspaces", errNotConfigured}
	}
	a, err := d.Agents.AgentByID(ctx, id)
	if err != nil {
		return Holder{}, &Unavailable{"qits-workspaces", err}
	}
	if a != nil && a.State == "" && !a.Of(p.Slug) {
		return Holder{}, &Unavailable{"qits-workspaces", errNoState}
	}
	if a != nil && a.DisplayName() != "" && (a.Active() || !a.Removed() && a.Of(p.Slug)) {
		return Holder{apigen.AssigneeTypeAgent.String(), a.AgentID, a.DisplayName()}, nil
	}
	agents, err := d.machines(ctx, p.Slug, false)
	if err != nil {
		return Holder{}, err
	}
	return Holder{}, &Refused{"assigneeId names no agent of " + p.Slug + " that still exists. " + valid(apigen.AssigneeTypeAgent.String(), p, nil, agents)}
}

// Identify is who an item's old assignee, a name without an id, means now;
// nil for nobody, or when it is not clear. An assignee a dispatch wrote is
// the agent's token subject, which names nobody: it means the live agent of
// the item.
func (d *Directory) Identify(ctx context.Context, p Project, name string, item workspaces.Item, dispatched bool) (*Holder, error) {
	users, agents, err := d.candidates(ctx, p, "", false)
	if err != nil {
		return nil, err
	}
	if !dispatched {
		return identify(users, agents, nil, name, item), nil
	}
	rows, err := d.live(ctx, p.Slug, false)
	if err != nil {
		return nil, err
	}
	return identify(users, agents, rows, name, item), nil
}

// identify is the one user or agent with that name, else the agent of
// dispatched that was sent onto the item; nil for nobody, or when the
// name is not clear.
func identify(users, agents []Holder, dispatched []workspaces.LiveAgent, name string, item workspaces.Item) *Holder {
	name = strings.TrimSpace(name)
	if found := append(named(users, name), named(agents, name)...); len(found) > 0 {
		if len(found) > 1 {
			return nil
		}
		return &found[0]
	}
	for _, a := range dispatched {
		if item.Is(strings.TrimSpace(a.EntityID)) {
			return &Holder{apigen.AssigneeTypeAgent.String(), a.AgentID, a.DisplayName()}
		}
	}
	return nil
}

// valid lists the names that can be stated.
func valid(typ string, p Project, users, agents []Holder) string {
	var out []string
	if typ != apigen.AssigneeTypeAgent.String() {
		out = append(out, "Users: "+names(users))
	}
	if typ != apigen.AssigneeTypeUser.String() {
		out = append(out, "Live agents of "+p.Slug+": "+names(agents))
	}
	return strings.Join(out, ". ")
}

// names are the holders' names, sorted; "none" for no holder.
func names(all []Holder) string {
	if len(all) == 0 {
		return "none"
	}
	out := make([]string, len(all))
	for i, h := range all {
		out[i] = h.Name
	}
	slices.Sort(out)
	return strings.Join(slices.Compact(out), ", ")
}
