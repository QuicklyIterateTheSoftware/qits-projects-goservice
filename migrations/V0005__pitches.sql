-- Pitches (qits-3392): an agent's HTML mock of one screenshot, and its
-- versions. The Java tables `pitch` and `pitch_version` of qits_projects
-- (its V77), with the same columns.
--
-- What the import must change: nothing in the rows. repository_id names a
-- githost repository and has no foreign key here, because repositories left
-- this database (epic qits-3368).

create table pitch (
    id               uuid primary key,
    project_id       text not null references project (id) on delete cascade,
    -- The named agent that pitched it, e.g. ui-builder.
    agent_name       text not null,
    repository_id    text not null,
    route            text not null,
    screenshot       text not null,
    -- DATA, NO_DATA, PENDING or ERROR.
    kind             text not null,
    -- PHONE, TABLET or DESKTOP.
    viewport         text not null,
    -- LIGHT, DARK, or null for an app without colour schemes.
    color_scheme     text,
    manifest_version text not null,
    title            text not null,
    note             text,
    archived_at      timestamptz,
    -- The token subject that created it.
    created_by       text not null,
    created_at       timestamptz not null,
    updated_at       timestamptz not null,
    causation_id     uuid
);
create index idx_pitch_screenshot on pitch (project_id, repository_id, route, screenshot);

create table pitch_version (
    pitch_id     uuid not null references pitch (id) on delete cascade,
    -- From 1.
    number       integer not null,
    -- Agent-authored and unsanitised: at most qits.projects.pitch-max-bytes.
    html         text not null,
    html_bytes   integer not null,
    note         text,
    created_at   timestamptz not null,
    causation_id uuid,
    primary key (pitch_id, number)
);
