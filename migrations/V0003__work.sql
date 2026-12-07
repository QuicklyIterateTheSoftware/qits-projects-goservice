-- Work items (qits-3391): epics, tickets, features, tasks and issues, and
-- what hangs off them. The Java tables of qits_epics, with the same names,
-- ids, numbers, slugs and timestamps, so the one-time import at the cutover
-- (qits-3397) is near a copy.
--
-- What the import must change:
--   * auditentry is called audit_entry here; the columns are the same.
--   * entity_number_sequence is copied as it is. A project that has rows and
--     no counter row gets max(number) + 1 (as the Java V11 seeded it).
--   * entity.status is never null here (Java checks the same since its V24).
--   * entity.inspired_by has no foreign key until the idea table comes
--     (qits-3392); the import copies it as it is.
--   * entity_membership rows of kind CAMPAIGN are not copied: campaigns are
--     retired (Java V41/V42), and only STRUCTURAL edges are kept.
--   * Retired Java columns (depends_on_entity_id and the campaign columns)
--     are not copied.
-- Ideas and dossiers are qits-3392's tables.

create table entity (
    id                      text primary key,
    causation_id            uuid,
    -- No foreign key to project: Java keeps the rows of a deleted project.
    project_id              text not null,
    archetype               text not null
                            check (archetype in ('EPIC', 'TICKET', 'FEATURE', 'TASK', 'ISSUE')),
    -- Per project, never reused: <project slug>-<number> is the qualified id.
    number                  bigint not null,
    title                   text not null,
    -- Minted at create and never changed; unique within slug_scope.
    slug                    text not null,
    -- The project id for a root, the parent's id for a feature or a task.
    slug_scope              text not null,
    description             text,
    status                  text not null check (status in (
                                'REPORTED', 'REFINED', 'READY_FOR_DEV', 'IMPLEMENTING',
                                'IMPLEMENTED', 'VERIFYING', 'VERIFIED', 'DONE', 'DROPPED',
                                'OPEN', 'RESOLVED', 'OBSOLETE')),
    blocked                 boolean not null default false,
    dispatch_continues      boolean not null default true,
    pre_approved_by         text,
    blocked_by              text,
    blocked_reason          text,
    agent_waiting_since     timestamptz,
    agent_waiting_cause     text,
    agent_waiting_on        text,
    agent_activity_at       timestamptz,
    ticket_type             text check (ticket_type in ('BUG', 'IMPROVEMENT', 'MAINTENANCE')),
    impetus                 text,
    assignee                text,
    -- True when a person wrote the assignee (no dispatch while it stands).
    assignee_claimed        boolean not null default false,
    created_by              text,
    superseded_by_entity_id text references entity (id) on delete set null,
    outcome                 text check (outcome in (
                                'DUPLICATE', 'RESOLVED_ELSEWHERE', 'SUPERSEDED',
                                'OBSOLETE', 'INVALID', 'WONT_DO')),
    repository_id           text,
    implemented_at          timestamptz,
    implementing_at         timestamptz,
    -- An idea id (qits-3392 adds the idea table and its foreign key).
    inspired_by             text,
    related_to              text references entity (id) on delete set null,
    error_issue             text check (error_issue ~ '^[0-9a-f]{32}$'),
    priority                integer not null default 0,
    created_at              timestamptz not null,
    updated_at              timestamptz not null,
    constraint uq_entity_project_number unique (project_id, number),
    constraint uq_entity_slug_scope_slug unique (slug_scope, slug)
);
create index idx_entity_project_status on entity (project_id, status);
create index idx_entity_related_to on entity (related_to);
create index idx_entity_error_issue on entity (error_issue) where error_issue is not null;

-- The next number of each project. Bumped in a transaction of its own, so a
-- create that rolls back leaves a gap instead of reusing its number.
create table entity_number_sequence (
    project_id  text primary key,
    next_number bigint not null
);

-- An epic's or a ticket's acceptance criteria, in order.
create table entity_acceptance_criterion (
    entity_id text not null references entity (id) on delete cascade,
    position  integer not null,
    text      text not null check (length(btrim(text)) > 0),
    primary key (entity_id, position)
);

create table entity_tag (
    entity_id text not null references entity (id) on delete cascade,
    tag       text not null check (tag in ('RESERVED_FOR_HUMAN', 'CONDITION')),
    primary key (entity_id, tag)
);

-- entity_id waits until needed_entity_id reaches status.
create table work_need (
    entity_id        text not null references entity (id) on delete cascade,
    needed_entity_id text not null references entity (id) on delete cascade,
    status           text not null check (status in (
                         'REPORTED', 'REFINED', 'READY_FOR_DEV', 'IMPLEMENTING', 'IMPLEMENTED',
                         'VERIFYING', 'VERIFIED', 'DONE', 'DROPPED')),
    causation_id     uuid,
    created_at       timestamptz not null default now(),
    primary key (entity_id, needed_entity_id),
    check (entity_id <> needed_entity_id)
);
create index idx_work_need_needed on work_need (needed_entity_id);

-- The tree: one edge per child, its id the child's id.
create table entity_membership (
    id           text primary key,
    causation_id uuid,
    kind         text not null default 'STRUCTURAL' check (kind = 'STRUCTURAL'),
    parent_id    text not null references entity (id) on delete cascade,
    child_id     text not null unique references entity (id) on delete cascade,
    -- Dense and zero-based among the parent's children.
    position     integer not null,
    created_at   timestamptz not null,
    updated_at   timestamptz not null
);
create index idx_entity_membership_parent_position on entity_membership (parent_id, position);

create table entity_comment (
    id             text primary key,
    causation_id   uuid,
    entity_id      text not null references entity (id) on delete cascade,
    author         text,
    -- The work item of the agent that wrote it, when known.
    author_work_id text,
    body           text not null,
    created_at     timestamptz not null,
    updated_at     timestamptz not null
);
create index idx_entity_comment_entity on entity_comment (entity_id, created_at);

-- Append-only history. No foreign keys: it outlives the rows it is about.
create table audit_entry (
    id           text primary key,
    causation_id uuid,
    entity_type  text not null check (entity_type in (
                     'CAMPAIGN', 'EPIC', 'FEATURE', 'TASK', 'TICKET', 'ISSUE', 'COMMENT',
                     'DOSSIER_PAGE')),
    entity_id    text not null,
    -- The subtree root: the item itself for a root, the epic for a feature or task.
    epic_id      text not null,
    operation    text not null check (operation in ('CREATE', 'UPDATE', 'DELETE')),
    changed_by   text,
    changed_at   timestamptz not null,
    snapshot     text
);
create index idx_audit_entity on audit_entry (entity_type, entity_id);
create index idx_audit_epic_id on audit_entry (epic_id);
