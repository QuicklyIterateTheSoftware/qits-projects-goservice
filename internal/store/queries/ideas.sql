-- Ideas (qits-3392).

-- name: NextIdeaNumber :one
-- Takes the project's next idea number (qits-3611). Run it in a transaction
-- of its own, so a create that rolls back leaves a gap: a number is never
-- reused.
insert into idea_number_sequence (project_id, next_number) values ($1, 2)
on conflict (project_id) do update set next_number = idea_number_sequence.next_number + 1
returning (next_number - 1)::bigint as number;

-- name: InsertIdea :exec
insert into idea (id, project_id, number, title, description, enabled_by, status, archived, created_at, updated_at)
values ($1, $2, $3, $4, $5, $6, $7, false, $8, $8);

-- name: GetIdea :one
select * from idea where id = $1;

-- name: GetIdeaIDByNumber :one
-- The id of the idea a logical id names: its project and its number.
select id from idea where project_id = $1 and number = $2;

-- name: GetIdeaForUpdate :one
select * from idea where id = $1 for update;

-- name: ListProjectIdeas :many
-- The ideas of these projects, oldest first: with the archived ones when
-- include_archived is true, at one status when status is not null.
select * from idea
where project_id = any(@project_ids::text[])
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

-- name: ListIdeaNumbers :many
-- The numbers of the named ideas, for the work rows naming them.
select id, number from idea where id = any(@ids::text[]);
