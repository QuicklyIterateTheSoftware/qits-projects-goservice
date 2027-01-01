package work

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"qits.wohlben.eu/qits-integrations-golib/refs"
	"qits.wohlben.eu/qits-projects-goservice/internal/access"
	"qits.wohlben.eu/qits-projects-goservice/internal/apigen"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/caller"
	"qits.wohlben.eu/qits-projects-goservice/internal/enum"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/hints"
	"qits.wohlben.eu/qits-projects-goservice/internal/lifecycle"
	"qits.wohlben.eu/qits-projects-goservice/internal/notify"
	"qits.wohlben.eu/qits-projects-goservice/internal/ojson"
	"qits.wohlben.eu/qits-projects-goservice/internal/resolve"
	"qits.wohlben.eu/qits-projects-goservice/internal/store"
	"qits.wohlben.eu/qits-projects-goservice/internal/workspaces"
)

// The thread (Java WorkCommentController over WorkEntityDoors) and the
// block (Java EntityBlocks).

// The shapes of the API, as docs/openapi.yml has them.
type (
	Comment = apigen.CommentDto
	Block   = apigen.EntityBlock
)

// agentOf is the bearer's agent claim when it is a UUID; "" otherwise (Java
// EntitiesPrincipal.agentOf).
func agentOf(c caller.Caller) string {
	if a := c.Claim("agent"); uuidShape.MatchString(a) {
		return a
	}
	return ""
}

// authorWork is the id of the work item the caller's agent works on, which a
// comment and a new item are stored with; nil for none (Java CallerAgents.workOf).
// qits-workspaces names the item, and this service's own rows say its id.
func (s Service) authorWork(ctx context.Context, c caller.Caller) *string {
	a := agentOf(c)
	if a == "" {
		return nil
	}
	w := s.D.Agents().WorkOf(ctx, a)
	if w == "" {
		return nil
	}
	e, err := resolve.Entity(ctx, s.q(), w)
	if err != nil {
		s.D.Log.Warn("could not find the work item qits-workspaces names for an agent; what it writes names none", "agent", a, "work", w,
			"error", err)
		return nil
	}
	return &e.ID
}

// isAuthor: the caller wrote cm. A caller is exactly one comment author: its
// agent id when its agent claim is a UUID, else its principal name. It owns
// only the comments whose author is that one name; an agent does not own what
// its principal wrote, nor the other way round. A comment with no author is
// nobody's, and a caller with no author name owns nothing. The Java service
// is changed the same way in qits-3423.
func isAuthor(c caller.Caller, cm store.EntityComment) bool {
	me := commentAuthor(c)
	if cm.Author == nil || me == nil || *me == "" {
		return false
	}
	return *cm.Author == *me
}

// qualifiedWorks are the qualified ids of the work items ids name; a work
// item that is gone, or whose project is, is left out.
func (s Service) qualifiedWorks(ctx context.Context, ids []string) map[string]string {
	out := map[string]string{}
	if len(ids) == 0 {
		return out
	}
	es, err := s.q().ListEntities(ctx, ids)
	if err != nil {
		s.D.Log.Warn("could not read the qualified ids of work items", "error", err)
		return out
	}
	slugs := map[string]string{}
	for _, e := range es {
		slug, ok := slugs[e.ProjectID]
		if !ok {
			slug = s.slugOf(ctx, e.ProjectID)
			slugs[e.ProjectID] = slug
		}
		if slug != "" {
			out[e.ID] = renderQualified(slug, e.Number)
		}
	}
	return out
}

// agentAuthors are the names of the agents whose token subjects start as the
// key says. An agent gets another token at each renewal, so older comments
// name subjects no table has.
var agentAuthors = map[string]string{
	"tok-desk-":            "desk",
	"tok-agent-container-": "desk",
	"tok-named-agent-":     "ui-builder",
}

// agentOfToken is the name of the agent whose token the subject is; "" for
// another subject.
func agentOfToken(subject string) string {
	for prefix, name := range agentAuthors {
		if strings.HasPrefix(subject, prefix) {
			return name
		}
	}
	return ""
}

// authorName is how people know the author of a comment in the project: the
// username, or the name of the desk or agent; nil when nobody knows it (qits-5075).
func (s Service) authorName(ctx context.Context, projectID, author string) *string {
	if n := s.userName(ctx, &author); n != nil {
		return n
	}
	for _, in := range []string{projectID, ""} { // an agent writes in other projects than its own
		if n, ok := s.D.Named().Resolve(ctx, in, author); ok {
			return &n
		}
	}
	if n := s.projectAgentOf(ctx, author); n != "" {
		return &n
	}
	if name := agentOfToken(author); name != "" {
		return &name
	}
	if uuidShape.MatchString(author) {
		return s.agentName(ctx, author)
	}
	return readable(&author)
}

// agentName is the name of a worker, an ad-hoc or another named agent, which it
// keeps when it has ended; nil for the agent of an item, which has none, and
// when qits-workspaces does not say.
func (s Service) agentName(ctx context.Context, agentID string) *string {
	if s.D.Assignees == nil || s.D.Assignees.Agents == nil {
		return nil
	}
	a, err := s.D.Assignees.Agents.AgentByID(ctx, agentID)
	if err != nil || a == nil {
		return nil
	}
	return blankToNil(&a.Name)
}

// creatorName is how people know who created e, whose CreatedBy is set: the
// item its agent worked on, else authorName. Where that knows only the token of
// an agent, the agent's own name or "an agent": a token says nothing to a
// reader (qits-5164).
func (s Service) creatorName(ctx context.Context, e store.Entity) *string {
	if w := e.CreatedByWorkID; w != nil {
		if q := s.qualifiedWorks(ctx, []string{*w})[*w]; q != "" {
			n := agentOn(q)
			return &n
		}
	}
	name := s.authorName(ctx, e.ProjectID, *e.CreatedBy)
	if !strings.HasPrefix(*e.CreatedBy, "tok-") || (name != nil && !strings.HasPrefix(*name, "tok-")) {
		return name
	}
	if e.CreatedByAgentID != nil {
		if n := s.agentName(ctx, *e.CreatedByAgentID); n != nil {
			return n
		}
	}
	unknown := "an agent"
	return &unknown
}

// agentOn is how a text names the agent that works on the item.
func agentOn(qualifiedID string) string { return qualifiedID + "'s agent" }

// commentsWire are the thread as c reads it, each author's work item
// qualified in one pass.
func (s Service) commentsWire(ctx context.Context, c caller.Caller, projectID string, thread []store.EntityComment) []Comment {
	var works []string
	for _, cm := range thread {
		if cm.AuthorWorkID != nil && !slices.Contains(works, *cm.AuthorWorkID) {
			works = append(works, *cm.AuthorWorkID)
		}
	}
	agents := s.qualifiedWorks(ctx, works)
	names := map[string]*string{}
	out := make([]Comment, len(thread))
	for i, cm := range thread {
		var name *string
		if cm.Author != nil {
			known := false
			if name, known = names[*cm.Author]; !known {
				name = s.authorName(ctx, projectID, *cm.Author)
				names[*cm.Author] = name
			}
		}
		out[i] = Comment{ID: cm.ID, Author: cm.Author, AuthorName: name, Body: cm.Body,
			CreatedAt: events.Raw(cm.CreatedAt), UpdatedAt: events.Raw(cm.UpdatedAt), Editable: isAuthor(c, cm),
			AuthorAgentOf: nil}
		if cm.AuthorWorkID != nil {
			if q, ok := agents[*cm.AuthorWorkID]; ok {
				out[i].AuthorAgentOf = &q
			}
		}
	}
	return out
}

// comments is GET /work/{qualifiedId}/comments: the thread, oldest first.
func (s Service) comments(ctx context.Context, c caller.Caller, e store.Entity) ([]Comment, error) {
	thread, err := s.q().ListCommentsOf(ctx, []string{e.ID})
	if err != nil {
		return nil, err
	}
	return s.commentsWire(ctx, c, e.ProjectID, thread), nil
}

// addComment writes body on e's thread, audited, tells the agent of e's
// root and announces it (Java WorkEntityDoors.addComment). The author is
// the caller's agent, else its principal; the agent's work item is asked
// of qits-workspaces before the write. The caller's project binding is
// checked before. also, when given, runs in the write's transaction, ahead of it.
func (s Service) addComment(ctx context.Context, c caller.Caller, e store.Entity, body string, also ...func(q *store.Queries) error) (Comment, error) {
	by := changedBy(c)
	author := commentAuthor(c)
	authorWork := s.authorWork(ctx, c)
	cm, root, err := s.writeComment(ctx, e, author, authorWork, body, by, also...)
	if err != nil {
		return Comment{}, err
	}
	return s.announceComment(ctx, c, e, cm, root), nil
}

// announceComment tells the board, the agent of e's root and the event log of
// a comment that is written; it answers the comment as c reads it.
func (s Service) announceComment(ctx context.Context, c caller.Caller, e store.Entity, cm store.EntityComment, root string) Comment {
	by, author, authorWork, body := changedBy(c), cm.Author, cm.AuthorWorkID, cm.Body
	s.hint(e.ProjectID, hints.TopicOf(e.Archetype))
	written := s.commentsWire(ctx, c, e.ProjectID, []store.EntityComment{cm})[0]
	slug := s.slugOf(ctx, e.ProjectID)
	s.tellTheAgent(ctx, c, e, slug, root, written, authorWork)
	needers := neededBy(ctx, s.q(), e.ID)
	authorName := s.assignerName(ctx, c, by)
	var authorAdminAgent *string
	if e.Archetype == apigen.ArchetypeIssue.String() && isAdminAgent(c) {
		// The desk takes a comment on an issue for a person's answer.
		name := s.adminAgentName(ctx, c)
		label := adminAgentLabel(name)
		authorName = &label
		authorAdminAgent = &name
	}
	s.D.Publisher().Publish(ctx, events.NameEntityCommented, cm.CreatedAt, events.EntityCommented{
		CommentID: cm.ID, EntityID: e.ID, RootEntityID: &root, RootQualifiedID: s.rootQualified(ctx, slug, e, root), ProjectID: s.slugOrID(ctx, e.ProjectID),
		Archetype: e.Archetype, Number: e.Number, Title: e.Title, Author: author,
		AuthorName: authorName, AuthorAgentOf: written.AuthorAgentOf, AuthorAdminAgent: authorAdminAgent, ChangedBy: by,
		QualifiedID: qualify(slug, e.Number), ChangedByName: s.userName(ctx, by), Mentions: refs.Mentions(body),
		CommentedAt: events.Instant(cm.CreatedAt), NeededBy: needers, NeededByQualifiedIDs: s.neededByQualified(ctx, needers),
	})
	return written
}

// rootQualified is the qualified id of e's root item, nil when it is not
// known.
func (s Service) rootQualified(ctx context.Context, slug string, e store.Entity, root string) *string {
	if root == e.ID {
		return qualify(slug, e.Number)
	}
	r, err := s.q().GetEntity(ctx, root)
	if err != nil {
		return nil
	}
	return qualify(slug, r.Number)
}

// writeComment inserts a comment and its audit entry in one transaction;
// it answers the comment and the audit root.
func (s Service) writeComment(ctx context.Context, e store.Entity, author, authorWork *string, body string, by *string, also ...func(q *store.Queries) error) (store.EntityComment, string, error) {
	now := s.D.Clock()
	cm := store.EntityComment{ID: newID(), EntityID: e.ID, Author: author, AuthorWorkID: authorWork, Body: body, CreatedAt: now, UpdatedAt: now}
	var root string
	err := s.inTx(ctx, func(q *store.Queries) error {
		for _, do := range also {
			if err := do(q); err != nil {
				return err
			}
		}
		return s.insertComment(ctx, q, cm, by, &root)
	})
	return cm, root, err
}

func (s Service) insertComment(ctx context.Context, q *store.Queries, cm store.EntityComment, by *string, root *string) error {
	if err := q.InsertComment(ctx, store.InsertCommentParams{
		ID: cm.ID, EntityID: cm.EntityID, Author: cm.Author, AuthorWorkID: cm.AuthorWorkID, Body: cm.Body,
		CreatedAt: cm.CreatedAt, UpdatedAt: cm.UpdatedAt,
	}); err != nil {
		return err
	}
	var err error
	if *root, err = auditRoot(ctx, q, cm.EntityID); err != nil {
		return err
	}
	return audit(ctx, q, cm.CreatedAt, "COMMENT", cm.ID, *root, "CREATE", by, commentSnapshot(cm))
}

// tellTheAgent hands the agent of the comment's root one turn naming who
// commented on what, off the request. An agent's comment on its own root
// item, or one whose work item is not known, tells nobody: a turn to
// oneself would make the agent comment again.
func (s Service) tellTheAgent(ctx context.Context, c caller.Caller, e store.Entity, slug, root string, written Comment, authorWork *string) {
	if root == "" {
		return
	}
	if agentOf(c) != "" && (authorWork == nil || *authorWork == root) {
		return
	}
	who := "someone"
	if n := s.assignerName(ctx, c, changedBy(c)); n != nil {
		who = *n
	}
	if written.AuthorAgentOf != nil {
		who = agentOn(*written.AuthorAgentOf)
	}
	on := e.ID
	if q := qualify(slug, e.Number); q != nil {
		on = *q
	}
	text := notify.WrapNotification("(" + who + " just commented on " + on + ")")
	agents, detached := s.D.Agents(), context.WithoutCancel(ctx)
	item := workspaces.Item{ID: root}
	if r, err := s.q().GetEntity(ctx, root); err == nil {
		item = s.itemOf(ctx, r)
	}
	go agents.Deliver(detached, item, text)
}

// threadComment is the comment of commentID on e's thread: a comment of
// another thread is a 404, as one that is not there.
func (s Service) threadComment(ctx context.Context, e store.Entity, commentID string) (store.EntityComment, error) {
	cm, err := s.q().GetComment(ctx, commentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return cm, app.Errorf(http.StatusNotFound, "Comment not found: %s", commentID)
	}
	if err != nil {
		return cm, err
	}
	if cm.EntityID != e.ID {
		return cm, app.Errorf(http.StatusNotFound, "Comment not found on this entity: %s", commentID)
	}
	return cm, nil
}

// commentServerOwned are the comment's properties a patch never writes.
var commentServerOwned = []string{"id", "entityId", "author", "authorName", "authorAgentOf", "createdAt", "updatedAt", "editable"}

// commentBodyOf is the patched text, or one 400 with every complaint.
func commentBodyOf(raw []byte) (string, error) {
	obj, err := ojson.Members(raw)
	if err != nil {
		return "", badRequest("a merge patch must be a JSON object")
	}
	if len(obj) == 0 {
		return "", badRequest("a merge patch must name at least one property")
	}
	var refused []string
	for _, m := range obj {
		switch {
		case m.Name == "body":
			text, isText := ojson.Text(m.Value)
			switch {
			case ojson.Kind(m.Value) == "null":
				refused = append(refused, "body cannot be cleared — delete the comment instead")
			case !isText:
				refused = append(refused, "body must be a string")
			case strings.TrimSpace(text) == "":
				refused = append(refused, "body must not be blank")
			default:
				if msg := textLengthRefusal("body", &text, lifecycle.CommentBodyLimit); msg != "" {
					refused = append(refused, msg)
				}
			}
		case slices.Contains(commentServerOwned, m.Name):
			refused = append(refused, m.Name+" is server-owned and never written")
		default:
			refused = append(refused, "unknown property: "+m.Name)
		}
	}
	if len(refused) > 0 {
		return "", badRequest(strings.Join(refused, "; "))
	}
	v, _ := obj.Get("body")
	text, _ := ojson.Text(v)
	return text, nil
}

// editComment is PATCH /work/{qualifiedId}/comments/{commentId}: the
// binding, the authorship (admins too), the patch, the write. No event.
func (s Service) editComment(ctx context.Context, c caller.Caller, e store.Entity, cm store.EntityComment, raw []byte) (Comment, error) {
	if err := access.RequireComment(c, e.ProjectID); err != nil {
		return Comment{}, err
	}
	if !isAuthor(c, cm) {
		return Comment{}, forbidden("Only the comment's author may edit it.")
	}
	body, err := commentBodyOf(raw)
	if err != nil {
		return Comment{}, err
	}
	now := s.D.Clock()
	cm.Body, cm.UpdatedAt = body, now
	err = s.inTx(ctx, func(q *store.Queries) error {
		if err := q.UpdateCommentBody(ctx, store.UpdateCommentBodyParams{ID: cm.ID, Body: body, UpdatedAt: now}); err != nil {
			return err
		}
		root, err := auditRoot(ctx, q, e.ID)
		if err != nil {
			return err
		}
		return audit(ctx, q, now, "COMMENT", cm.ID, root, "UPDATE", changedBy(c), commentSnapshot(cm))
	})
	if err != nil {
		return Comment{}, err
	}
	s.hint(e.ProjectID, hints.TopicOf(e.Archetype))
	return s.commentsWire(ctx, c, e.ProjectID, []store.EntityComment{cm})[0], nil
}

// deleteComment is DELETE /work/{qualifiedId}/comments/{commentId}: the
// binding, then the delete, audited. No event.
func (s Service) deleteComment(ctx context.Context, c caller.Caller, e store.Entity, cm store.EntityComment) error {
	if err := access.RequireComment(c, e.ProjectID); err != nil {
		return err
	}
	err := s.inTx(ctx, func(q *store.Queries) error {
		root, err := auditRoot(ctx, q, e.ID)
		if err != nil {
			return err
		}
		if err := q.DeleteComment(ctx, cm.ID); err != nil {
			return err
		}
		return audit(ctx, q, s.D.Clock(), "COMMENT", cm.ID, root, "DELETE", changedBy(c), commentSnapshot(cm))
	})
	if err != nil {
		return err
	}
	s.hint(e.ProjectID, hints.TopicOf(e.Archetype))
	return nil
}

// phaseStatuses are the statuses that run a phase: only these take a block.
var phaseStatuses = []string{lifecycle.Reported, lifecycle.ReadyForDev, lifecycle.Implementing, lifecycle.Implemented, lifecycle.Verifying}

// requireBlockable: only an epic or a ticket with a running phase is blocked.
func (s Service) requireBlockable(ctx context.Context, e store.Entity) error {
	noun := lifecycle.Noun(e.Archetype)
	switch {
	case e.Archetype == apigen.ArchetypeIssue.String():
		return conflict(noun + " " + s.nameOf(ctx, e) + " runs no phase, so there is nothing to block.")
	case lifecycle.IsPlanPiece(e.Archetype):
		return conflict(noun + " " + s.nameOf(ctx, e) + " runs no phase of its own, so there is nothing to block — its phase is its" +
			" epic's; block the epic instead.")
	case !slices.Contains(phaseStatuses, e.Status):
		return conflict(noun + " " + s.nameOf(ctx, e) + " is " + e.Status + ", so no phase is running and there is nothing to block —" +
			" a block says the work that runs now cannot finish, and no work runs while this status holds.")
	}
	return nil
}

// setBlocked is POST /work/{qualifiedId}/blocked (Java WorkEntityDoors.block
// and EntityBlocks.apply): the binding, the reason, the phase; then the
// thread's remark and the row, the event when the explicit flag moved,
// and the agent's signal when the effective flag did.
func (s Service) setBlocked(ctx context.Context, c caller.Caller, e store.Entity, blocked bool, reason *string) (Block, error) {
	right, err := s.items().Allow(ctx, c, e.ProjectID, access.Change(e.ID))
	if err != nil {
		return Block{}, err
	}
	stated := strings.TrimSpace(deref(reason))
	if blocked && stated == "" {
		return Block{}, badRequest("A blocked " + strings.ToLower(lifecycle.Noun(e.Archetype)) +
			" needs a stated blocker: say what is in the way, so somebody can clear it.")
	}
	if blocked {
		if err := s.requireBlockable(ctx, e); err != nil {
			return Block{}, err
		}
	}
	// The remark is by the caller's comment author (its agent claim, else its
	// principal) and carries the agent's work item, like any comment; the
	// audit and BlockedBy stay the principal.
	by := changedBy(c)
	author := commentAuthor(c)
	authorWork := s.authorWork(ctx, c)
	now := s.D.Clock()
	remark := "Blocked: " + stated
	if !blocked {
		remark = "Unblocked."
		if stated != "" {
			remark = "Unblocked: " + stated
		}
	}
	var statedReason *string
	if stated != "" {
		statedReason = &stated
	}
	var written *row
	var explicitBefore bool
	var was blockState
	var itemNeeds []need
	err = s.inTx(ctx, func(q *store.Queries) error {
		if err := right.Still(ctx, q); err != nil {
			return err
		}
		var root string
		cm := store.EntityComment{ID: newID(), EntityID: e.ID, Author: author, AuthorWorkID: authorWork, Body: remark, CreatedAt: now, UpdatedAt: now}
		if err := s.insertComment(ctx, q, cm, by, &root); err != nil {
			return err
		}
		cur, err := q.GetEntityForUpdate(ctx, e.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound(e.ID)
		}
		if err != nil {
			return err
		}
		if !lifecycle.RunsNoPhase(cur.Archetype) {
			all, err := needsOf(ctx, q, []string{cur.ID})
			if err != nil {
				return err
			}
			itemNeeds = all[cur.ID]
		}
		was = blockOf(cur, now, itemNeeds)
		explicitBefore = cur.Blocked
		cur.Blocked = blocked
		if blocked {
			cur.BlockedBy, cur.BlockedReason = by, statedReason
		} else {
			cur.BlockedBy, cur.BlockedReason = nil, nil
			cur.AgentWaitingSince, cur.AgentWaitingCause, cur.AgentWaitingOn = nil, nil, nil
		}
		cur.UpdatedAt = now
		if err := save(ctx, q, cur); err != nil {
			return err
		}
		if written, err = loadOne(ctx, q, e.ID); err != nil {
			return err
		}
		return auditRow(ctx, q, now, written, root, "UPDATE", by)
	})
	if err != nil {
		return Block{}, err
	}
	s.hint(e.ProjectID, hints.TopicOf(e.Archetype))
	if explicitBefore != written.Blocked {
		s.publishBlockChanged(ctx, written, statedReason, by)
	}
	b := blockOf(written.Entity, s.D.Clock(), itemNeeds)
	if (was.blocked != b.blocked || deref(was.source) != deref(b.source)) && (written.Archetype == apigen.ArchetypeTicket.String() || written.Archetype == apigen.ArchetypeEpic.String()) {
		s.D.Agents().EntityChanged(ctx, s.signalOf(ctx, written.Entity, b))
	}
	return Block{QualifiedID: qualify(resolve.SlugOf(ctx, s.q(), written.ProjectID), written.Number), Archetype: enum.Of(apigen.ParseArchetype, written.Archetype), Status: written.Status, Blocked: b.blocked,
		BlockSource: enum.Or(b.source), BlockSources: b.sources, BlockReason: enum.Or(b.reason), BlockedBy: enum.Or(b.blockedBy)}, nil
}
