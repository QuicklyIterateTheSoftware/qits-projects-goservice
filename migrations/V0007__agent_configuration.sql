-- Agent configuration (qits-3394): what each agent session surface runs as,
-- its revision trail, the MCP servers it attaches, the external MCP catalog
-- and its credentials, and the harness capabilities containers report. The
-- Java tables of qits_projects (its V16, V17, V18 and V72; V30, V31, V33 and
-- V42 changed only rows), with the same names and columns.
--
-- The development guide's parts are rows of agent_surface_configuration too,
-- under keys that start with "guide." (Java DevelopmentGuideDefaults).
--
-- What the import must change: nothing in the rows. Copy every row of the
-- seven tables as it is, agent_surface_configuration before the two
-- attachment tables (their foreign keys). The ids are text and stay as they
-- are. agent_mcp_credential.value is secret: copy it, never print or log it.

create table agent_surface_configuration (
    -- A surface key (project.work, …) or a guide key (guide.flow, …). No
    -- check: an unknown surface reads as the neutral default.
    surface_key       text        not null primary key,
    harness           text        not null check (harness in ('CLAUDE', 'KIMI')),
    -- Empty means the harness's own default.
    model             text        not null,
    -- Empty renders no --effort.
    effort            text        not null,
    remote_control    boolean     not null,
    permission_mode   text        not null check (permission_mode in ('SKIP_PERMISSIONS', 'PROMPT')),
    activity_tracking boolean     not null,
    -- Empty is a value, not an absence.
    system_prompt     text        not null,
    initial_prompt    text        not null,
    -- Who edited it last; null for the boot seed and the boot rollouts.
    updated_by        text,
    created_at        timestamptz not null,
    updated_at        timestamptz not null,
    causation_id      uuid
);

-- The built-in MCP servers (only qits today) a surface attaches.
create table agent_surface_mcp_attachment (
    id                text    not null primary key,
    surface_key       text    not null references agent_surface_configuration (surface_key) on delete cascade,
    server_key        text    not null,
    -- Render order.
    position          integer not null,
    narrow_project    boolean not null,
    narrow_repository boolean not null,
    narrow_workspace  boolean not null,
    -- Appends agentReadOnly=true to the server's URL.
    read_only         boolean not null,
    -- Pre-approved tool ids, one per line, no newline at the end.
    allowed_tools     text    not null,
    causation_id      uuid,
    constraint uq_agent_surface_mcp_attachment unique (surface_key, server_key)
);
create index ix_agent_surface_mcp_attachment_surface on agent_surface_mcp_attachment (surface_key);

-- One row per write of a surface: who, when, and the whole configuration
-- afterwards as JSON. No foreign key, so a retired surface keeps its trail.
create table agent_surface_configuration_revision (
    id           text        not null primary key,
    surface_key  text        not null,
    changed_by   text,
    changed_at   timestamptz not null,
    snapshot     text        not null,
    causation_id uuid
);
create index ix_agent_surface_revision_surface on agent_surface_configuration_revision (surface_key, changed_at);

-- What a harness binary reported, per harness and image version. The newest
-- report by arrival wins a read.
create table agent_harness_capability (
    id                text        not null primary key,
    harness           text        not null,
    image_version     text        not null,
    harness_version   text        not null,
    -- One per line, no newline at the end.
    models            text        not null,
    effort_levels     text        not null,
    models_enumerated boolean     not null,
    effort_supported  boolean     not null,
    authenticated     boolean     not null,
    auth_detail       text        not null,
    probe_failed      boolean     not null,
    probe_detail      text        not null,
    reported_by       text        not null,
    reported_at       timestamptz not null,
    causation_id      uuid,
    constraint uq_agent_harness_capability unique (harness, image_version)
);
create index ix_agent_harness_capability_harness on agent_harness_capability (harness, reported_at desc);

-- External MCP servers, defined once and attached per surface. The
-- credential is a key of agent_mcp_credential, never the value.
create table agent_mcp_catalog_entry (
    catalog_key    text        not null primary key,
    display_name   text        not null,
    url            text        not null,
    header_name    text        not null,
    credential_key text        not null,
    -- One per line, no newline at the end.
    allowed_tools  text        not null,
    updated_by     text,
    created_at     timestamptz not null,
    updated_at     timestamptz not null,
    causation_id   uuid
);

-- The catalog entries a surface attaches, rendered after the built-in ones.
-- No foreign key on catalog_key: deleting an attached entry is refused with
-- a message naming the surfaces.
create table agent_surface_external_mcp_attachment (
    id           text    not null primary key,
    surface_key  text    not null references agent_surface_configuration (surface_key) on delete cascade,
    catalog_key  text    not null,
    position     integer not null,
    causation_id uuid,
    constraint uq_agent_surface_external_mcp unique (surface_key, catalog_key)
);
create index ix_agent_surface_external_mcp_surface on agent_surface_external_mcp_attachment (surface_key);
create index ix_agent_surface_external_mcp_catalog on agent_surface_external_mcp_attachment (catalog_key);

-- The values behind the catalog's credential keys. Write-only over the APIs:
-- only the agent configuration document carries a value.
create table agent_mcp_credential (
    credential_key text        not null primary key,
    -- Secret. Never answered by a listing, never logged, never in a snapshot.
    value          text        not null,
    updated_at     timestamptz not null,
    updated_by     text,
    causation_id   uuid
);
