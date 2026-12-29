-- Work items (qits-3391).

-- name: NextEntityNumber :one
-- Takes the project's next number. Run it in a transaction of its own, so
-- a create that rolls back leaves a gap.
insert into entity_number_sequence (project_id, next_number) values ($1, 2)
on conflict (project_id) do update set next_number = entity_number_sequence.next_number + 1
returning (next_number - 1)::bigint as number;

-- name: InsertEntity :exec
insert into entity (
    id, project_id, archetype, number, title, slug, slug_scope, description, status,
    ticket_type, impetus, assignee, assignee_claimed, created_by, repository_id, inspired_by,
    related_to, error_issue, priority, created_at, updated_at, assignee_type, assignee_id,
    created_by_agent_id, created_by_work_id)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25);

-- name: GetEntity :one
select * from entity where id = $1;

-- name: GetEntityForUpdate :one
select * from entity where id = $1 for update;

-- name: GetEntityByNumber :one
select * from entity where project_id = $1 and number = $2;

-- name: ListEntities :many
select * from entity where id = any(@ids::text[]) order by created_at, id;

-- name: ListProjectEntities :many
select * from entity where project_id = $1 order by created_at, id;

-- name: ListProjectEntityRows :many
-- ListProjectEntities of these projects as a list reads it (qits-5108): the
-- description only of the archetypes it excerpts (empty for the others), and
-- of it only the first @lead characters the excerpt reads. A SQL_ASCII
-- database counts bytes, so there it is the bytes they can take.
select id, causation_id, project_id, archetype, number, title, slug, slug_scope,
    coalesce(left(case when archetype = any(@excerpted::text[]) then description end,
        (case when current_setting('server_encoding') = 'SQL_ASCII' then 4 else 1 end) * @lead::int), '')::text as description,
    status, blocked, dispatch_continues, pre_approved_by, blocked_by, blocked_reason, agent_waiting_since,
    agent_waiting_cause, agent_waiting_on, agent_activity_at, ticket_type, impetus, assignee, assignee_claimed,
    created_by, superseded_by_entity_id, outcome, repository_id, implemented_at, implementing_at, inspired_by,
    related_to, error_issue, priority, created_at, updated_at, assignee_type, assignee_id, returned_at, release_due_at,
    created_by_agent_id, created_by_work_id
from entity where project_id = any(@projects::text[]) order by created_at, id;

-- name: ListEntityRowsOf :many
-- The rows of ListProjectEntityRows that ids name, in no order.
select id, causation_id, project_id, archetype, number, title, slug, slug_scope,
    coalesce(left(case when archetype = any(@excerpted::text[]) then description end,
        (case when current_setting('server_encoding') = 'SQL_ASCII' then 4 else 1 end) * @lead::int), '')::text as description,
    status, blocked, dispatch_continues, pre_approved_by, blocked_by, blocked_reason, agent_waiting_since,
    agent_waiting_cause, agent_waiting_on, agent_activity_at, ticket_type, impetus, assignee, assignee_claimed,
    created_by, superseded_by_entity_id, outcome, repository_id, implemented_at, implementing_at, inspired_by,
    related_to, error_issue, priority, created_at, updated_at, assignee_type, assignee_id, returned_at, release_due_at,
    created_by_agent_id, created_by_work_id
from entity where id = any(@ids::text[]);

-- name: ListProjectEntityKeys :many
-- What the filters, the backlog order and the tree of a list of these projects read
-- of their items (qits-5573, qits-5892), so that only the items answered are read whole.
select e.id, e.project_id, e.archetype, e.number, e.status, e.blocked, e.agent_waiting_since, e.agent_waiting_on,
    e.ticket_type, e.assignee, e.assignee_id, e.superseded_by_entity_id, e.outcome, e.error_issue, e.priority, e.created_at,
    m.parent_id, m.position
from entity e left join entity_membership m on m.child_id = e.id
where e.project_id = any(@projects::text[]) order by e.created_at, e.id;

-- name: ListEntityRowsByStatus :many
-- The rows of ListProjectEntityRows of every project, or of these, with this archetype and
-- status (qits-5417), newest first, at most @most. The app asks for the open issues on every
-- page: plain equality, so that a generic plan too finds them by the index.
-- What a deleted project left behind is not among them.
select id, causation_id, project_id, archetype, number, title, slug, slug_scope,
    coalesce(left(case when archetype = any(@excerpted::text[]) then description end,
        (case when current_setting('server_encoding') = 'SQL_ASCII' then 4 else 1 end) * @lead::int), '')::text as description,
    status, blocked, dispatch_continues, pre_approved_by, blocked_by, blocked_reason, agent_waiting_since,
    agent_waiting_cause, agent_waiting_on, agent_activity_at, ticket_type, impetus, assignee, assignee_claimed,
    created_by, superseded_by_entity_id, outcome, repository_id, implemented_at, implementing_at, inspired_by,
    related_to, error_issue, priority, created_at, updated_at, assignee_type, assignee_id, returned_at, release_due_at,
    created_by_agent_id, created_by_work_id
from entity
where archetype = @archetype and status = @status
    and (sqlc.narg('assignee_id')::uuid is null or assignee_id = sqlc.narg('assignee_id')::uuid)
    and (sqlc.narg('projects')::text[] is null or project_id = any(sqlc.narg('projects')::text[]))
    and exists (select 1 from project p where p.id = entity.project_id)
order by created_at desc, id desc limit sqlc.narg('most')::bigint;

-- name: ListEntityRows :many
-- ListEntityRowsByStatus with any of the filters left out.
select id, causation_id, project_id, archetype, number, title, slug, slug_scope,
    coalesce(left(case when archetype = any(@excerpted::text[]) then description end,
        (case when current_setting('server_encoding') = 'SQL_ASCII' then 4 else 1 end) * @lead::int), '')::text as description,
    status, blocked, dispatch_continues, pre_approved_by, blocked_by, blocked_reason, agent_waiting_since,
    agent_waiting_cause, agent_waiting_on, agent_activity_at, ticket_type, impetus, assignee, assignee_claimed,
    created_by, superseded_by_entity_id, outcome, repository_id, implemented_at, implementing_at, inspired_by,
    related_to, error_issue, priority, created_at, updated_at, assignee_type, assignee_id, returned_at, release_due_at,
    created_by_agent_id, created_by_work_id
from entity
where (sqlc.narg('archetype')::text is null or archetype = sqlc.narg('archetype')::text)
    and (sqlc.narg('status')::text is null or status = sqlc.narg('status')::text)
    and (sqlc.narg('assignee_id')::uuid is null or assignee_id = sqlc.narg('assignee_id')::uuid)
    and (sqlc.narg('projects')::text[] is null or project_id = any(sqlc.narg('projects')::text[]))
    and exists (select 1 from project p where p.id = entity.project_id)
order by created_at desc, id desc limit sqlc.narg('most')::bigint;

-- name: ListProjectRoots :many
-- A project's roots but its issues: the siblings a root's priority ranks among.
select e.* from entity e
where e.project_id = $1 and e.archetype <> 'ISSUE'
  and not exists (select 1 from entity_membership m where m.child_id = e.id)
order by e.created_at, e.id;

-- name: SaveEntity :exec
-- Writes every column a write may change but the assignee's, which SetHolder
-- writes: a write that read the item earlier never undoes another's take.
update entity set
    archetype = $2, title = $3, slug_scope = $4, description = $5, status = $6, blocked = $7,
    dispatch_continues = $8, pre_approved_by = $9, blocked_by = $10, blocked_reason = $11,
    agent_waiting_since = $12, agent_waiting_cause = $13, agent_waiting_on = $14,
    agent_activity_at = $15, ticket_type = $16, impetus = $17, created_by = $18,
    superseded_by_entity_id = $19, outcome = $20, repository_id = $21, implemented_at = $22,
    implementing_at = $23, inspired_by = $24, related_to = $25, error_issue = $26, priority = $27,
    updated_at = $28, release_due_at = $29, created_by_agent_id = $30, created_by_work_id = $31
where id = $1;

-- name: SetHolder :exec
-- Writes who holds the item. The caller has locked the row and judged its
-- present holder.
update entity set assignee = $2, assignee_type = $3, assignee_id = $4, assignee_claimed = $5, returned_at = $6 where id = $1;

-- name: LockEntities :many
-- Locks the items until the transaction ends, always in the same order.
select * from entity where id = any(@ids::text[]) order by id for update;

-- name: ListUnidentifiedHolders :many
-- The items not at an end whose assignee is a name without an id.
select id, project_id, assignee::text as assignee, assignee_claimed from entity
where btrim(coalesce(assignee, '')) <> '' and assignee_id is null and status not in ('DONE', 'DROPPED')
order by project_id, created_at, id;

-- name: IdentifyHolder :execrows
-- Gives the item's assignee its id, unless somebody wrote the item's assignee
-- meanwhile. It is no edit: updated_at stays.
update entity set assignee = @name::text, assignee_type = @type::text, assignee_id = @holder_id::uuid
where id = @id and assignee = @was::text and assignee_id is null;

-- name: SetEntityPriority :exec
update entity set priority = $2, updated_at = $3 where id = $1;

-- name: DeleteEntity :exec
delete from entity where id = $1;

-- name: SlugsInScope :many
select slug from entity where slug_scope = $1;

-- name: EntityBriefs :many
select number, archetype, status, title, updated_at from entity
where project_id = $1 and number = any(@numbers::bigint[]);

-- name: ListCriteria :many
select * from entity_acceptance_criterion where entity_id = any(@ids::text[])
order by entity_id, position;

-- name: DeleteCriteria :exec
delete from entity_acceptance_criterion where entity_id = $1;

-- name: InsertCriterion :exec
insert into entity_acceptance_criterion (entity_id, position, text) values ($1, $2, $3);

-- name: ListTags :many
select * from entity_tag where entity_id = any(@ids::text[]);

-- name: DeleteTags :exec
delete from entity_tag where entity_id = $1;

-- name: InsertTag :exec
insert into entity_tag (entity_id, tag) values ($1, $2);

-- name: ListNeedsOf :many
-- The needs of the waiting items, with the needed items' rows beside them. A
-- needed item may be of another project, so each has its own project's slug.
select n.entity_id, n.needed_entity_id, n.status, n.created_at,
       e.title, e.archetype, e.status as current_status, e.number, e.project_id, coalesce(p.slug, '')::text as project_slug
from work_need n join entity e on e.id = n.needed_entity_id
left join project p on p.id = e.project_id
where n.entity_id = any(@ids::text[])
order by n.created_at, n.needed_entity_id;

-- name: ListProjectNeeds :many
-- ListNeedsOf for all items of these projects.
select n.entity_id, n.needed_entity_id, n.status, n.created_at,
       e.title, e.archetype, e.status as current_status, e.number, e.project_id, coalesce(p.slug, '')::text as project_slug
from work_need n
join entity w on w.id = n.entity_id
join entity e on e.id = n.needed_entity_id
left join project p on p.id = e.project_id
where w.project_id = any(@projects::text[])
order by n.created_at, n.needed_entity_id;

-- name: NeedersOf :many
-- Who waits on the needed items, and for which status.
select entity_id, needed_entity_id, status from work_need
where needed_entity_id = any(@ids::text[])
order by created_at, entity_id;

-- name: DeleteNeeds :exec
delete from work_need where entity_id = $1;

-- name: InsertNeed :exec
insert into work_need (entity_id, needed_entity_id, status, created_at) values ($1, $2, $3, $4);

-- name: ListOutsideNeedsOf :many
-- What the waiting items need that is no work item.
select * from work_need_outside where entity_id = any(@ids::text[]) order by created_at, key;

-- name: ListProjectOutsideNeeds :many
select n.* from work_need_outside n join entity w on w.id = n.entity_id
where w.project_id = any(@projects::text[]) order by n.created_at, n.key;

-- name: InsertOutsideNeed :exec
-- A need the item has already keeps its state.
insert into work_need_outside (entity_id, key, kind, release_request, project_id, project_slug, repository_id, repository,
    branch, due_at, current_status, created_at, changed_at)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $12)
on conflict (entity_id, key) do nothing;

-- name: DeleteOutsideNeedsBut :exec
delete from work_need_outside where entity_id = @entity_id and key <> all(@keys::text[]);

-- name: SetOutsideNeed :exec
update work_need_outside set state = @state, current_status = @current_status, reason = @reason, follows = @follows,
    changed_at = @changed_at
where entity_id = @entity_id and key = @key;

-- name: SetOutsideNeedsTold :exec
-- Whether the holder heard that all needs of the items are met; null for not.
update work_need_outside set told_at = @told_at where entity_id = any(@ids::text[]);

-- name: ListOpenOutsideNeeds :many
-- What can still change, of the items that are not closed, but the dates. A
-- branch that cannot be met any more can be pushed again; a request that
-- ended has ended.
select n.* from work_need_outside n join entity w on w.id = n.entity_id
where w.status not in ('DONE', 'DROPPED') and (n.kind in ('RELEASE_REQUEST', 'BRANCH') and n.state = 'OPEN'
    or n.kind = 'BRANCH' and n.state = 'IMPOSSIBLE')
order by n.created_at, n.entity_id, n.key;

-- name: ListOutsideNeedsOfRequest :many
select n.* from work_need_outside n join entity w on w.id = n.entity_id
where w.status not in ('DONE', 'DROPPED') and n.state = 'OPEN' and (n.release_request = @request or n.follows = @request)
order by n.created_at, n.entity_id, n.key;

-- name: ListOutsideNeedsOfBranch :many
select n.* from work_need_outside n join entity w on w.id = n.entity_id
where w.status not in ('DONE', 'DROPPED') and n.state <> 'MET' and n.branch = @branch and n.repository = @repository
  and (n.project_slug = @project or n.project_id = @project)
order by n.created_at, n.entity_id, n.key;

-- name: RenameNeededRepository :execrows
-- A repository got another name: the needs stated before that follow it. A later one that has the old name
-- means the repository that has it now.
update work_need_outside set repository = @new_name
where repository = @old_name and (project_slug = @project or project_id = @project) and created_at < @renamed_at::timestamptz;

-- name: ListDueNeeds :many
select n.* from work_need_outside n join entity w on w.id = n.entity_id
where w.status not in ('DONE', 'DROPPED') and n.kind = 'DATE' and n.state = 'OPEN' and n.due_at <= @now
order by n.due_at, n.entity_id, n.key;

-- name: NextDueNeed :one
select n.due_at from work_need_outside n join entity w on w.id = n.entity_id
where w.status not in ('DONE', 'DROPPED') and n.kind = 'DATE' and n.state = 'OPEN'
order by n.due_at limit 1;

-- name: GetMembership :one
select * from entity_membership where child_id = $1;

-- name: ListChildren :many
select * from entity_membership where parent_id = $1 order by position, id;

-- name: ListChildrenOfAll :many
select * from entity_membership where parent_id = any(@ids::text[]) order by position, id;

-- name: MaxPosition :one
select coalesce(max(position), -1)::integer as position from entity_membership where parent_id = $1;

-- name: InsertMembership :exec
insert into entity_membership (id, parent_id, child_id, position, created_at, updated_at)
values ($1, $2, $3, $4, $5, $6);

-- name: SetMembership :exec
update entity_membership set parent_id = $2, position = $3, updated_at = $4 where child_id = $1;

-- name: DeleteMembership :exec
delete from entity_membership where child_id = $1;

-- name: CloseGapAfter :exec
update entity_membership set position = position - 1, updated_at = $3
where parent_id = $1 and position > $2;

-- name: InsertComment :exec
insert into entity_comment (id, entity_id, author, author_work_id, body, created_at, updated_at)
values ($1, $2, $3, $4, $5, $6, $7);

-- name: GetComment :one
select * from entity_comment where id = $1;

-- name: ListCommentsOf :many
select * from entity_comment where entity_id = any(@ids::text[]) order by created_at, id;

-- name: UpdateCommentBody :exec
update entity_comment set body = $2, updated_at = $3 where id = $1;

-- name: DeleteComment :exec
delete from entity_comment where id = $1;

-- name: InsertAudit :exec
insert into audit_entry (id, entity_type, entity_id, epic_id, operation, changed_by, changed_at, snapshot)
values ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: ListAuditOfRoot :many
select * from audit_entry where epic_id = $1 order by changed_at desc, id desc;

-- name: ListAuditOfEntity :many
select * from audit_entry where entity_type = $1 and entity_id = $2 order by changed_at desc, id desc;

-- name: ListMembershipsOf :many
select * from entity_membership where child_id = any(@ids::text[]);

-- name: AllocateEntityNumbers :one
-- Takes count numbers in one go and answers the first: a supersede's
-- copied tree. Run it in a transaction of its own, as NextEntityNumber.
insert into entity_number_sequence (project_id, next_number) values ($1, $2::bigint + 1)
on conflict (project_id) do update set next_number = entity_number_sequence.next_number + $2::bigint
returning (next_number - $2::bigint)::bigint as first;

-- name: ListBySlugScopes :many
select id, slug, slug_scope from entity where slug_scope = any(@scopes::text[]) order by created_at, id;

-- name: RecordAgentWaiting :exec
-- Java AgentWaitingService.record's native update: the session's frame,
-- and never updated_at.
update entity set agent_activity_at = @agent_activity_at, agent_waiting_since = @agent_waiting_since,
    agent_waiting_cause = @agent_waiting_cause, agent_waiting_on = @agent_waiting_on
where id = @id;

-- name: ListAgentWaitingBetween :many
-- The rows whose agent's wait crossed the debounce in (after, up_to]
-- (Java AgentWaitingService.waitingSince).
select * from entity
where agent_waiting_since > @after and agent_waiting_since <= @up_to and agent_waiting_on is null
order by agent_waiting_since, id;

-- name: ListPreApprovedAtRefinedWithNeeds :many
-- Java EntityDispatchService.preApprovedAtRefinedWithNeeds.
select e.id from entity e
where e.archetype in ('EPIC', 'TICKET') and e.status = 'REFINED' and e.dispatch_continues
  and e.pre_approved_by is not null and not e.blocked
  and (exists (select 1 from work_need n where n.entity_id = e.id)
    or exists (select 1 from work_need_outside o where o.entity_id = e.id))
order by e.project_id, e.number;

-- name: ListVerifiedToReconcile :many
-- What the wrapper-done reconcile looks at: every VERIFIED ticket (Java
-- TicketWrapperDone.reconcile), and a VERIFIED epic only when its release is
-- still to be asked for (qits-5420) or, from before that was stored, when its
-- thread says the platform asks again (@asks_again, qits-4666). An epic stays
-- VERIFIED until a person closes it, so the others are old ones.
select * from entity e where e.status = 'VERIFIED' and (e.archetype = 'TICKET' or e.archetype = 'EPIC' and (
    e.release_due_at is not null or exists (
    select 1 from entity_comment c where c.entity_id = e.id and strpos(c.body, @asks_again::text) > 0)))
order by e.project_id, e.number;

-- name: HoldItemRelease :execrows
-- One replica asks for the release of an item at a time: 0 rows when another one does. The hold ends
-- by itself, in case its replica did.
insert into item_release (entity_id, holder, held_until)
values (@entity_id, @holder::text, now() + make_interval(secs => @seconds::int))
on conflict (entity_id) do update set holder = excluded.holder, held_until = excluded.held_until
where item_release.held_until is null or item_release.held_until < now();

-- name: LetGoOfItemRelease :exec
update item_release set holder = null, held_until = null where entity_id = @entity_id and holder = @holder::text;

-- name: GetItemRelease :one
select * from item_release where entity_id = $1;

-- name: SweptForItemRelease :exec
update item_release set swept_for = @due_at where entity_id = @entity_id;

-- name: ListItemReleaseBranches :many
select * from item_release_branch where entity_id = $1 order by due_at, repository_id, branch;

-- name: AddItemReleaseBranch :exec
insert into item_release_branch (entity_id, due_at, repository_id, branch, commit_sha)
values ($1, $2, $3, $4, $5) on conflict do nothing;

-- name: CommitOfItemReleaseBranch :exec
update item_release_branch set commit_sha = @commit_sha::text
where entity_id = @entity_id and due_at = @due_at and repository_id = @repository_id and branch = @branch and commit_sha is null;

-- name: ReopenItemReleaseBranch :exec
update item_release_branch set reopens = @reopens::text
where entity_id = @entity_id and due_at = @due_at and repository_id = @repository_id and branch = @branch;

-- name: TakeItemReleaseBranch :exec
update item_release_branch set taken_at = now()
where entity_id = $1 and due_at = $2 and repository_id = $3 and branch = $4 and taken_at is null;

-- name: ReleaseAsked :exec
-- The epic's release was asked for, unless the epic was moved to VERIFIED anew since.
update entity set release_due_at = null where id = $1 and release_due_at = $2;

-- name: EntityNames :many
-- What the qualified ids of ids are made of.
select e.id, p.slug, e.number from entity e join project p on p.id = e.project_id where e.id = any(@ids::text[]);

-- name: GetGivenUpBranch :one
select * from given_up_branch where entity_id = $1 and repository_id = $2 and branch = $3;

-- name: ClaimGivenUpBranch :execrows
-- The row of a branch about to be given up, not confirmed yet. No row when
-- another call confirmed one since the caller read it (@seen, its kept_at). A
-- confirmed row of a branch that is there says that it came back.
insert into given_up_branch as g (entity_id, repository_id, repository, branch, commit_sha, reason, given_up_by, given_up_by_name, given_up_at)
values (@entity_id, @repository_id, @repository, @branch, @commit_sha, @reason, @given_up_by, @given_up_by_name, @given_up_at)
on conflict (entity_id, repository_id, branch) do update set repository = excluded.repository, commit_sha = excluded.commit_sha,
    reason = excluded.reason, given_up_by = excluded.given_up_by, given_up_by_name = excluded.given_up_by_name,
    given_up_at = excluded.given_up_at, kept_at = null, returned_kept_at = coalesce(g.kept_at, g.returned_kept_at)
where g.kept_at is not distinct from sqlc.narg('seen')::timestamptz;

-- name: ConfirmGivenUpBranch :execrows
-- The git host keeps the commit: the branch is given up from now on.
update given_up_branch set repository = @repository, reason = @reason, given_up_by = @given_up_by, given_up_by_name = @given_up_by_name,
    given_up_at = @given_up_at, kept_at = @kept_at::timestamptz, returned_kept_at = null, looked_at = null
where entity_id = @entity_id and repository_id = @repository_id and branch = @branch and commit_sha = @commit_sha and kept_at is null;

-- name: DropGivenUpClaim :one
-- Takes back the claim of one call, and tells how many rows that were. A
-- branch that was given up before and came back stays known as that.
with returned as (
    update given_up_branch r set kept_at = r.returned_kept_at
    where r.entity_id = @entity_id and r.repository_id = @repository_id and r.branch = @branch and r.commit_sha = @commit_sha
        and r.given_up_at = @given_up_at and r.kept_at is null and r.returned_kept_at is not null
    returning 1
), dropped as (
    delete from given_up_branch d
    where d.entity_id = @entity_id and d.repository_id = @repository_id and d.branch = @branch and d.commit_sha = @commit_sha
        and d.given_up_at = @given_up_at and d.kept_at is null and d.returned_kept_at is null
    returning 1
)
select ((select count(*) from returned) + (select count(*) from dropped))::bigint;

-- name: ListGivenUpBranches :many
-- The ones of an item whose branch did not come back, in the order they were given up.
select * from given_up_branch
where entity_id = $1 and kept_at is not null and returned_kept_at is distinct from kept_at
order by given_up_at, repository, branch;

-- name: ListGivenUpOfVerified :many
-- Those of every VERIFIED item.
select g.* from given_up_branch g join entity e on e.id = g.entity_id
where e.status = 'VERIFIED' and g.kept_at is not null and g.returned_kept_at is distinct from g.kept_at
order by e.project_id, e.number, g.repository, g.branch;

-- name: ListGivenUpOfBranch :many
-- Those of one branch: of one item, unless a project's slug was used again.
select * from given_up_branch
where repository_id = @repository_id and branch = @branch and kept_at is not null and returned_kept_at is distinct from kept_at
order by entity_id;

-- name: LookAtGivenUpBranches :many
-- Up to @max of those of all items, the ones not looked at for the longest
-- time. They are marked as looked at now, so that the next pass takes others.
update given_up_branch g set looked_at = @now::timestamptz
from (select entity_id, repository_id, branch from given_up_branch
      where kept_at is not null and returned_kept_at is distinct from kept_at
      order by looked_at nulls first, given_up_at, entity_id, repository_id, branch
      limit @max for update skip locked) n
where g.entity_id = n.entity_id and g.repository_id = n.repository_id and g.branch = n.branch
returning g.*;

-- name: MarkGivenUpReturned :execrows
-- The branch is there again. None when it was given up anew since the caller
-- read the row (@kept_at), or is marked already.
update given_up_branch set returned_kept_at = kept_at
where entity_id = @entity_id and repository_id = @repository_id and branch = @branch and kept_at = @kept_at::timestamptz
    and returned_kept_at is distinct from kept_at;

-- name: ListBrokenGiveUps :many
-- The rows that are still not confirmed: the call that wrote them broke off.
-- Those of @given_up_by only, when it is set.
select * from given_up_branch
where kept_at is null and given_up_at < @before::timestamptz
    and (sqlc.narg('given_up_by')::text is null or given_up_by = sqlc.narg('given_up_by')::text)
order by given_up_at, entity_id, repository_id, branch;

-- name: TryStaleBranchSweep :one
-- One call removes stale branches at a time; the lock ends with the transaction.
select pg_try_advisory_xact_lock(hashtextextended('stale-branch-sweep', 0));

-- name: ListThreadsToDesk :many
-- What the delivery desk is told of when it starts anew (qits-5515): the
-- threads of the items of every project that are not VERIFIED or at an end and
-- hold a comment that may mention it, oldest comment first. Only such a comment
-- has its text.
select c.id, c.entity_id, c.author, c.author_work_id, c.created_at,
    (case when c.body ilike '%@desk%' then c.body else '' end)::text as body, e.project_id, e.number, e.title, p.slug
from entity_comment c join entity e on e.id = c.entity_id join project p on p.id = e.project_id
where e.status not in ('VERIFIED', 'DONE', 'DROPPED', 'RESOLVED', 'OBSOLETE')
    and exists (select 1 from entity_comment m where m.entity_id = e.id and m.body ilike '%@desk%')
order by c.created_at, c.id;

-- name: ListBlockedWork :many
-- The items of every project that somebody blocked and that are not at an end,
-- the newest change first.
select e.project_id, e.number, e.title, e.blocked_reason, p.slug from entity e join project p on p.id = e.project_id
where e.blocked and e.status not in ('DONE', 'DROPPED', 'RESOLVED', 'OBSOLETE')
order by e.updated_at desc, e.id;

-- name: ListOpenIssueAuthors :many
-- The open issues of every project with who filed them, newest first.
select e.project_id, e.number, e.title, e.created_at, e.created_by::text as created_by, p.slug
from entity e join project p on p.id = e.project_id
where e.archetype = 'ISSUE' and e.status = 'OPEN' and e.created_by is not null
order by e.created_at desc, e.id;
