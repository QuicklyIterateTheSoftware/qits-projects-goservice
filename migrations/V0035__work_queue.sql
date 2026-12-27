-- The queue: the platform keeps a number of work items in work with its workers (qits-5422).
--
-- Who has held an item, one row for each time an agent did. until is null while it does. given_back: it
-- left the open item to nobody, or somebody took it off for nobody, or the agent was ended. A worker gets
-- only so many items in its life, and an item that comes back again and again is held up; both are counted
-- here. told_at: the desk was told of that. The version before writes none of this: a pass brings the
-- rows of the workers' items in line with the items.
-- The foreign key locks entity: rather fail and be tried again than hold up its writers.
set local lock_timeout = '3s';
create table item_hold (
    id         bigint generated always as identity primary key,
    entity_id  text        not null references entity (id) on delete cascade,
    agent_id   uuid        not null,
    since      timestamptz not null,
    until      timestamptz,
    given_back boolean     not null default false,
    told_at    timestamptz
);
create unique index ux_item_hold_present on item_hold (entity_id) where until is null;
create index ix_item_hold_entity on item_hold (entity_id, until);
create index ix_item_hold_agent on item_hold (agent_id);

-- The queue's one row. pass is the number of the pass that may write now: one that finds a higher number
-- lost its turn. settings are the workers of the platform's project.yml, null for none. request_key names
-- the new worker that was asked for, so that a lost answer makes no second one. refused_* is why
-- qits-workspaces made none for want of room, and the capacity it had then. report is what the last pass
-- did or would do.
create table work_queue (
    id           boolean primary key default true check (id),
    pass         bigint not null default 0,
    settings     jsonb,
    request_key  text,
    refused_why  text,
    refused_at   timestamptz,
    refused_room text,
    report       jsonb
);
insert into work_queue default values;
