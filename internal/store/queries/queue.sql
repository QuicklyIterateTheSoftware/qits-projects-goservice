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

-- name: ListQueuePast :many
-- What the history says of the items: whether an agent held each one last, and
-- when its author last wrote it. A holder without a type is an old name.
select e.id,
    coalesce((select x.type from (
        select a.changed_at, a.id, case when a.snapshot like '{%' then a.snapshot::json ->> 'assignee' end as holder,
            case when a.snapshot like '{%' then a.snapshot::json ->> 'assigneeType' end as type
        from audit_entry a where a.entity_type = e.archetype and a.entity_id = e.id) x
        where x.holder is not null order by x.changed_at desc, x.id desc limit 1), '') = 'AGENT' as of_agent,
    greatest(e.created_at, (select max(a.changed_at) from audit_entry a
        where a.entity_type = e.archetype and a.entity_id = e.id and a.changed_by = e.created_by))::timestamptz as written_at
from entity e where e.id = any(@entity_ids::text[]);

-- name: ListNeedsAtReturn :many
-- The needs of the items that are items, with their status now and when the item
-- was last given back; '' for one that was filed later.
select n.entity_id, e.archetype, n.status as wanted, e.status as present, (case when e.created_at > h.at then '' else coalesce(
    (select a.snapshot::json ->> 'status' from audit_entry a
        where a.entity_type = e.archetype and a.entity_id = e.id and a.changed_at <= h.at and a.snapshot like '{%'
        order by a.changed_at desc, a.id desc limit 1), e.status) end)::text as at_return
from (select entity_id, max(until)::timestamptz as at from item_hold
        where given_back and entity_id = any(@entity_ids::text[]) group by entity_id) h
    join work_need n on n.entity_id = h.entity_id
    join entity e on e.id = n.needed_entity_id;

-- name: ListOutsideNeedsMetSinceReturn :many
-- Which of the items had a need that is no item met or made impossible since they were last given back.
select distinct n.entity_id from work_need_outside n
where n.entity_id = any(@entity_ids::text[]) and n.state in ('MET', 'IMPOSSIBLE')
    and n.changed_at > (select max(h.until) from item_hold h where h.entity_id = n.entity_id and h.given_back);

-- name: LastWordOfAgent :one
-- When the agent last wrote on or changed an item it holds, or got one. The name
-- of its token has the first 18 characters of its id.
select greatest(max(h.since),
    max((select max(c.created_at) from entity_comment c where c.entity_id = h.entity_id and lower(c.author) = h.agent_id::text)),
    max((select max(a.changed_at) from audit_entry a where a.entity_type = e.archetype and a.entity_id = e.id
        and strpos(a.changed_by, left(h.agent_id::text, 18)) > 0)),
    'epoch'::timestamptz)::timestamptz as at
from item_hold h join entity e on e.id = h.entity_id
where h.agent_id = @agent_id and h.until is null;

-- name: GetQueueSetting :one
-- The present settings; no row while nobody has set any.
select * from work_queue_setting order by id desc limit 1;

-- name: AddQueueSetting :exec
insert into work_queue_setting (mode, per_worker, new_worker_at, workers_per_workspace, changed_by, changed_by_name, changed_at, harnesses, max_worker_workspaces)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: AddWorkerByHand :one
insert into worker_by_hand (agent_id, action, by, by_name, reason, at) values ($1, $2, $3, $4, $5, $6) returning id;

-- name: DeleteWorkerByHand :exec
delete from worker_by_hand where id = $1;

-- name: ListWorkersByHand :many
-- What was done by hand with the workers, the oldest first.
select * from worker_by_hand where agent_id = any(@agent_ids::uuid[]) order by id;

-- name: ListOpenHeld :many
-- The open epics and tickets the agents hold, with their projects' slugs.
select e.assignee_id, p.slug as project_slug, e.number, e.archetype, e.title, e.status, e.priority, e.assignee
from entity e join project p on p.id = e.project_id
where e.archetype in ('EPIC', 'TICKET') and e.status not in ('VERIFIED', 'DONE', 'DROPPED')
    and e.assignee_type = 'AGENT' and e.assignee_id = any(@agent_ids::uuid[])
order by p.slug, e.number;

-- name: CountOpenByHolder :many
-- How many open epics and tickets each holder (user or agent with an id) has, across all projects.
select e.assignee_type, e.assignee_id, count(*)::int as open_items
from entity e
where e.archetype in ('EPIC', 'TICKET')
  and e.status not in ('VERIFIED', 'DONE', 'DROPPED')
  and e.assignee_type is not null
  and e.assignee_id is not null
  and (e.assignee_type = 'USER' or lower(btrim(coalesce(e.assignee, ''))) <> 'refiner')
group by e.assignee_type, e.assignee_id
order by e.assignee_type, e.assignee_id;

-- Worker harness transitions (qits-5988).

-- name: CreateWorkerTransition :one
insert into worker_transition (source_worker_id, source_harness, target_harness, status, requested_by, requested_by_name, reason, request_key, created_at, updated_at)
values ($1, $2, $3, 'ENDING', $4, $5, $6, $7, $8, $8)
returning *;

-- name: DeleteWorkerTransition :exec
delete from worker_transition where id = $1;

-- name: GetActiveWorkerTransition :one
select * from worker_transition where source_worker_id = $1 and status in ('ENDING', 'SPAWNING');

-- name: LockActiveWorkerTransition :one
select * from worker_transition where source_worker_id = $1 and status in ('ENDING', 'SPAWNING') for update;

-- name: ListActiveWorkerTransitions :many
select * from worker_transition where status in ('ENDING', 'SPAWNING') order by id;

-- name: ListActiveWorkerTransitionsBySource :many
select * from worker_transition where source_worker_id = any(@source_worker_ids::uuid[]) and status in ('ENDING', 'SPAWNING') order by id;

-- name: BeginSpawningWorkerTransition :one
update worker_transition set status = 'SPAWNING', captured_item_ids = @captured_item_ids::text[], updated_at = @updated_at
where id = @id and status = 'ENDING'
returning *;

-- name: CompleteWorkerTransition :exec
update worker_transition set status = 'COMPLETED', replacement_worker_id = $2, replacement_worker_name = $3, updated_at = $4, completed_at = $4
where id = $1;

-- name: FailWorkerTransition :exec
update worker_transition set status = 'FAILED', failure_reason = $2, updated_at = $3, completed_at = $3
where id = $1;
