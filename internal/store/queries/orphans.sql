-- Orphaned work (qits-5036).

-- name: ListHeldEntities :many
-- The project's items that somebody holds and that are not verified or closed.
select * from entity
where project_id = $1 and btrim(coalesce(assignee, '')) <> '' and status not in ('VERIFIED', 'DONE', 'DROPPED')
order by number;

-- name: ListStartedWithoutHolder :many
-- The project's epics and tickets in work that are not blocked and that nobody holds.
select * from entity
where project_id = $1 and archetype in ('EPIC', 'TICKET') and status in ('IMPLEMENTING', 'IMPLEMENTED', 'VERIFYING')
    and not blocked and btrim(coalesce(assignee, '')) = ''
order by number;

-- name: ListEntitiesHeldByAgent :many
-- The items of every project that the agent holds and that are not verified or closed.
select * from entity
where assignee_type = 'AGENT' and assignee_id::text = lower(@agent_id::text) and status not in ('VERIFIED', 'DONE', 'DROPPED')
order by project_id, number;

-- name: ListOrphanedWork :many
select * from orphaned_work where project_id = $1 order by gone_since, entity_id;

-- name: SaveOrphanedWork :exec
insert into orphaned_work (entity_id, project_id, assignee, assignee_type, assignee_id, gone_since, status, issue_id, answered)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9)
on conflict (entity_id) do update set assignee = excluded.assignee, assignee_type = excluded.assignee_type,
    assignee_id = excluded.assignee_id, gone_since = excluded.gone_since, status = excluded.status,
    issue_id = excluded.issue_id, answered = excluded.answered;

-- name: DeleteOrphanedWork :exec
delete from orphaned_work where entity_id = $1;

-- name: NameOrphanedWork :execrows
-- Records that the issue names the items; those that an issue names already
-- are left out.
update orphaned_work set issue_id = @issue_id::text where entity_id = any(@ids::text[]) and issue_id is null;

-- name: GetOrphanedWorkIssue :one
select * from orphaned_work_issue where project_id = $1;

-- name: InsertOrphanedWorkIssue :exec
-- Fails when the project has an issue already.
insert into orphaned_work_issue (project_id, issue_id, items) values ($1, $2, $3);

-- name: SetOrphanedWorkIssueItems :exec
update orphaned_work_issue set items = $3 where project_id = $1 and issue_id = $2;

-- name: DeleteOrphanedWorkIssue :exec
delete from orphaned_work_issue where project_id = $1 and issue_id = $2;

-- name: TryOrphanedWorkSweep :one
-- One replica sweeps at a time; the lock ends with the transaction.
select pg_try_advisory_xact_lock(hashtextextended('orphaned-work-sweep', 0));
