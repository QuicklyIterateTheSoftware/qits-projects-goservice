-- Ideas (qits-3392). The Java table `idea` of qits_epics (its V33 and V35),
-- with the same columns, so the one-time import at the cutover (qits-3397)
-- copies rows across as they are: ids, titles, the stored status, the
-- archive, the priority and both timestamps.
--
-- What the import must change: nothing in the rows. It copies the ideas
-- before the work items, or adds fk_entity_inspired_by after both, because
-- entity.inspired_by now names an idea.

create table idea (
    id             text primary key,
    causation_id   uuid,
    -- No foreign key to project: Java keeps no cross-database key either.
    project_id     text not null,
    -- One line, at most one '.', fewer than 20 whitespace characters.
    title          text not null,
    -- At most three paragraphs and 600 characters.
    description    text,
    -- One layer deep: the service refuses a target that is itself enabled,
    -- and an idea that enables others being given one.
    enabled_by     text references idea (id) on delete set null,
    -- Derived from the work naming the idea, and stored: PLANNED, QUEUED or
    -- DONE. DROPPED work is not counted.
    status         text not null check (status in ('PLANNED', 'QUEUED', 'DONE')),
    archived       boolean not null default false,
    archive_reason text,
    archived_at    timestamptz,
    -- Higher sorts first, null after every number; only an idea neither
    -- archived nor DONE holds one.
    priority       integer,
    created_at     timestamptz not null,
    updated_at     timestamptz not null,
    constraint ck_idea_enabled_by_not_self check (enabled_by is null or enabled_by <> id)
);
create index idx_idea_project_status on idea (project_id, status);
create index idx_idea_enabled_by on idea (enabled_by);

-- The work an idea inspired.
alter table entity
    add constraint fk_entity_inspired_by foreign key (inspired_by) references idea (id) on delete set null;
create index idx_entity_inspired_by on entity (inspired_by);
