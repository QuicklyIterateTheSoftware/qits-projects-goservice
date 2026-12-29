-- Work item file attachments (qits-5882): files attached to any work item
-- (EPIC, FEATURE, TASK, TICKET, ISSUE), kept until deleted or the work item is.
create table entity_attachment (
    id          text primary key,
    entity_id   text not null references entity (id) on delete cascade,
    filename    text not null,
    mime_type   text not null,
    size        integer not null,
    sha256      text not null,
    bytes       bytea not null,
    uploaded_by text,
    created_at  timestamptz not null default now()
);
create index idx_entity_attachment_entity on entity_attachment (entity_id, created_at, id);
