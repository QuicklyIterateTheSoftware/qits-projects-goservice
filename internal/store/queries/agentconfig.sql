-- Agent configuration (qits-3394).

-- name: ListSurfaceConfigurations :many
select * from agent_surface_configuration order by surface_key;

-- name: GetSurfaceConfiguration :one
select * from agent_surface_configuration where surface_key = $1;

-- name: UpsertSurfaceConfiguration :exec
-- Writes a surface's row; a new row is created at updated_at, an existing
-- one keeps its created_at. The update locks the row until the transaction
-- ends, so two writes of one surface run one after the other.
insert into agent_surface_configuration (surface_key, harness, model, effort, remote_control, permission_mode,
                                         activity_tracking, system_prompt, initial_prompt, disabled_plugins,
                                         updated_by, created_at, updated_at)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $12)
on conflict (surface_key) do update
    set harness = excluded.harness, model = excluded.model, effort = excluded.effort,
        remote_control = excluded.remote_control, permission_mode = excluded.permission_mode,
        activity_tracking = excluded.activity_tracking, system_prompt = excluded.system_prompt,
        initial_prompt = excluded.initial_prompt, disabled_plugins = excluded.disabled_plugins,
        updated_by = excluded.updated_by, updated_at = excluded.updated_at;

-- name: ListMcpAttachments :many
select * from agent_surface_mcp_attachment order by surface_key, position;

-- name: ListSurfaceMcpAttachments :many
select * from agent_surface_mcp_attachment where surface_key = $1 order by position;

-- name: DeleteSurfaceMcpAttachments :exec
delete from agent_surface_mcp_attachment where surface_key = $1;

-- name: InsertMcpAttachment :exec
insert into agent_surface_mcp_attachment (id, surface_key, server_key, position, narrow_project, narrow_repository,
                                          narrow_workspace, read_only, allowed_tools)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: ListExternalAttachments :many
select * from agent_surface_external_mcp_attachment order by surface_key, position;

-- name: ListSurfaceExternalAttachments :many
select * from agent_surface_external_mcp_attachment where surface_key = $1 order by position;

-- name: ListCatalogKeyAttachments :many
select * from agent_surface_external_mcp_attachment where catalog_key = $1 order by surface_key;

-- name: DeleteSurfaceExternalAttachments :exec
delete from agent_surface_external_mcp_attachment where surface_key = $1;

-- name: InsertExternalAttachment :exec
insert into agent_surface_external_mcp_attachment (id, surface_key, catalog_key, position)
values ($1, $2, $3, $4);

-- name: InsertSurfaceRevision :exec
insert into agent_surface_configuration_revision (id, surface_key, changed_by, changed_at, snapshot)
values ($1, $2, $3, $4, $5);

-- name: ListSurfaceRevisions :many
-- A surface's trail, newest first.
select * from agent_surface_configuration_revision where surface_key = $1 order by changed_at desc, id desc;

-- name: ListCatalogEntries :many
select * from agent_mcp_catalog_entry order by catalog_key;

-- name: GetCatalogEntry :one
select * from agent_mcp_catalog_entry where catalog_key = $1;

-- name: UpsertCatalogEntry :exec
-- Writes an entry; a new one is created at updated_at, an existing one keeps
-- its created_at.
insert into agent_mcp_catalog_entry (catalog_key, display_name, url, header_name, credential_key, allowed_tools,
                                     updated_by, created_at, updated_at)
values ($1, $2, $3, $4, $5, $6, $7, $8, $8)
on conflict (catalog_key) do update
    set display_name = excluded.display_name, url = excluded.url, header_name = excluded.header_name,
        credential_key = excluded.credential_key, allowed_tools = excluded.allowed_tools,
        updated_by = excluded.updated_by, updated_at = excluded.updated_at;

-- name: DeleteCatalogEntry :exec
delete from agent_mcp_catalog_entry where catalog_key = $1;

-- name: ListCredentialInfos :many
-- The credentials without their values.
select credential_key, updated_at, updated_by from agent_mcp_credential order by credential_key;

-- name: GetCredentialValue :one
-- The one query that reads a value: for the agent configuration document.
select value from agent_mcp_credential where credential_key = $1;

-- name: UpsertCredential :exec
insert into agent_mcp_credential (credential_key, value, updated_at, updated_by)
values ($1, $2, $3, $4)
on conflict (credential_key) do update
    set value = excluded.value, updated_at = excluded.updated_at, updated_by = excluded.updated_by;

-- name: DeleteCredential :execrows
delete from agent_mcp_credential where credential_key = $1;

-- name: ListCatalogKeysNamingCredential :many
select catalog_key from agent_mcp_catalog_entry where credential_key = $1 order by catalog_key;

-- name: ListCapabilitiesNewestFirst :many
-- Every report, newest arrival first.
select * from agent_harness_capability order by reported_at desc, image_version desc;

-- name: UpsertCapability :exec
-- Writes a harness's report for an image version; an existing row keeps its
-- id.
insert into agent_harness_capability (id, harness, image_version, harness_version, models, effort_levels,
                                      models_enumerated, effort_supported, authenticated, auth_detail, probe_failed,
                                      probe_detail, reported_by, reported_at)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
on conflict (harness, image_version) do update
    set harness_version = excluded.harness_version, models = excluded.models,
        effort_levels = excluded.effort_levels, models_enumerated = excluded.models_enumerated,
        effort_supported = excluded.effort_supported, authenticated = excluded.authenticated,
        auth_detail = excluded.auth_detail, probe_failed = excluded.probe_failed,
        probe_detail = excluded.probe_detail, reported_by = excluded.reported_by,
        reported_at = excluded.reported_at;

-- name: LatestSurfaceChange :one
-- The newest surface revision outside the guide's own keys: the agent
-- configuration document a desk is created with carries it, so the desk's
-- spec moves only when a surface does (Java latestChangeAt).
select changed_at from agent_surface_configuration_revision where surface_key not like 'guide.%'
order by changed_at desc limit 1;
