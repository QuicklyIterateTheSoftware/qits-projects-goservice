-- The front desk, its named agents and its trigger windows (qits-3395).

-- name: GetFrontDesk :one
select project_id, desired, last_demand_at, created_at, session_id, on_workspaces,
    session_since, end_session_id, end_session_asked_at, end_session_asked_by, conversation_counted_from,
    next_harness, end_session_forced_at, session_brief_hash, wrap_up_session_id, wrap_up_sent_at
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
delete from front_desk where project_id = $1 returning on_workspaces;

-- name: SetFrontDeskDemand :exec
-- Stamps (a time) or clears (null) when the desk was last asked for.
update front_desk set last_demand_at = $2 where project_id = $1;

-- name: SetFrontDeskSessionID :execrows
-- The desk's conversation, first seen now; nothing when that is what it was. What was asked of the one
-- before is done with it. A forced request that names none stays: it is about this one too, until
-- qits-workspaces says that it is done (SettleForcedConversation).
update front_desk set session_id = @session_id, session_since = @at,
    session_brief_hash = nullif(@brief_hash::text, ''),
    wrap_up_session_id = null, wrap_up_sent_at = null,
    end_session_asked_at = case when end_session_id is null then end_session_asked_at end,
    end_session_asked_by = case when end_session_id is null then end_session_asked_by end,
    end_session_id = null, conversation_counted_from = null
where project_id = @project_id and (session_id is null or session_id <> @session_id);

-- name: InitFrontDeskBriefHash :exec
-- Seeds session_brief_hash for an existing conversation without triggering a reset.
update front_desk set session_brief_hash = @brief_hash
where project_id = @project_id and session_id = @session_id and session_brief_hash is null;

-- name: ClaimBriefWrapUp :execrows
-- Atomically claims sending a brief-change wrap-up prompt for the current session; nothing when
-- already claimed or when a new conversation is already asked for.
update front_desk set wrap_up_session_id = @session_id, wrap_up_sent_at = @at
where project_id = @project_id and session_id = @session_id and session_id <> ''
    and wrap_up_session_id is distinct from @session_id
    and end_session_id is distinct from session_id
    and (end_session_asked_at is null or end_session_id is not null);

-- name: ClearBriefWrapUp :exec
-- Rolls back a wrap-up claim when sending the wrap-up prompt failed so the next pass retries.
update front_desk set wrap_up_session_id = null, wrap_up_sent_at = null
where project_id = @project_id and wrap_up_session_id = @session_id and wrap_up_sent_at = @at;

-- name: AskBriefChangeConversation :execrows
-- Requests a non-forced new conversation after a brief-change wrap-up turn finishes (or times out).
-- Leaves wrap_up_* set until the new session starts or is cancelled so conversation status shows why.
update front_desk set end_session_id = session_id, end_session_asked_at = @at, end_session_asked_by = null
where project_id = @project_id and session_id = @session_id and session_id <> ''
    and wrap_up_session_id = @session_id
    and end_session_id is distinct from session_id
    and (end_session_asked_at is null or end_session_id is not null);

-- name: AskNewConversation :execrows
-- Somebody wants the desk's conversation replaced; nothing when that is asked for, or when it has none.
update front_desk set end_session_id = session_id, end_session_asked_at = @at, end_session_asked_by = @asked_by
where project_id = @project_id and session_id <> '' and end_session_id is distinct from session_id
    and (end_session_asked_at is null or end_session_id is not null);

-- name: ForceNewConversation :execrows
-- Somebody wants a new conversation at once, whatever the desk has now, and whatever is asked for already.
-- qits-workspaces does each time once, so this one is later than the one before.
update front_desk set end_session_id = null, end_session_asked_by = @asked_by,
    wrap_up_session_id = null, wrap_up_sent_at = null,
    end_session_asked_at = greatest(sqlc.arg(at)::timestamptz, end_session_forced_at + interval '1 microsecond'),
    end_session_forced_at = greatest(sqlc.arg(at)::timestamptz, end_session_forced_at + interval '1 microsecond')
where project_id = @project_id;

-- name: SettleForcedConversation :execrows
-- qits-workspaces has done the forced request of that time. While the desk's new conversation has no name, the
-- request stays and names the one that ended; else it is over.
update front_desk set
    end_session_id = case when @named::boolean then null else nullif(session_id, '') end,
    end_session_asked_at = case when not @named::boolean and session_id <> '' then end_session_asked_at end,
    end_session_asked_by = case when not @named::boolean and session_id <> '' then end_session_asked_by end
where project_id = @project_id and end_session_id is null and end_session_asked_at = sqlc.arg(asked_at)::timestamptz;

-- name: AskDueConversation :execrows
-- The same as AskNewConversation by the schedule: the project has one, and the conversation is older than it
-- says or of an unknown age. One statement, so that of two replicas one asks.
update front_desk d set end_session_id = d.session_id, end_session_asked_at = @at, end_session_asked_by = null
from project p
where p.id = d.project_id and d.project_id = @project_id and d.session_id <> ''
    and d.end_session_id is distinct from d.session_id
    and (d.end_session_asked_at is null or d.end_session_id is not null)
    and coalesce(greatest(d.session_since, d.conversation_counted_from), '-infinity')
        <= sqlc.arg(at)::timestamptz - make_interval(secs => p.new_conversation_seconds);

-- name: WithdrawNewConversation :execrows
-- The conversation stays, and the time to the next one counts from now; nothing when none was asked for.
update front_desk set end_session_id = null, end_session_asked_at = null, end_session_asked_by = null,
    wrap_up_session_id = null, wrap_up_sent_at = null,
    session_brief_hash = coalesce(nullif(@brief_hash::text, ''), session_brief_hash),
    conversation_counted_from = @at
where project_id = @project_id and end_session_asked_at is not null
    and (end_session_id is null or end_session_id = session_id);

-- name: SetFrontDeskNextHarness :execrows
-- The harness of the desk's next new conversation; nothing when that is what it was.
update front_desk set next_harness = @harness::text
where project_id = @project_id and next_harness is distinct from @harness::text;

-- name: ListFrontDeskHarnessConfigs :many
-- Optional per-harness model and effort overrides for the front desk (qits-5888).
select harness, model, effort
from front_desk_harness_config
where project_id = @project_id
order by harness;

-- name: UpsertFrontDeskHarnessConfig :exec
-- Sets or clears (via null or blank) model and/or effort for one harness of the front desk.
-- Omitted fields (@set_model = false / @set_effort = false) keep their existing values.
insert into front_desk_harness_config (project_id, harness, model, effort)
values (
    @project_id,
    @harness,
    case when @set_model::boolean then nullif(btrim(coalesce(sqlc.narg(model)::text, '')), '') end,
    case when @set_effort::boolean then nullif(btrim(coalesce(sqlc.narg(effort)::text, '')), '') end
)
on conflict (project_id, harness) do update set
    model = case when @set_model::boolean then nullif(btrim(coalesce(sqlc.narg(model)::text, '')), '') else front_desk_harness_config.model end,
    effort = case when @set_effort::boolean then nullif(btrim(coalesce(sqlc.narg(effort)::text, '')), '') else front_desk_harness_config.effort end;

-- name: ListNamedAgents :many
select name, surface, session_id, last_demand_at, harness from named_agent where project_id = $1 order by name;

-- name: SetNamedAgentHarness :execrows
-- Persist the chosen harness for a named agent (e.g. refiner); nothing when that is what it was.
update named_agent set harness = @harness::text
where project_id = @project_id and name = @name and harness is distinct from @harness::text;

-- name: InsertNamedAgent :execrows
insert into named_agent (project_id, name, surface, created_at) values ($1, $2, $3, $4)
on conflict (project_id, name) do nothing;

-- name: SetNamedAgentDemand :exec
update named_agent set last_demand_at = $3 where project_id = $1 and name = $2;

-- name: SetNamedAgentSessionID :exec
update named_agent set session_id = $3
where project_id = $1 and name = $2 and (session_id is null or session_id <> $3);

-- name: DeleteNamedAgents :execrows
delete from named_agent where project_id = $1;

-- name: ListLeftDesks :many
-- The projects other than the platform's own that still have a desk, a named agent or an agent of
-- qits-workspaces: each project had its own until qits-5404.
select p.id, p.slug, coalesce(d.on_workspaces, false)::bool as on_workspaces, d.session_id
from project p left join front_desk d on d.project_id = p.id
where p.id <> @home and (d.project_id is not null
    or exists (select 1 from named_agent n where n.project_id = p.id)
    or exists (select 1 from runner_agent a where a.project_id = p.id))
order by p.slug, p.id;

-- name: ListDeskTriggerWindows :many
-- A project's windows, newest first.
select id, project_id, opened_at, state, message, closed_at, attempts, last_attempt_at, last_status,
    last_detail, accepted_at, command_id, queue_position, sent_at, nudged_at, confirmed_at, issue, issue_resolved_at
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
