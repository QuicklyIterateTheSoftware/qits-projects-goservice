-- Work whose holder is gone (qits-5036): what the sweep has seen, so that it
-- knows since when, and the one issue of each project about it.
create table orphaned_work (
    entity_id     text primary key references entity (id) on delete cascade,
    project_id    text not null,
    -- The holder that is gone, as the item named it. Another holder starts anew.
    assignee      text not null,
    assignee_type text,
    assignee_id   uuid,
    -- When the sweep first saw that the holder is gone.
    gone_since    timestamptz not null,
    -- The item's status at the last sweep.
    status        text not null,
    -- The issue that names the item; null before one does.
    issue_id      text references entity (id) on delete set null,
    -- That issue is closed: the item is left as it is until its status changes.
    answered      boolean not null default false
);
create index ix_orphaned_work_project on orphaned_work (project_id);

-- The open issue of a project about its orphaned work. The key keeps it one.
create table orphaned_work_issue (
    project_id text primary key,
    issue_id   text not null references entity (id) on delete cascade,
    -- The number of items its description states.
    items      integer not null
);
