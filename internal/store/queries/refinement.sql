-- Refinement rooms (qits-3393).

-- name: InsertRefinement :one
-- A new room; no row when the entity has one already (two opens racing).
insert into refinement (entity_id, project_id, repository_id, label, created_at, last_demand_at)
values ($1, $2, $3, $4, $5, $5)
on conflict (entity_id) do nothing
returning id, entity_id, project_id, repository_id, label, created_at, causation_id, last_demand_at,
    session_id, session_state, session_detail, session_command_id, ready_since;

-- name: GetRefinement :one
select id, entity_id, project_id, repository_id, label, created_at, causation_id, last_demand_at,
    session_id, session_state, session_detail, session_command_id, ready_since
from refinement where id = $1;

-- name: GetRefinementByEntity :one
select id, entity_id, project_id, repository_id, label, created_at, causation_id, last_demand_at,
    session_id, session_state, session_detail, session_command_id, ready_since
from refinement where entity_id = $1;

-- name: ListProjectRefinements :many
-- A project's rooms, oldest first.
select id, entity_id, project_id, repository_id, label, created_at, causation_id, last_demand_at,
    session_id, session_state, session_detail, session_command_id, ready_since
from refinement where project_id = $1 order by created_at, id;

-- name: ListRefinements :many
select id, entity_id, project_id, repository_id, label, created_at, causation_id, last_demand_at,
    session_id, session_state, session_detail, session_command_id, ready_since
from refinement order by id;

-- name: ListRooms :many
-- The rooms of every project there is, oldest first, each with what its agent is named by. The slug is
-- empty for a project without one, the number 0 when the room's item is gone.
select sqlc.embed(r), p.slug, coalesce(e.number, 0)::bigint as number, coalesce(e.title, '')::text as title,
    coalesce(e.status, '')::text as status
from refinement r join project p on p.id = r.project_id left join entity e on e.id = r.entity_id
order by r.created_at, r.id;

-- name: DeleteProjectRefinements :execrows
delete from refinement where project_id = $1;

-- name: SetRefinementDemand :exec
-- Stamps (a time) or clears (null) when the session was last asked for.
update refinement set last_demand_at = $2 where id = $1;

-- name: SetRefinementReadySince :exec
-- Since when the room's item is ready for dev or later; null: it is not.
update refinement set ready_since = $2 where id = $1;

-- name: ClearRefinementDemand :exec
-- Forgets a demand of the session, unless it was asked for again since.
update refinement set last_demand_at = null where id = @id and last_demand_at = @asked::timestamptz;

-- name: DeleteRefinement :execrows
delete from refinement where id = $1;

-- name: GetPromptDraft :one
select * from refinement_prompt_draft where refinement_id_fk = $1;

-- name: UpsertPromptDraft :one
-- Writes the draft; every write bumps prompt_version (the first is 1).
insert into refinement_prompt_draft (refinement_id_fk, content, serialized_prompt, prompt_version, updated_at)
values ($1, $2, $3, 1, $4)
on conflict (refinement_id_fk) do update set
    content = excluded.content,
    serialized_prompt = excluded.serialized_prompt,
    prompt_version = refinement_prompt_draft.prompt_version + 1,
    updated_at = excluded.updated_at
returning *;

-- name: DeletePromptDraft :exec
delete from refinement_prompt_draft where refinement_id_fk = $1;

-- name: ListPromptAttachments :many
-- A room's images, oldest first.
select * from refinement_prompt_attachment where refinement_id_fk = $1 order by created_at, id;

-- name: GetPromptAttachment :one
select * from refinement_prompt_attachment where refinement_id_fk = $1 and id = $2;

-- name: InsertPromptAttachment :exec
insert into refinement_prompt_attachment (id, refinement_id_fk, mime_type, label, source, bytes, created_at)
values ($1, $2, $3, $4, $5, $6, $7);

-- name: ReplacePromptAttachment :one
-- New bytes under the same id; created_at stays.
update refinement_prompt_attachment set mime_type = $3, label = $4, source = $5, bytes = $6
where refinement_id_fk = $1 and id = $2
returning *;

-- name: DeletePromptAttachment :execrows
delete from refinement_prompt_attachment where refinement_id_fk = $1 and id = $2;

-- name: ListDesigns :many
-- A room's designs, oldest first.
select * from refinement_design where refinement_id_fk = $1 order by created_at, id;

-- name: GetDesign :one
select * from refinement_design where refinement_id_fk = $1 and id = $2;

-- name: GetDesignForUpdate :one
select * from refinement_design where refinement_id_fk = $1 and id = $2 for update;

-- name: InsertDesign :exec
insert into refinement_design (id, refinement_id_fk, title, source_route, html, html_bytes, truncated, created_by,
                               created_at, updated_at, version)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $9, 0);

-- name: SaveDesign :one
update refinement_design set title = $2, source_route = $3, html = $4, html_bytes = $5, truncated = $6,
                             version = $7, updated_at = $8
where id = $1
returning *;

-- name: DeleteDesign :execrows
delete from refinement_design where refinement_id_fk = $1 and id = $2;

-- name: ProjectHasEntities :one
-- Whether the project holds any work item: the orphan sweep trusts a
-- missing item only in a project that has some.
select exists (select 1 from entity where project_id = $1);
