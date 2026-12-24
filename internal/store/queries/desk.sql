-- The front desk, its named agents and its trigger windows (qits-3395).

-- name: GetFrontDesk :one
-- No query names what the leased desks left (README, qits-4856), so the next
-- release can drop those columns while this one still runs.
select project_id, desired, last_demand_at, created_at, session_id, on_workspaces, token_id, token_subject,
    delivery_token_id, delivery_token_subject, session_token_id, session_token_subject
from front_desk where project_id = $1;

-- name: InsertFrontDesk :execrows
-- A new desk, STOPPED; nothing when the project has one (two creates
-- racing).
insert into front_desk (project_id, created_at) values ($1, $2)
on conflict (project_id) do nothing;

-- name: SetFrontDeskDesired :execrows
-- Whether the desk is wanted; nothing when that is what it was.
update front_desk set desired = $2 where project_id = $1 and desired <> $2;

-- name: DeleteFrontDesk :one
delete from front_desk where project_id = $1 returning on_workspaces, token_id, delivery_token_id, session_token_id;

-- name: SetFrontDeskDemand :exec
-- Stamps (a time) or clears (null) when the desk was last asked for.
update front_desk set last_demand_at = $2 where project_id = $1;

-- name: SetFrontDeskSessionID :exec
update front_desk set session_id = $2
where project_id = $1 and (session_id is null or session_id <> $2);

-- name: ListFrontDeskTokenIDs :many
-- Every token a desk holds: the desk, delivery and session tokens.
select token_id::text from front_desk where token_id is not null
union all select delivery_token_id::text from front_desk where delivery_token_id is not null
union all select session_token_id::text from front_desk where session_token_id is not null;

-- name: ListNamedAgents :many
select name, surface, session_id, last_demand_at from named_agent where project_id = $1 order by name;

-- name: FindNamedAgentBySubject :one
select name from named_agent where project_id = $1 and token_subject = $2 limit 1;

-- name: InsertNamedAgent :execrows
insert into named_agent (project_id, name, surface, created_at) values ($1, $2, $3, $4)
on conflict (project_id, name) do nothing;

-- name: SetNamedAgentDemand :exec
update named_agent set last_demand_at = $3 where project_id = $1 and name = $2;

-- name: SetNamedAgentSessionID :exec
update named_agent set session_id = $3
where project_id = $1 and name = $2 and (session_id is null or session_id <> $3);

-- name: DeleteNamedAgents :many
delete from named_agent where project_id = $1 returning token_id;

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
-- A room's session as qits-workspaces last reported it.
update refinement set session_state = $2, session_detail = $3, session_command_id = $4, session_id = $5
where id = $1;

-- name: SetFrontDeskOnWorkspaces :exec
update front_desk set on_workspaces = @on_workspaces where project_id = @project_id;
