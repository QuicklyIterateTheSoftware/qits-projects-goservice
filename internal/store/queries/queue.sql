-- The queue (qits-5422).

-- name: TryWorkQueue :one
-- One replica makes a pass at a time; the lock ends with the transaction.
select pg_try_advisory_xact_lock(hashtextextended('work-queue', 0));

-- name: BeginQueuePass :one
-- Takes the next pass: every one before it writes no more.
update work_queue set pass = pass + 1 returning *;

-- name: GetWorkQueue :one
select * from work_queue;

-- name: LockQueuePass :one
-- The present pass, which stays that until the transaction ends.
select pass from work_queue for update;

-- name: SetQueueSettings :execrows
update work_queue set settings = @settings where settings is distinct from @settings;

-- name: SetQueueRequestKey :exec
update work_queue set request_key = $1;

-- name: SetQueueRefusal :exec
update work_queue set refused_why = $1, refused_at = $2, refused_room = $3;

-- name: SetQueueReport :exec
update work_queue set report = $1;

-- name: ListQueueEntities :many
-- The open epics and tickets of every project that nobody or an agent holds, as
-- the rows of ListProjectEntityRows, without any description.
select id, causation_id, project_id, archetype, number, title, slug, slug_scope, ''::text as description,
    status, blocked, dispatch_continues, pre_approved_by, blocked_by, blocked_reason, agent_waiting_since,
    agent_waiting_cause, agent_waiting_on, agent_activity_at, ticket_type, impetus, assignee, assignee_claimed,
    created_by, superseded_by_entity_id, outcome, repository_id, implemented_at, implementing_at, inspired_by,
    related_to, error_issue, priority, created_at, updated_at, assignee_type, assignee_id, returned_at, release_due_at,
    created_by_agent_id, created_by_work_id
from entity
where archetype in ('EPIC', 'TICKET') and status not in ('VERIFIED', 'DONE', 'DROPPED')
    and (btrim(coalesce(assignee, '')) = '' or assignee_type = 'AGENT')
    and exists (select 1 from project p where p.id = entity.project_id);

-- name: CountOpenHeld :one
-- How many open epics and tickets the agents hold.
select count(*) from entity e join project p on p.id = e.project_id
where e.archetype in ('EPIC', 'TICKET') and e.status not in ('VERIFIED', 'DONE', 'DROPPED')
    and e.assignee_type = 'AGENT' and e.assignee_id = any(@agent_ids::uuid[]);

-- name: ListRoomEntities :many
-- The items that have a refinement room.
select entity_id from refinement;

-- name: EndHold :exec
-- Whoever held the item but agent_id (null for nobody) holds it no more.
update item_hold set until = @at, given_back = @given_back
where entity_id = @entity_id and until is null and agent_id is distinct from sqlc.narg('agent_id')::uuid;

-- name: BeginHold :exec
insert into item_hold (entity_id, agent_id, since) values ($1, $2, $3)
on conflict (entity_id) where until is null do nothing;

-- name: EndStaleHolds :exec
-- Ends the holds that a writer without them left behind.
update item_hold h set until = @at, given_back = e.assignee_id is null and e.returned_at is not null
from entity e
where e.id = h.entity_id and h.until is null and (e.assignee_type is distinct from 'AGENT' or e.assignee_id is distinct from h.agent_id);

-- name: BeginMissingHolds :exec
-- Begins the holds of the agents' items that such a writer did not begin.
insert into item_hold (entity_id, agent_id, since)
select e.id, e.assignee_id, @at::timestamptz from entity e
where e.assignee_type = 'AGENT' and e.assignee_id = any(@agent_ids::uuid[])
    and not exists (select 1 from item_hold h where h.entity_id = e.id and h.until is null)
on conflict (entity_id) where until is null do nothing;

-- name: CountItemsHad :many
-- How many items each agent ever got and did not give back.
select agent_id, count(distinct entity_id) as items from item_hold
where agent_id = any(@agent_ids::uuid[]) and not given_back group by agent_id;

-- name: ListGivenBack :many
-- The holds of the items that ended with giving them back, newest first.
select * from item_hold where entity_id = any(@entity_ids::text[]) and given_back order by until desc, id desc;

-- name: TellGivenBack :execrows
update item_hold set told_at = @at where id = @id and told_at is null;
