-- Who holds a work item, by id (qits-5034): a user (the qits-idp subject) or
-- an agent (its id at qits-workspaces). assignee stays as the name to show,
-- copied when the item is assigned. A row from before has a name alone.
alter table entity
    add column assignee_type text,
    add column assignee_id   uuid;

alter table entity
    add constraint ck_entity_assignee_type check (assignee_type in ('USER', 'AGENT')),
    add constraint ck_entity_assignee_pair check ((assignee_type is null) = (assignee_id is null)),
    add constraint ck_entity_assignee_name check (assignee_id is null or btrim(coalesce(assignee, '')) <> '');
