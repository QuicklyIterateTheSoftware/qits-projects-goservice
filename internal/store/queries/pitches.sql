-- Pitches (qits-3392).

-- name: InsertPitch :exec
insert into pitch (id, project_id, agent_name, repository_id, route, screenshot, kind, viewport, color_scheme,
                   manifest_version, title, note, created_by, created_at, updated_at)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $14);

-- name: GetPitch :one
select * from pitch where id = $1;

-- name: GetPitchForUpdate :one
select * from pitch where id = $1 for update;

-- name: SearchPitches :many
-- A project's pitches, newest change first, narrowed by each filter that is
-- not null; archived ones only when include_archived is true.
select * from pitch
where project_id = @project_id
  and (sqlc.narg('agent_name')::text is null or agent_name = sqlc.narg('agent_name')::text)
  and (sqlc.narg('repository_id')::text is null or repository_id = sqlc.narg('repository_id')::text)
  and (sqlc.narg('route')::text is null or route = sqlc.narg('route')::text)
  and (sqlc.narg('screenshot')::text is null or screenshot = sqlc.narg('screenshot')::text)
  and (@include_archived::boolean or archived_at is null)
order by updated_at desc, id;

-- name: TouchPitch :exec
update pitch set updated_at = $2 where id = $1;

-- name: ArchivePitch :exec
update pitch set archived_at = $2, updated_at = $2 where id = $1;

-- name: InsertPitchVersion :exec
insert into pitch_version (pitch_id, number, html, html_bytes, note, created_at)
values ($1, $2, $3, $4, $5, $6);

-- name: GetPitchVersion :one
select * from pitch_version where pitch_id = $1 and number = $2;

-- name: LatestPitchVersion :one
select coalesce(max(number), 0)::integer from pitch_version where pitch_id = $1;

-- name: LatestPitchVersions :many
-- The highest version number of each pitch.
select pitch_id, max(number)::integer as latest from pitch_version where pitch_id = any(@ids::uuid[]) group by pitch_id;

-- name: ListPitchVersionInfos :many
-- A pitch's versions without their HTML, oldest first.
select number, html_bytes, note, created_at from pitch_version where pitch_id = $1 order by number;
