-- The front desk, its named agents and its trigger windows (qits-3395).

-- name: GetFrontDesk :one
select * from front_desk where project_id = $1;

-- name: LockFrontDesk :one
-- The desk row, locked for the rest of the transaction.
select * from front_desk where project_id = $1 for update;

-- name: LockFrontDeskByLease :one
-- The desk that names the lease, locked: a lease's state finds its desk by
-- the lease id, never by the owner ref.
select * from front_desk where lease_id = $1 for update;

-- name: InsertFrontDesk :execrows
-- A new desk, STOPPED; nothing when the project has one (two creates
-- racing).
insert into front_desk (project_id, created_at) values ($1, $2)
on conflict (project_id) do nothing;

-- name: SaveFrontDesk :exec
-- Writes back every column a desk's verbs change, read under LockFrontDesk
-- or LockFrontDeskByLease.
update front_desk set
    desired = $2, last_demand_at = $3, queued_at = $4, placed_at = $5,
    token_id = $6, token_value = $7, token_subject = $8,
    spec_json = $9, spec_hash = $10,
    reported_state = $11, reported_spec_hash = $12, reported_at = $13,
    failure_detail = $14, roll_requested_at = $15,
    lease_id = $16, target_id = $17, adopted_volume = $18, lease_detail = $19
where project_id = $1;

-- name: DeleteFrontDesk :one
delete from front_desk where project_id = $1 returning *;

-- name: ListFrontDesks :many
select * from front_desk order by project_id;

-- name: ListFrontDesksWithLease :many
select * from front_desk where lease_id is not null order by project_id;

-- name: SetFrontDeskDemand :exec
-- Stamps (a time) or clears (null) when the desk was last asked for.
update front_desk set last_demand_at = $2 where project_id = $1;

-- name: StampFrontDeskEvidence :exec
-- Daemon frames count as use, on a wanted desk only. A frame a daemon sends
-- again after a reconnect tells of an older use: it never moves the stamp back.
update front_desk set last_demand_at = greatest(last_demand_at, sqlc.arg(used_at)::timestamptz)
where project_id = $1 and desired = 'RUNNING';

-- name: StoreFrontDeskSessionToken :execrows
update front_desk set session_token_id = $2, session_token_value = $3, session_token_subject = $4
where project_id = $1 and session_token_id is null;

-- name: StoreFrontDeskDeliveryToken :execrows
update front_desk set delivery_token_id = $2, delivery_token_value = $3, delivery_token_subject = $4
where project_id = $1 and delivery_token_id is null;

-- name: ClearFrontDeskDeliveryToken :execrows
update front_desk set delivery_token_id = null, delivery_token_value = null, delivery_token_subject = null
where project_id = $1 and delivery_token_id = $2;

-- name: SetFrontDeskFailure :exec
update front_desk set failure_detail = $2 where project_id = $1;

-- name: ClearFrontDeskLeaseFailure :exec
-- Clears a failure a lease left; one this service decided (an unconfigured
-- edge, a token that could not be minted) stays for its own check.
update front_desk set failure_detail = null
where project_id = $1 and failure_detail is not null
  and failure_detail not like 'EDGE_PLANE_UNCONFIGURED%' and failure_detail not like 'TOKEN_UNAVAILABLE%';

-- name: ClearFrontDeskFailure :exec
-- Clears a failure that starts with the prefix.
update front_desk set failure_detail = null
where project_id = $1 and failure_detail like sqlc.arg(prefix)::text || '%';

-- name: SetFrontDeskSessionID :exec
update front_desk set session_id = $2
where project_id = $1 and (session_id is null or session_id <> $2);

-- name: ListFrontDeskTokenIDs :many
-- Every token a desk holds: the desk, delivery and session tokens.
select token_id::text from front_desk where token_id is not null
union all select delivery_token_id::text from front_desk where delivery_token_id is not null
union all select session_token_id::text from front_desk where session_token_id is not null;

-- name: GetLegacyPlacement :one
select * from legacy_placement where project_id = $1;

-- name: DeleteLegacyPlacement :execrows
delete from legacy_placement where project_id = $1;

-- name: InsertLegacyPlacement :exec
insert into legacy_placement (project_id, old_runner_id, engine_id, hostname, runner_name)
values ($1, $2, $3, $4, $5);

-- name: ListNamedAgents :many
select * from named_agent where project_id = $1 order by name;

-- name: GetNamedAgent :one
select * from named_agent where project_id = $1 and name = $2;

-- name: FindNamedAgentBySubject :one
select * from named_agent where project_id = $1 and token_subject = $2 limit 1;

-- name: InsertNamedAgent :execrows
insert into named_agent (project_id, name, surface, created_at) values ($1, $2, $3, $4)
on conflict (project_id, name) do nothing;

-- name: StoreNamedAgentToken :execrows
update named_agent set token_id = $3, token_value = $4, token_subject = $5
where project_id = $1 and name = $2 and token_id is null;

-- name: SetNamedAgentDemand :exec
update named_agent set last_demand_at = $3 where project_id = $1 and name = $2;

-- name: StampNamedAgentEvidence :exec
-- An agent's activity counts as use, only inside its idle window. It never
-- moves the stamp back.
update named_agent set last_demand_at = greatest(last_demand_at, sqlc.arg(used_at)::timestamptz)
where project_id = $1 and name = $2 and last_demand_at > sqlc.arg(floor)::timestamptz;

-- name: HoldNamedAgentPrompt :execrows
update named_agent set pending_prompt = $3
where project_id = $1 and name = $2 and pending_prompt is null;

-- name: ClearNamedAgentPrompt :exec
update named_agent set pending_prompt = null
where project_id = $1 and name = $2 and pending_prompt = $3;

-- name: LockNamedAgentPrompt :exec
-- One delivery of an agent's held prompt at a time, in every process, until
-- the transaction ends. An advisory lock, not the row's: the demand and the
-- session are written while the daemon answers. Postgres frees it when the
-- process dies; the timeout, longer than any call into a daemon, frees it
-- when the connection only fell silent.
select set_config('idle_in_transaction_session_timeout', '30s', true),
    pg_advisory_xact_lock(hashtextextended('named-agent-prompt/' || sqlc.arg(project_id)::text || '/' || sqlc.arg(name)::text, 0));

-- name: ListProjectsWithPendingPrompts :many
select distinct project_id from named_agent where pending_prompt is not null order by project_id;

-- name: SetNamedAgentSessionID :exec
update named_agent set session_id = $3
where project_id = $1 and name = $2 and (session_id is null or session_id <> $3);

-- name: DeleteNamedAgents :many
delete from named_agent where project_id = $1 returning *;

-- name: ListNamedAgentTokenIDs :many
select token_id::text from named_agent where token_id is not null;

-- name: ListDeskTriggerWindows :many
-- A project's windows, newest first. No query names closes_at, which the next
-- release drops (qits-5128); so the columns of a window are listed.
select id, project_id, opened_at, state, message, closed_at, attempts, last_attempt_at, last_status,
    last_detail, accepted_at, command_id, queue_position, sent_at, nudged_at, confirmed_at, issue, issue_resolved_at,
    queue_seen_at
from desk_trigger_window where project_id = $1 order by opened_at desc, id desc limit $2;

-- name: ListDeskTriggerEvents :many
-- The lines of the windows, by when they were admitted.
select * from desk_trigger_event where window_id = any(sqlc.arg(window_ids)::uuid[]) order by admitted_at, item_ref;

-- name: InsertDeskTriggerWindow :exec
insert into desk_trigger_window (id, project_id, opened_at, state, message, closed_at, attempts,
    last_attempt_at, last_status, last_detail, accepted_at, command_id, queue_position)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13);

-- name: InsertDeskTriggerEvent :exec
insert into desk_trigger_event (id, window_id, source, item_ref, item_id, label, cause, event_id, occurred_at,
    admitted_at, comment_id)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11);

-- name: SetRefinementSession :exec
-- A room's session as the desk daemon last reported it.
update refinement set session_state = $2, session_detail = $3, session_command_id = $4, session_id = $5
where id = $1;

-- name: SetFrontDeskOnWorkspaces :exec
update front_desk set on_workspaces = @on_workspaces where project_id = @project_id;
