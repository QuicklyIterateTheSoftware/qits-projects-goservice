-- Ideas (qits-3392).

-- name: InsertIdea :exec
insert into idea (id, project_id, title, description, enabled_by, status, archived, created_at, updated_at)
values ($1, $2, $3, $4, $5, $6, false, $7, $7);

-- name: GetIdea :one
select * from idea where id = $1;

-- name: GetIdeaForUpdate :one
select * from idea where id = $1 for update;

-- name: ListProjectIdeas :many
-- A project's ideas, oldest first: with the archived ones when
-- include_archived is true, at one status when status is not null.
select * from idea
where project_id = @project_id
  and (@include_archived::boolean or not archived)
  and (sqlc.narg('status')::text is null or status = sqlc.narg('status')::text)
order by created_at, id;

-- name: ListIdeasEnabledBy :many
select * from idea where enabled_by = $1 order by created_at, id;

-- name: IdeaEnablesAny :one
select exists (select 1 from idea where enabled_by = $1);

-- name: SaveIdea :exec
-- Writes every column a write may change.
update idea set
    title = $2, description = $3, enabled_by = $4, status = $5, archived = $6,
    archive_reason = $7, archived_at = $8, priority = $9, updated_at = $10
where id = $1;

-- name: ListInspiredBy :many
-- The work naming an idea as its inspiration, every status, oldest first.
select * from entity where inspired_by = $1 order by created_at, id;

-- name: StatusesInspiredBy :many
select status from entity where inspired_by = $1;

-- name: ListIdeaIDs :many
-- Every idea's id, for the boot pass that re-derives their statuses.
select id from idea order by id;
