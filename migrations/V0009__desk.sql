-- The front desk, its named agents and its trigger windows (qits-3395). The
-- Java tables front_desk, legacy_placement, named_agent, desk_trigger_window
-- and desk_trigger_event of qits_projects, as its V37, V48, V49, V51, V57,
-- V60, V62, V63, V65, V76, V80, V82 and V84 left them, with the same names
-- and columns. Java's varchar(255) project keys are text here, as the
-- project id is.
--
-- What the import must change: nothing in the rows. It copies the five
-- tables as they are, front_desk, legacy_placement and named_agent after
-- project, desk_trigger_window before desk_trigger_event. The ids are uuids
-- and stay. Every token_value, delivery_token_value and session_token_value
-- is a live credential, and spec_json holds the desk token and the agent
-- configuration document with its MCP credentials: copy them as they are,
-- never print or log them.
--
-- One thing the import cannot copy: a lease at qits-system belongs to the
-- application whose bearer asked for it (ownerApp, qits-projects for the Java
-- desks). A copied lease_id is this service's only if it calls qits-system
-- as that application at the cutover; otherwise the import clears lease_id,
-- target_id, reported_* and the token_* of the desk token (revoking that
-- token through the Java client), and the first sweep leases each wanted
-- desk afresh. Work volumes are kept per owner application too, so the
-- volume desk-<project id> carries over only under the same one.

create table front_desk (
    project_id             text        primary key references project (id) on delete cascade,
    desired                text        not null default 'STOPPED' check (desired in ('RUNNING', 'STOPPED')),
    -- When somebody last asked for the desk; wanted while younger than the
    -- idle window.
    last_demand_at         timestamptz,
    -- Since when a wanted desk has waited for a slot.
    queued_at              timestamptz,
    -- When its current lease was asked for.
    placed_at              timestamptz,
    -- The desk token (idp kind agent-container): a lease's, minted right
    -- before the lease is asked for and revoked once it is over.
    token_id               text,
    token_value            text,
    token_subject          text,
    -- The spec the current lease runs, as canonical JSON, and its SHA-256.
    spec_json              jsonb,
    spec_hash              text,
    -- What qits-system last said of the lease.
    reported_state         text,
    reported_spec_hash     text,
    reported_at            timestamptz,
    -- Why the desk is not usable (FAILED).
    failure_detail         text,
    created_at             timestamptz not null default now(),
    -- The delivery token (idp kind desk-delivery), held while the project's
    -- delivery loop is on.
    delivery_token_id      text,
    delivery_token_value   text,
    delivery_token_subject text,
    -- The session token (idp kind desk-session) the desk's sessions run on.
    session_token_id       text,
    session_token_value    text,
    session_token_subject  text,
    -- A settings change asked for the desk to roll onto its new spec.
    roll_requested_at      timestamptz,
    -- The front desk session's agent session id, as the daemon reported it.
    session_id             text,
    -- The DESK lease at qits-system and the target it runs on.
    lease_id               uuid,
    target_id              uuid,
    -- The legacy runner volume every lease of the desk adopts.
    adopted_volume         text,
    -- Why a queued lease waits, as qits-system said.
    lease_detail           text
);
create index ix_front_desk_lease on front_desk (lease_id) where lease_id is not null;

-- A desk an old desk runner held, until its first lease runs (Java V62).
create table legacy_placement (
    project_id    text not null primary key references project (id) on delete cascade,
    old_runner_id uuid not null,
    engine_id     text,
    hostname      text,
    runner_name   text
);

-- A named agent: a further kept session in the desk's container (Java V76).
-- The desk itself has no row.
create table named_agent (
    project_id     text        not null references project (id) on delete cascade,
    name           varchar(32) not null,
    surface        text        not null,
    session_id     text,
    -- The agent's own token (idp kind named-agent).
    token_id       text,
    token_value    text,
    token_subject  text,
    last_demand_at timestamptz,
    -- A prompt held until the agent's session is up.
    pending_prompt text,
    created_at     timestamptz not null default now(),
    constraint pk_named_agent primary key (project_id, name)
);

-- A window of desk triggers: what happened in a project, collected and then
-- sent to its desk as one message (Java V57, V82, V84).
create table desk_trigger_window (
    id                uuid        primary key,
    project_id        text        not null references project (id) on delete cascade,
    opened_at         timestamptz not null,
    closes_at         timestamptz not null,
    state             text        not null,
    message           text,
    closed_at         timestamptz,
    attempts          int         not null default 0,
    last_attempt_at   timestamptz,
    last_status       int,
    last_detail       text,
    accepted_at       timestamptz,
    command_id        text,
    queue_position    int,
    sent_at           timestamptz,
    nudged_at         timestamptz,
    confirmed_at      timestamptz,
    issue             text,
    issue_resolved_at timestamptz,
    queue_seen_at     timestamptz
);
create unique index desk_trigger_window_one_open on desk_trigger_window (project_id) where state = 'OPEN';
create index desk_trigger_window_project_opened on desk_trigger_window (project_id, opened_at desc);

-- One line of a window (Java V57, V63, V65, V80).
create table desk_trigger_event (
    id             uuid        primary key,
    window_id      uuid        not null references desk_trigger_window (id) on delete cascade,
    source         text        not null,
    item_ref       text        not null,
    item_id        text,
    label          text,
    cause          text,
    event_id       uuid        not null,
    occurred_at    timestamptz not null,
    admitted_at    timestamptz not null,
    comment_id     text,
    dropped_at     timestamptz,
    dropped_reason text
);
create unique index desk_trigger_event_one_line
    on desk_trigger_event (window_id, source, item_ref, label, coalesce(comment_id, ''));
create unique index desk_trigger_event_once on desk_trigger_event (source, event_id, item_ref);
create unique index desk_trigger_event_one_per_agent on desk_trigger_event (source, item_id)
    where source = 'capacity-opened';
