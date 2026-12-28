-- name: InsertProject :exec
insert into project (id, name, slug, description, dns_domain, dns_type, dns_value, announced_at)
values ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: GetProject :one
select * from project where id = $1;

-- name: GetProjectBySlug :one
select * from project where slug = $1;

-- name: ListProjects :many
select * from project order by slug, id;

-- name: ProjectSlugTaken :one
select exists (select 1 from project where slug = $1);

-- name: UpdateProject :one
update project set name = $2, description = $3 where id = $1 returning *;

-- name: DeleteProject :execrows
delete from project where id = $1;

-- name: SetProjectConfig :exec
update project
set supports_environments = $2, front_desk_lifecycle = $3, delivery_enabled = $4,
    delivery_enabled_at = $5, delivery_start_refined = $6, delivery_approves = $7,
    release_feature_freeze = $8, standing_agents = $9, name_sources = $10, new_conversation_seconds = $11
where id = $1;

-- name: ProjectSlugs :many
select id, slug from project where id = any(@ids::text[]);

-- name: ListProjectsByName :many
-- A name is not unique: two rows are an ambiguous name.
select * from project where name = $1 order by slug;
