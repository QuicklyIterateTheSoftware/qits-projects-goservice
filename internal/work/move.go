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

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/ideas"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// supersede is the epic's target word that drops it in favour of a fresh
// draft of itself (Java WorkEntityService.SUPERSEDE).
const supersede = "SUPERSEDED"

// startRefined is the declared approval a project agent carries on a status
// move when its project sets front_desk.delivery.start_refined; the desk
// carries deskPreApproval then, as on its dispatch.
const startRefined = "start-refined"

// mover is who moves a work item (Java Mover): a person, an admin agent, the
// delivery desk, a project agent, an ad-hoc agent or another machine.
type mover struct {
	name   *string
	person bool
	// adminAgent holds qits:admin-agent: at every gate it is the equal of a
	// person with qits:admin (owner, 2026-12-27, qits-5558). It stays an agent
	// in every record.
	adminAgent   bool
	desk         bool
	projectAgent bool
	// adhoc is an agent a person leads from a terminal; unknown, that
	// qits-workspaces did not say whether the caller is one (asAdhoc).
	adhoc, unknown bool
	// verified is the move to VERIFIED that the platform's DONE is for: a
	// ticket moved to VERIFIED anew since is left alone (qits-5620).
	verified *time.Time
	// worker is one of the platform's workers (asWorker).
	worker bool
	// project is the desk's, the project agent's or the ad-hoc agent's; ""
	// for an agent without a project claim, and for the platform's desk without
	// one while the platform's project cannot be read.
	project string
	// everywhere: the desk is the platform's, which serves every project
	// (qits-5058), or the agent has no project claim, so that it schedules the
	// items it holds in every project (qits-5427).
	everywhere bool
	// right is what lets the caller change the item; move judges it again.
	right    access.Right
	declared string
	// agentName is the project agent's or the ad-hoc agent's name.
	agentName string
	// agentID is that agent's id at qits-workspaces; "" when its token says none.
	agentID string
	// tokenID is the claim agent_id of a project agent. It only confirms a
	// holder that the name found already (known).
	tokenID string
	// namesake: the holder has the agent's name and is another agent.
	namesake bool
}

// described is the mover as a refusal names it.
func (m mover) described() string {
	if m.name == nil || strings.TrimSpace(*m.name) == "" {
		return "an anonymous caller"
	}
	if readable(m.name) == nil {
		return "this caller"
	}
	return *m.name
}

// moverOf is Java EntityMovers.of; forMove stamps a project agent
// (EntityMovers.ofMove) and the delivery desk (qits-4864) with their
// project's start_refined, a project agent without the project claim with that
// of itemProject, the moved item's.
func (s Service) moverOf(ctx context.Context, c caller.Caller, itemProject string, forMove bool) mover {
	m := mover{name: changedBy(c)}
	switch {
	case c.IsPerson():
		m.person = true
	case c.Has(caller.AdminAgent):
		m.adminAgent = true
	case c.IsDeskMover():
		m.desk, m.project, m.everywhere = true, c.HomeProject(), c.IsPlatformDesk()
		if forMove && s.startsRefined(ctx, m.project) {
			m.declared = deskPreApproval
		}
	case c.IsProjectAgent():
		m.projectAgent, m.project = true, c.Claim(caller.ClaimProject)
		m.agentName, m.agentID = s.projectAgentName(ctx, c, m.project), agentOf(c)
		m.tokenID = c.Claim(caller.ClaimAgentID)
		decides := m.project
		if c.IsFreeAgent() {
			m.everywhere, m.agentID, decides = true, c.HolderID(), itemProject
		}
		if forMove && s.startsRefined(ctx, decides) {
			m.declared = startRefined
		}
	}
	return m
}

// asAdhoc is m as the ad-hoc agent the caller is, if it is one (qits-4863).
// No claim says so: qits-workspaces is asked about the agent whose id
// qits-idp signed into the token. When it does not answer, m stays a machine.
// An admin agent needs no such answer: it schedules every item (qits-5558).
func (s Service) asAdhoc(ctx context.Context, c caller.Caller, m mover) mover {
	id, everywhere := agentOf(c), c.NamesNoProject()
	if everywhere {
		id = c.HolderID()
	}
	if id == "" || m.admin() || m.desk || m.projectAgent || !c.IsBoundAgent(caller.Admin, caller.System) {
		return m
	}
	a, err := s.D.Agents().AdhocAgent(ctx, id)
	if err != nil {
		s.D.Log.Warn("could not read whether an agent is ad-hoc, so it does not schedule", "agent", id, "error", err)
		m.unknown = true
		return m
	}
	if a == nil {
		return m
	}
	if everywhere {
		m.adhoc, m.everywhere, m.agentName, m.agentID = true, true, a.Name, id
		return m
	}
	// The token names the project by its id, qits-workspaces by its slug.
	p, err := s.q().GetProjectBySlug(ctx, a.ProjectSlug)
	if err != nil {
		s.D.Log.Warn("could not find the project of an ad-hoc agent, so it does not schedule", "agent", id, "project", a.ProjectSlug,
			"error", err)
		m.unknown = !errors.Is(err, pgx.ErrNoRows)
		return m
	}
	if c.Claim(caller.ClaimProject) == p.ID {
		m.adhoc, m.project, m.agentName, m.agentID = true, p.ID, a.Name, id
	}
	return m
}

// asWorker is m as the platform's worker the caller is, if it is one
// (qits-5410): it schedules the items it holds while the project qits sets
// front_desk.delivery.start_refined, whatever the item's own project says.
func (s Service) asWorker(ctx context.Context, c caller.Caller, m mover) mover {
	if m.admin() || m.desk || m.projectAgent || m.adhoc || m.unknown || !c.IsFreeAgent() || c.HolderID() == "" ||
		s.D.Assignees == nil || s.D.Assignees.Agents == nil {
		return m
	}
	id := c.HolderID()
	a, err := s.D.Assignees.Agents.AgentByID(ctx, id)
	if err != nil {
		s.D.Log.Warn("could not read whether an agent is a worker, so it does not schedule", "agent", id, "error", err)
		m.unknown = true
		return m
	}
	if a == nil || a.Kind != workspaces.KindWorker || !a.Active() {
		return m
	}
	m.worker, m.everywhere, m.agentName, m.agentID = true, true, a.DisplayName(), id
	if p, err := s.q().GetProjectBySlug(ctx, caller.PlatformProject); err == nil && p.DeliveryStartRefined {
		m.declared = startRefined
	}
	return m
}

// startsRefined: the project sets front_desk.delivery.start_refined; false
// when it cannot be read.
func (s Service) startsRefined(ctx context.Context, projectID string) bool {
	if projectID == "" {
		return false
	}
	p, err := s.q().GetProject(ctx, projectID)
	return err == nil && p.DeliveryStartRefined
}

// admin: a person or an admin agent, who decide in every project.
func (m mover) admin() bool { return m.person || m.adminAgent }

// mayClose: a person, an admin agent, or a desk that serves the row's project.
func (m mover) mayClose(projectID string) bool {
	return m.admin() || m.deskServes(projectID)
}

// deskServes: the desk of the project, or the platform's.
func (m mover) deskServes(projectID string) bool {
	return m.desk && (m.everywhere || m.project != "" && m.project == projectID)
}

// dropOutcome is why a drop closes the work (Java DropOutcome).
type dropOutcome struct {
	outcome      *string
	supersededBy *string
}

func newDrop(outcome, supersededBy *string) dropOutcome {
	d := dropOutcome{outcome: outcome}
	if supersededBy != nil && strings.TrimSpace(*supersededBy) != "" {
		t := strings.TrimSpace(*supersededBy)
		d.supersededBy = &t
	}
	return d
}

var outcomeWhat = map[string]string{
	"DUPLICATE": "that asks for the same thing", "RESOLVED_ELSEWHERE": "whose change resolved it",
	"SUPERSEDED": "that replaced it",
}

// dropNeedsOutcome is the refusal of a move into DROPPED without an outcome.
var dropNeedsOutcome = "a move into DROPPED requires an outcome: one of " + strings.Join(lifecycle.Outcomes, ", ") +
	" — DUPLICATE, RESOLVED_ELSEWHERE and SUPERSEDED with the supersededBy item that answers for it"

// refusals are the drop's own rules against target.
func (d dropOutcome) refusals(target string) []string {
	var out []string
	if target != lifecycle.Dropped {
		if d.outcome != nil {
			out = append(out, "an outcome is recorded only with a move into DROPPED, and this move is to "+target+": leave outcome out")
		}
		if d.supersededBy != nil {
			out = append(out, "supersededBy is recorded only with a move into DROPPED, and this move is to "+target+": leave supersededBy out")
		}
		return out
	}
	if d.outcome == nil {
		return []string{dropNeedsOutcome}
	}
	o := *d.outcome
	names := lifecycle.OutcomeNamesSuccessor(o)
	switch {
	case names && d.supersededBy == nil:
		out = append(out, "outcome "+o+" requires supersededBy: the item (qualified id or UUID) "+outcomeWhat[o])
	case !names && d.supersededBy != nil:
		out = append(out, "outcome "+o+" refuses supersededBy: it names no other item — use DUPLICATE, RESOLVED_ELSEWHERE or SUPERSEDED to name one")
	}
	return out
}

// referenceRefusal: supersededBy names another item, of any project.
func referenceRefusal(r store.Entity, named string, found *store.Entity) string {
	switch {
	case found == nil:
		return "supersededBy names no work item: " + named
	case found.ID == r.ID:
		return "supersededBy names the item itself: an item cannot be closed in favour of itself"
	}
	return ""
}

// moveSubject is how an illegal move names the row: "An epic", "A ticket",
// and Java's "A issue".
func moveSubject(archetype string) string {
	if archetype == apigen.ArchetypeEpic.String() {
		return "An epic"
	}
	return "A " + strings.ToLower(archetype)
}

// lookup is the row of archetype id names; 404 "<Noun> not found".
func lookup(ctx context.Context, q *store.Queries, archetype, id string) (*row, error) {
	r, err := loadOne(ctx, q, id)
	if err != nil {
		return nil, err
	}
	if r == nil || r.Archetype != archetype {
		return nil, app.Errorf(http.StatusNotFound, "%s not found: %s", lifecycle.Noun(archetype), id)
	}
	return r, nil
}

// targetStatus is the status target lands on: the word, or DROPPED for an
// epic's supersede; a 409 for a word or a move the lifecycle lacks.
func targetStatus(r *row, target string) (string, error) {
	to := target
	if r.Archetype == apigen.ArchetypeEpic.String() && target == supersede {
		to = lifecycle.Dropped
	} else if !lifecycle.IsStatus(target) {
		return "", conflict("Unknown " + strings.ToLower(r.Archetype) + " status: " + target)
	}
	if _, ok := lifecycle.MoveOf(r.Archetype, r.Status, to); !ok {
		msg := moveSubject(r.Archetype) + " cannot move from " + r.Status + " to " + to
		if lifecycle.IsTerminal(r.Status) {
			msg += ": " + lifecycle.Finality(r.Status)
		}
		return "", conflict(msg)
	}
	return to, nil
}

func (s Service) requireSupersedable(ctx context.Context, r *row, target string) error {
	if r.Archetype == apigen.ArchetypeEpic.String() && target == supersede && r.Status == lifecycle.Reported {
		return conflict("Epic " + s.nameOf(ctx, r.Entity) + " is REPORTED, a draft with no frozen scope to supersede — edit it, or drop it.")
	}
	return nil
}

func requireDropShape(archetype, target string, d dropOutcome) error {
	if archetype == apigen.ArchetypeEpic.String() && target == supersede {
		if (d.outcome != nil && *d.outcome != "SUPERSEDED") || d.supersededBy != nil {
			return badRequest("the supersede records outcome SUPERSEDED and the successor draft it spawns itself:" +
				" state neither another outcome nor supersededBy")
		}
		return nil
	}
	if !lifecycle.IsStatus(target) {
		return nil
	}
	if why := d.refusals(target); len(why) > 0 {
		return badRequest(strings.Join(why, "; "))
	}
	return nil
}

func requireReference(ctx context.Context, q *store.Queries, r *row, d dropOutcome) error {
	if d.supersededBy == nil {
		return nil
	}
	var found *store.Entity
	e, err := q.GetEntity(ctx, *d.supersededBy)
	switch {
	case err == nil:
		found = &e
	case !errors.Is(err, pgx.ErrNoRows):
		return err
	}
	if why := referenceRefusal(r.Entity, *d.supersededBy, found); why != "" {
		return badRequest(why)
	}
	return nil
}

// render is a row as the gates name it: <slug>-<n>, or #<n>.
func (s Service) render(ctx context.Context, e store.Entity) string {
	if slug := s.slugOf(ctx, e.ProjectID); slug != "" {
		return renderQualified(slug, e.Number)
	}
	return "#" + strconv.FormatInt(e.Number, 10)
}

func isClosed(status string) bool { return status == lifecycle.Done || status == lifecycle.Dropped }

// requireGates judges every gate of a FORWARD, SKIP or CLOSE move on the
// row as it stands, all refusals in one 409 (Java TransitionGates.require).
func (s Service) requireGates(ctx context.Context, q *store.Queries, r *row, from, to string, m mover) error {
	mv, ok := lifecycle.MoveOf(r.Archetype, from, to)
	if !ok || !lifecycle.Gated(mv.Kind) {
		return nil
	}
	var refused []string
	for _, gate := range lifecycle.GatesOn(r.Archetype, from, to) {
		why, err := s.gateRefusal(ctx, q, gate, r, m)
		if err != nil {
			return err
		}
		if why != "" {
			refused = append(refused, gate+": "+why)
		}
	}
	if len(refused) > 0 {
		return conflict(lifecycle.Noun(r.Archetype) + " " + s.nameOf(ctx, r.Entity) + " cannot move to " + to + ": " + strings.Join(refused, "; "))
	}
	return nil
}

func (s Service) gateRefusal(ctx context.Context, q *store.Queries, gate string, r *row, m mover) (string, error) {
	switch gate {
	case lifecycle.GateAcceptanceCriteria:
		if acceptanceCriteriaOptional(r.Entity) {
			return "", nil
		}
		if len(r.Criteria) == 0 {
			return "it has no acceptance criteria — write them first (acceptanceCriteria: the qits MCP server's" +
				" work_update, qits work update or PATCH /work/{qualifiedId})", nil
		}
	case lifecycle.GateChildrenClosed:
		return s.childrenClosed(ctx, q, r, m)
	case lifecycle.GateChildrenVerified:
		return s.childrenVerified(ctx, q, r)
	case lifecycle.GateConditionMet:
		var refused []string
		if !hasTag(r.Tags, apigen.WorkTagCondition.String()) {
			refused = append(refused, "it is not tagged condition — only a ticket tagged condition closes straight to DONE;"+
				" any other ticket is set DONE by the platform when the wrapper release request"+
				" carrying its branch is finalized")
		}
		if !m.mayClose(r.ProjectID) {
			refused = append(refused, "closing a condition to DONE needs a person, an admin agent or the delivery desk; "+m.described()+
				" is none of them — ask the desk with an @desk comment")
		}
		return strings.Join(refused, "; "), nil
	case lifecycle.GatePersonApproval:
		return personApproval(r, s.known(ctx, m, r.Entity)), nil
	}
	return "", nil
}

// personApproval refuses who may not schedule. A desk schedules every item it
// serves while its own project sets start_refined, so that of the project qits
// holds for the items of every project (qits-5340).
func personApproval(r *row, m mover) string {
	servingDesk := m.declared != "" && m.deskServes(r.ProjectID) && !isRefinerHeld(r.Entity)
	covers := m.everywhere || m.project != "" && m.project == r.ProjectID
	ownAgent := m.projectAgent && m.declared != "" && covers && m.holds(r.Entity)
	// A person leads an ad-hoc agent, so its work on an item is that person's
	// decision: it needs no start_refined.
	ownAdhoc := m.adhoc && covers && m.holds(r.Entity)
	ownWorker := m.worker && m.declared != "" && m.holds(r.Entity)
	if m.admin() || servingDesk || ownAgent || ownAdhoc || ownWorker {
		return ""
	}
	head := "scheduling (REFINED → READY_FOR_DEV) needs a person or an admin agent; " + m.described() + " is a machine credential — "
	if m.projectAgent {
		if m.declared == "" {
			return head + "a project agent schedules only under front_desk.delivery.start_refined"
		}
		if m.everywhere {
			return head + "a project agent schedules only items assigned to it"
		}
		return head + "a project agent schedules only its own project's items assigned to it"
	}
	if m.desk {
		if isRefinerHeld(r.Entity) && m.declared != "" && m.deskServes(r.ProjectID) {
			return head + "items assigned to " + RefinerAssignee + " are not scheduled automatically under front_desk.delivery.start_refined; unassign " + RefinerAssignee + " once refinement is done"
		}
		return head + "the delivery desk schedules only under front_desk.delivery.start_refined"
	}
	if m.worker && m.declared == "" {
		return head + "a worker schedules only under front_desk.delivery.start_refined of the project " + caller.PlatformProject
	}
	if m.worker {
		return head + "a worker schedules only items assigned to it, " + m.agentName
	}
	if m.adhoc && m.everywhere {
		return head + "an ad-hoc agent schedules only items assigned to it, " + m.agentName
	}
	if m.adhoc {
		return head + "an ad-hoc agent schedules only its own project's items assigned to its name, " + m.agentName
	}
	if m.unknown {
		return head + "only an ad-hoc agent schedules an item assigned to it, and qits-workspaces did not say whether this is one; try again"
	}
	return head + "a person schedules it from the board, the Schedule tab or their own qits CLI, or an ad-hoc agent it is assigned to does"
}

func (s Service) childrenClosed(ctx context.Context, q *store.Queries, r *row, m mover) (string, error) {
	var refused []string
	if !m.mayClose(r.ProjectID) {
		refused = append(refused, "closing to DONE needs a person, an admin agent or the delivery desk; "+m.described()+
			" is none of them — a person closes it from the board or their own qits CLI, or an admin agent or the delivery desk does")
	}
	edges, err := q.ListChildren(ctx, r.ID)
	if err != nil {
		return "", err
	}
	if len(edges) == 0 {
		refused = append(refused, s.render(ctx, r.Entity)+" has no children — closing to DONE needs at least one closed child")
		return strings.Join(refused, "; "), nil
	}
	ids := make([]string, len(edges))
	for i, e := range edges {
		ids[i] = e.ChildID
	}
	rows, err := load(ctx, q, ids)
	if err != nil {
		return "", err
	}
	var open []string
	for _, id := range ids {
		if c := rows[id]; c != nil && !isClosed(c.Status) {
			open = append(open, s.render(ctx, c.Entity)+" ("+c.Status+")")
		}
	}
	if len(open) > 0 {
		refused = append(refused, countWord(len(open), "a child is", "children are")+" not closed yet: "+
			strings.Join(open, ", ")+" — close or drop "+itThem(len(open))+" first")
	}
	return strings.Join(refused, "; "), nil
}

func countWord(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return strconv.Itoa(n) + " " + many
}

func itThem(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

func (s Service) childrenVerified(ctx context.Context, q *store.Queries, r *row) (string, error) {
	t, err := loadTree(ctx, q, r.ID)
	if err != nil {
		return "", err
	}
	var open []string
	var collect func(id string)
	collect = func(id string) {
		for _, cid := range t.children[id] {
			c := t.rows[cid]
			if !isClosed(c.Status) {
				collect(cid)
			}
			if c.Status != lifecycle.Verified && !isClosed(c.Status) {
				open = append(open, s.render(ctx, c.Entity)+" ("+c.Status+")")
			}
		}
	}
	collect(r.ID)
	if len(open) == 0 {
		return "", nil
	}
	return countWord(len(open), "a piece is", "pieces are") + " not verified yet: " + strings.Join(open, ", ") +
		" — verify or drop " + itThem(len(open)) + " first, tasks before features", nil
}

// tree is a row's subtree: its descendants, each parent's children in
// position order, and each one's depth below the root.
type tree struct {
	rows     map[string]*row
	children map[string][]string
	level    map[string]int
}

func loadTree(ctx context.Context, q *store.Queries, rootID string) (*tree, error) {
	t := &tree{rows: map[string]*row{}, children: map[string][]string{}, level: map[string]int{}}
	seen := map[string]bool{rootID: true}
	level := []string{rootID}
	for depth := 1; len(level) > 0; depth++ {
		edges, err := q.ListChildrenOfAll(ctx, level)
		if err != nil {
			return nil, err
		}
		var next []string
		for _, e := range edges {
			if seen[e.ChildID] {
				continue
			}
			seen[e.ChildID] = true
			t.children[e.ParentID] = append(t.children[e.ParentID], e.ChildID)
			t.level[e.ChildID] = depth
			next = append(next, e.ChildID)
		}
		rows, err := load(ctx, q, next)
		if err != nil {
			return nil, err
		}
		for id, r := range rows {
			t.rows[id] = r
		}
		level = next
	}
	return t, nil
}

// preOrder are the descendants of id, each before its children.
func (t *tree) preOrder(id string) []*row {
	var out []*row
	for _, c := range t.children[id] {
		out = append(out, t.rows[c])
		out = append(out, t.preOrder(c)...)
	}
	return out
}

// postOrder are the descendants of id, each after its children.
func (t *tree) postOrder(id string) []*row {
	var out []*row
	for _, c := range t.children[id] {
		out = append(out, t.postOrder(c)...)
		out = append(out, t.rows[c])
	}
	return out
}

// requirePiece: a feature's or a task's own move waits for its epic (Java
// requireOwnerPastDraft and requirePieceScheduledWithItsEpic).
func (s Service) requirePiece(ctx context.Context, q *store.Queries, r *row, to string) error {
	root, err := auditRoot(ctx, q, r.ID)
	if err != nil || root == r.ID {
		return err
	}
	epic, err := q.GetEntity(ctx, root)
	if err != nil {
		return err
	}
	if epic.Archetype != apigen.ArchetypeEpic.String() {
		return nil
	}
	noun, word := lifecycle.Noun(r.Archetype), strings.ToLower(r.Archetype)
	if epic.Status == lifecycle.Reported {
		return conflict(noun + " " + s.nameOf(ctx, r.Entity) + " does not move on its own while its epic " + s.nameOf(ctx, epic) +
			" is REPORTED: the plan is still a draft — edit the " + word +
			" or remove it, and its status moves to REFINED with the epic's.")
	}
	scheduled := epic.Status != lifecycle.Dropped && lifecycle.WalkIndex(epic.Status) >= 0 &&
		lifecycle.IsAtOrPast(epic.Status, lifecycle.ReadyForDev)
	if r.Status == lifecycle.Refined && to == lifecycle.ReadyForDev && !scheduled {
		return conflict(noun + " " + s.nameOf(ctx, r.Entity) + " is not scheduled on its own: its epic " + s.nameOf(ctx, epic) + " is " + epic.Status +
			" — schedule the epic, and its move to READY_FOR_DEV carries the " + word + " with it.")
	}
	if r.Status == lifecycle.ReadyForDev && to == lifecycle.Refined && epic.Status == lifecycle.ReadyForDev {
		return conflict(noun + " " + s.nameOf(ctx, r.Entity) + " is not unscheduled on its own while its epic " + s.nameOf(ctx, epic) +
			" is READY_FOR_DEV — unschedule the epic, and its move back to REFINED carries the " + word + " with it.")
	}
	return nil
}

// plan is Java planTransition: every refusal of the move but the plan
// pieces', before anything is written or torn down.
func (s Service) plan(ctx context.Context, q *store.Queries, archetype, id, target string, m mover, d dropOutcome) (*row, string, error) {
	if strings.TrimSpace(target) == "" {
		return nil, "", badRequest("target is required")
	}
	r, err := lookup(ctx, q, archetype, id)
	if err != nil {
		return nil, "", err
	}
	to, err := targetStatus(r, target)
	if err != nil {
		return nil, "", err
	}
	if err := s.requireSupersedable(ctx, r, target); err != nil {
		return nil, "", err
	}
	if err := requireDropShape(archetype, target, d); err != nil {
		return nil, "", err
	}
	if err := requireReference(ctx, q, r, d); err != nil {
		return nil, "", err
	}
	if err := s.requireGates(ctx, q, r, r.Status, to, m); err != nil {
		return nil, "", err
	}
	return r, to, nil
}

// moveResult is one status move, written.
type moveResult struct {
	r      *row
	before string
	batch  []moved
	// cleared is set when the move cleared an explicit block.
	cleared bool
	// ideas are the idea statuses the move changed.
	ideas []ideas.Change
	// told are the comments the move wrote on the items it leaves waiting in vain.
	told []*toldComment
	// unblocked are the items whose last open need became impossible in this move.
	unblocked []string
}

// move is Java WorkEntityService.move, in one transaction: the refusals in
// the order Java runs them, then the write. With expected set, a row at
// another status is left alone and the result is nil.
func (s Service) move(ctx context.Context, archetype, id, expected, target string, m mover, d dropOutcome) (*moveResult, error) {
	var out *moveResult
	err := s.inTx(ctx, func(q *store.Queries) error {
		if err := m.right.Still(ctx, q); err != nil {
			return err
		}
		r, err := lookup(ctx, q, archetype, id)
		if err != nil {
			return err
		}
		if expected != "" && r.Status != expected {
			return nil
		}
		if m.verified != nil && (r.ReleaseDueAt == nil || !m.verified.Equal(*r.ReleaseDueAt)) {
			return nil
		}
		to, err := targetStatus(r, target)
		if err != nil {
			return err
		}
		if err := s.requireSupersedable(ctx, r, target); err != nil {
			return err
		}
		if lifecycle.IsPlanPiece(archetype) {
			if err := s.requirePiece(ctx, q, r, to); err != nil {
				return err
			}
		}
		if err := requireDropShape(archetype, target, d); err != nil {
			return err
		}
		if err := requireReference(ctx, q, r, d); err != nil {
			return err
		}
		if err := s.requireGates(ctx, q, r, r.Status, to, m); err != nil {
			return err
		}
		out, err = s.write(ctx, q, r, to, target, m.name, d)
		return err
	})
	return out, err
}

// write lands r on to: the supersede's successor, the cascades, the cleared
// blocks and the drop's statement, each row audited.
func (s Service) write(ctx context.Context, q *store.Queries, r *row, to, target string, by *string, d dropOutcome) (*moveResult, error) {
	now := s.D.Clock()
	before := r.Status
	var successor *row
	if r.Archetype == apigen.ArchetypeEpic.String() && target == supersede {
		var err error
		if successor, err = s.supersede(ctx, q, r, by, now); err != nil {
			return nil, err
		}
	}
	carried, err := s.carry(ctx, q, r, before, to, by, now)
	if err != nil {
		return nil, err
	}
	r.Status = to
	releaseDue(&r.Entity, now)
	cleared := r.Blocked
	clearBlocks(&r.Entity, now)
	if to == lifecycle.Dropped {
		r.PreApprovedBy = nil
		r.Outcome, r.SupersededByEntityID = d.outcome, d.supersededBy
		if successor != nil {
			o := "SUPERSEDED"
			r.Outcome, r.SupersededByEntityID = &o, &successor.ID
		}
	} else if before == lifecycle.Dropped {
		r.Outcome, r.SupersededByEntityID = nil, nil
	}
	if v := lifecycle.Validate(r.Archetype, present(r), r.Status, false); len(v) > 0 {
		return nil, badRequest(strings.Join(v, "; "))
	}
	r.UpdatedAt = now
	if err := save(ctx, q, r.Entity); err != nil {
		return nil, err
	}
	if err := auditRow(ctx, q, now, r, r.ID, "UPDATE", by); err != nil {
		return nil, err
	}
	batch := []moved{{r: r, before: before}}
	if successor != nil {
		batch = append(batch, moved{r: successor, before: ""})
	}
	batch = append(batch, carried...)
	named := make([]*string, len(batch))
	for i, m := range batch {
		named[i] = m.r.InspiredBy
	}
	changes, err := ideas.Recompute(ctx, q, named, by, now)
	if err != nil {
		return nil, err
	}
	told, unblocked, err := s.tellNeedersInVain(ctx, q, r, before)
	if err != nil {
		return nil, err
	}
	return &moveResult{r: r, before: before, batch: batch, cleared: cleared, ideas: changes, told: told, unblocked: unblocked}, nil
}

// clearBlocks: every move clears both blocks (Java clearBlocks).
func clearBlocks(e *store.Entity, now time.Time) {
	e.Blocked = false
	e.BlockedBy, e.BlockedReason = nil, nil
	e.AgentWaitingSince, e.AgentWaitingCause, e.AgentWaitingOn = nil, nil, nil
	e.AgentActivityAt = &now
}

// carry is Java carryDescendants: the six moves that carry descendants,
// with stampImplemented on a move to IMPLEMENTED.
func (s Service) carry(ctx context.Context, q *store.Queries, r *row, from, to string, by *string, now time.Time) ([]moved, error) {
	epic := r.Archetype == apigen.ArchetypeEpic.String()
	refining := epic && from == lifecycle.Reported && to == lifecycle.Refined
	reopening := epic && from == lifecycle.Refined && to == lifecycle.Reported
	scheduling := epic && from == lifecycle.Refined && to == lifecycle.ReadyForDev
	unscheduling := epic && from == lifecycle.ReadyForDev && to == lifecycle.Refined
	implementing := to == lifecycle.Implemented
	closing := to == lifecycle.Done
	if !refining && !reopening && !scheduling && !unscheduling && !implementing && !closing {
		return nil, nil
	}
	t, err := loadTree(ctx, q, r.ID)
	if err != nil {
		return nil, err
	}
	rootID := r.ID
	if !epic {
		if rootID, err = auditRoot(ctx, q, r.ID); err != nil {
			return nil, err
		}
	}
	dirty := map[string]bool{}
	if implementing {
		for _, n := range t.postOrder(r.ID) {
			if n.ImplementedAt == nil && n.Status != lifecycle.Dropped {
				n.ImplementedAt, n.UpdatedAt = &now, now
				dirty[n.ID] = true
				if !beforeImplemented(n.Status) {
					if err := auditRow(ctx, q, now, n, rootID, "UPDATE", by); err != nil {
						return nil, err
					}
				}
			}
		}
		if lifecycle.IsPlanPiece(r.Archetype) && r.ImplementedAt == nil {
			r.ImplementedAt = &now
		}
	}
	var out []moved
	for _, n := range t.preOrder(r.ID) {
		cur, next := n.Status, ""
		switch {
		case refining && cur == lifecycle.Reported:
			next = lifecycle.Refined
		case reopening && cur == lifecycle.Refined:
			next = lifecycle.Reported
		case scheduling && cur == lifecycle.Refined:
			next = lifecycle.ReadyForDev
		case unscheduling && cur == lifecycle.ReadyForDev:
			next = lifecycle.Refined
		case implementing && beforeImplemented(cur):
			next = lifecycle.Implemented
		case closing && !isClosed(cur):
			next = lifecycle.Done
		}
		if next == "" {
			continue
		}
		n.Status, n.UpdatedAt = next, now
		dirty[n.ID] = true
		if err := auditRow(ctx, q, now, n, rootID, "UPDATE", by); err != nil {
			return nil, err
		}
		out = append(out, moved{r: n, before: cur})
	}
	for id := range dirty {
		if err := save(ctx, q, t.rows[id].Entity); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// beforeImplemented: on the walk and short of IMPLEMENTED.
func beforeImplemented(status string) bool {
	return lifecycle.WalkIndex(status) >= 0 && !lifecycle.IsAtOrPast(status, lifecycle.Implemented)
}

// supersede is Java WorkEntityService.supersede: a REPORTED successor of
// the epic with a copy of its whole tree beneath it.
func (s Service) supersede(ctx context.Context, q *store.Queries, old *row, by *string, now time.Time) (*row, error) {
	number, err := s.q().NextEntityNumber(ctx, old.ProjectID)
	if err != nil {
		return nil, err
	}
	id := newID()
	succ := &row{Entity: store.Entity{
		ID: id, ProjectID: old.ProjectID, Archetype: apigen.ArchetypeEpic.String(), Number: number, Title: old.Title,
		SlugScope: old.ProjectID, Description: old.Description, Status: lifecycle.Reported, DispatchContinues: true,
		TicketType: old.TicketType, InspiredBy: old.InspiredBy, CreatedAt: now, UpdatedAt: now,
	}, Criteria: slices.Clone(old.Criteria), Tags: slices.Clone(old.Tags), InspiredNumber: old.InspiredNumber}
	if v := lifecycle.Validate(apigen.ArchetypeEpic.String(), present(succ), succ.Status, true); len(v) > 0 {
		return nil, badRequest(strings.Join(v, "; "))
	}
	if succ.Slug, err = insertWithFreeSlug(ctx, q, slugify(succ.Title, id, apigen.ArchetypeEpic.String()), old.ProjectID, entitySlugKey,
		slugsInScope(ctx, old.ProjectID), func(q *store.Queries, slug string) error {
			r := *succ
			r.Slug = slug
			return insertRow(ctx, q, &r)
		}); err != nil {
		return nil, err
	}
	t, err := loadTree(ctx, q, old.ID)
	if err != nil {
		return nil, err
	}
	nodes := t.preOrder(old.ID)
	var next int64
	if len(nodes) > 0 {
		if next, err = s.q().AllocateEntityNumbers(ctx, store.AllocateEntityNumbersParams{ProjectID: old.ProjectID, Column2: int64(len(nodes))}); err != nil {
			return nil, err
		}
	}
	copied := map[string]string{old.ID: id}
	positions := map[string]int32{}
	parentOf := map[string]string{}
	for p, kids := range t.children {
		for _, k := range kids {
			parentOf[k] = p
		}
	}
	byLevel := map[int][]*row{}
	for _, n := range nodes {
		parent := copied[parentOf[n.ID]]
		pos := positions[parent]
		positions[parent]++
		c := &row{Entity: store.Entity{
			ID: newID(), ProjectID: n.ProjectID, Archetype: n.Archetype, Number: next, Title: n.Title, Slug: n.Slug,
			SlugScope: parent, Description: n.Description, RepositoryID: n.RepositoryID, Status: lifecycle.Reported,
			DispatchContinues: true, CreatedAt: now, UpdatedAt: now,
		}, Criteria: []string{}, Tags: slices.Clone(n.Tags), Parent: &parent, Position: &pos}
		next++
		if err := insertRow(ctx, q, c); err != nil {
			return nil, err
		}
		if err := q.InsertMembership(ctx, store.InsertMembershipParams{
			ID: c.ID, ParentID: parent, ChildID: c.ID, Position: pos, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return nil, err
		}
		copied[n.ID] = c.ID
		byLevel[t.level[n.ID]] = append(byLevel[t.level[n.ID]], c)
	}
	if err := auditRow(ctx, q, now, succ, id, "CREATE", by); err != nil {
		return nil, err
	}
	for lvl := 1; lvl <= len(byLevel); lvl++ {
		for _, c := range byLevel[lvl] {
			if err := auditRow(ctx, q, now, c, id, "CREATE", by); err != nil {
				return nil, err
			}
		}
	}
	return succ, nil
}

// insertRow inserts r with its criteria and tags.
func insertRow(ctx context.Context, q *store.Queries, r *row) error {
	if err := q.InsertEntity(ctx, store.InsertEntityParams{
		ID: r.ID, ProjectID: r.ProjectID, Archetype: r.Archetype, Number: r.Number, Title: r.Title, Slug: r.Slug,
		SlugScope: r.SlugScope, Description: r.Description, Status: r.Status, TicketType: r.TicketType,
		Impetus: r.Impetus, Assignee: r.Assignee, AssigneeClaimed: r.AssigneeClaimed, AssigneeType: r.AssigneeType,
		AssigneeID: r.AssigneeID, CreatedBy: r.CreatedBy, CreatedByAgentID: r.CreatedByAgentID, CreatedByWorkID: r.CreatedByWorkID,
		RepositoryID: r.RepositoryID, InspiredBy: r.InspiredBy, RelatedTo: r.RelatedTo, ErrorIssue: r.ErrorIssue,
		Priority: r.Priority, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}); err != nil {
		return err
	}
	if err := beginHold(ctx, q, r.Entity); err != nil {
		return err
	}
	if err := writeCriteria(ctx, q, r.ID, r.Criteria); err != nil {
		return err
	}
	return writeTags(ctx, q, r.ID, r.Tags)
}

// statusMove is the body of POST /work/{qualifiedId}/status (Java
// WorkStatusMove).
type statusMove struct {
	target, outcome, supersededBy, reason *string
}

// readStatusMove reads the body; no body is all null. A malformed body or
// an outcome Jackson would not read is a 400.
func readStatusMove(raw []byte) (statusMove, error) {
	var out statusMove
	if strings.TrimSpace(string(raw)) == "" {
		return out, nil
	}
	body, err := ojson.Members(raw)
	if err != nil {
		if errors.Is(err, ojson.ErrNotObject) && ojson.Kind(raw) == "null" {
			return out, nil
		}
		return out, badRequest("a status move must be a JSON object: {\"target\": <status>}")
	}
	for _, f := range []struct {
		name string
		to   **string
	}{{"target", &out.target}, {"outcome", &out.outcome}, {"supersededBy", &out.supersededBy}, {"reason", &out.reason}} {
		v, ok := body.Get(f.name)
		if !ok || ojson.Kind(v) == "null" {
			continue
		}
		s, isText := scalarText(v)
		if !isText {
			return out, badRequest(f.name + " must be a string")
		}
		*f.to = &s
	}
	if out.outcome != nil && !slices.Contains(lifecycle.Outcomes, *out.outcome) {
		return out, badRequest("outcome must be one of " + strings.Join(lifecycle.Outcomes, ", ") + ": " + *out.outcome)
	}
	return out, nil
}

// scalarText is a scalar as Jackson reads it into a string: a string's
// text, a number's or a boolean's literal.
func scalarText(v []byte) (string, bool) {
	switch ojson.Kind(v) {
	case "string":
		return ojson.Text(v)
	case "number", "bool":
		return strings.TrimSpace(string(v)), true
	}
	return "", false
}

// lineCount is Java String.lines().count().
func lineCount(s string) int {
	if s == "" {
		return 0
	}
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	return len(strings.Split(strings.TrimSuffix(s, "\n"), "\n"))
}

func oneLine(reason *string) bool {
	return reason != nil && strings.TrimSpace(*reason) != "" && lineCount(*reason) <= 1
}

// requireIssueMove: who resolves an issue or makes it obsolete. An admin agent
// may what a person may (qits-5558), but always says why: who waits for the
// answer must not take it for a person's.
func requireIssueMove(c caller.Caller, target string, reason *string) error {
	person, adminAgent := c.IsPerson(), isAdminAgent(c)
	admin := person || adminAgent
	how := ""
	if adminAgent {
		how = ` State it as "reason": {"target":"` + target + `","reason":"<one line>"}.`
	}
	switch target {
	case lifecycle.Resolved:
		if !admin && !isDeskCaller(c) && !c.Has(caller.System) {
			return forbidden("Only the delivery desk, a platform service, a person or an admin agent resolves an issue.")
		}
		if !person && !oneLine(reason) {
			return badRequest("Moving an issue to RESOLVED needs a one-line reason." + how)
		}
	case lifecycle.Obsolete:
		if !admin && !isDeskCaller(c) {
			return forbidden("Only the delivery desk, a person or an admin agent makes an issue obsolete.")
		}
		if !oneLine(reason) {
			return badRequest("Moving an issue to OBSOLETE needs a one-line reason." + how)
		}
	}
	return nil
}

// ticketDoneIsThePlatforms is why nobody claims a ticket's DONE (qits-150).
const ticketDoneIsThePlatforms = "DONE is not a status anybody claims for a ticket — the platform sets it when the wrapper" +
	" release request carrying the ticket's branch is finalized, or about 15 minutes after" +
	" VERIFIED when no wrapper branch or request exists"

// setStatus is POST /work/{qualifiedId}/status (Java WorkEntityDoors.move).
func (s Service) setStatus(ctx context.Context, c caller.Caller, e store.Entity, raw []byte) (Item, error) {
	req, err := readStatusMove(raw)
	if err != nil {
		return Item{}, err
	}
	archetype := e.Archetype
	if req.reason != nil && archetype != apigen.ArchetypeIssue.String() {
		return Item{}, badRequest("reason belongs to an issue's move; this is a " + archetype)
	}
	target := deref(req.target)
	epicByAgent := archetype == apigen.ArchetypeEpic.String() && !c.HasAny(caller.Admin, caller.AdminAgent, caller.DeskAdmin) && !c.IsDesk()
	if epicByAgent && !(c.IsBoundAgent(caller.Admin, caller.AdminAgent, caller.System) || c.IsDesk()) {
		return Item{}, forbidden("Moving an epic's status takes qits:admin, qits:admin-agent, qits:desk-admin, the delivery desk, or an agent of its project.")
	}
	right, err := s.items().Allow(ctx, c, e.ProjectID, access.Change(e.ID))
	if err != nil {
		return Item{}, err
	}
	if epicByAgent && target == supersede {
		return Item{}, conflict("SUPERSEDED is an operation on a plan, not a status an agent claims — a person," +
			" an admin agent, qits:desk-admin or the delivery desk supersedes an epic.")
	}
	if archetype == apigen.ArchetypeIssue.String() {
		if err := requireIssueMove(c, target, req.reason); err != nil {
			return Item{}, err
		}
	}
	before, err := loadOne(ctx, s.q(), e.ID)
	if err != nil {
		return Item{}, err
	}
	if before == nil {
		return Item{}, notFound(e.ID)
	}
	if archetype == apigen.ArchetypeTicket.String() && target == lifecycle.Done && e.Status != lifecycle.Done && !hasTag(before.Tags, apigen.WorkTagCondition.String()) {
		return Item{}, conflict("Ticket " + s.nameOf(ctx, e) + ": " + ticketDoneIsThePlatforms + ".")
	}
	m := s.moverOf(ctx, c, e.ProjectID, true)
	m.right = right
	if e.Status == lifecycle.Refined && target == lifecycle.ReadyForDev {
		m = s.asWorker(ctx, c, s.asAdhoc(ctx, c, m))
	}
	superseder, err := s.entityID(ctx, blankToNil(req.supersededBy))
	if err != nil {
		return Item{}, err
	}
	d := newDrop(req.outcome, superseder)
	_, to, err := s.plan(ctx, s.q(), archetype, e.ID, target, m, d)
	if err != nil {
		return Item{}, err
	}
	if closes(to) {
		s.D.RoomsOf().DiscardOf(ctx, e.ID)
	}
	res, err := s.move(ctx, archetype, e.ID, "", target, m, d)
	if err != nil {
		return Item{}, err
	}
	if archetype == apigen.ArchetypeIssue.String() && isAdminAgent(c) {
		who := s.adminAgentName(ctx, c)
		for i := range res.batch {
			res.batch[i].adminAgent = &who
		}
	}
	s.afterMove(ctx, res, m.name)
	s.hint(e.ProjectID, hints.TopicOf(archetype))
	if req.reason != nil && strings.TrimSpace(*req.reason) != "" {
		if _, err := s.addComment(ctx, c, res.r.Entity, *req.reason); err != nil {
			s.D.Log.Warn("could not write the reason on an issue", "issue", e.ID, "error", err)
		}
	}
	s.afterTransition(ctx, res.r.Entity, res.before, deref(m.name))
	res.r.Parent, res.r.Position = before.Parent, before.Position
	needs, err := needsOf(ctx, s.q(), []string{res.r.ID})
	if err != nil {
		return Item{}, err
	}
	it := res.r.wire(s.slugOf(ctx, res.r.ProjectID), s.D.Clock(), needs[res.r.ID])
	s.named(ctx, answer[Item]{res.r, &it})
	it.StatusBefore, it.ChangedBy = &res.before, m.name
	return it, nil
}

// closes: the move closes the item, and its refinement room goes with its
// designs, images and draft. They stay until then, since who verifies the item
// needs them too (qits-5413; Java ends a room at IMPLEMENTED).
func closes(to string) bool { return to == lifecycle.Done || to == lifecycle.Dropped }

// afterMove announces a written move: the cleared block, then the batch
// and the needs it met.
func (s Service) afterMove(ctx context.Context, res *moveResult, by *string) {
	if res == nil {
		return
	}
	if res.cleared {
		reason := "cleared by transition to " + res.r.Status
		s.publishBlockChanged(ctx, res.r, &reason, by)
	}
	s.announceMoves(ctx, res.batch, by)
	ideas.Announce(ctx, s.D, res.ideas)
	for _, w := range res.told {
		s.announce(ctx, w)
	}
	for _, id := range res.unblocked {
		s.resumeHeld(ctx, id, platform)
	}
}

// publishBlockChanged announces an explicit block set or cleared (Java
// EntityBlockChanged).
func (s Service) publishBlockChanged(ctx context.Context, r *row, reason *string, by *string) {
	now := s.D.Clock()
	slug := s.slugOf(ctx, r.ProjectID)
	needers := neededBy(ctx, s.q(), r.ID)
	s.D.Publisher().Publish(ctx, events.NameEntityBlockChanged, now, events.EntityBlockChanged{
		EntityID: r.ID, ProjectID: s.slugOrID(ctx, r.ProjectID), Archetype: r.Archetype, Number: r.Number,
		QualifiedID: qualify(slug, r.Number), Status: r.Status, Blocked: r.Blocked, Reason: reason,
		ChangedBy: by, ChangedByName: s.userName(ctx, by), ChangedAt: events.Instant(now), CreatedBy: r.CreatedBy,
		NeededBy: needers, NeededByQualifiedIDs: s.neededByQualified(ctx, needers),
	})
}

// commentAuthor is the agent claim when it is a UUID, else the principal
// (Java EntitiesPrincipal.commentAuthor).
func commentAuthor(c caller.Caller) *string {
	if a := c.Author(); a != "" {
		return &a
	}
	return nil
}

var uuidShape = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
