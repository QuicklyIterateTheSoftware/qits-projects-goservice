-- The desk trigger windows' writes and the sweep's reads (Java
-- desktriggers/DeskTriggerWindows and DeskTriggerSweep).

-- name: LockOpenDeskTriggerWindow :one
-- The project's OPEN window, locked for the rest of the transaction.
select id from desk_trigger_window where project_id = $1 and state = 'OPEN' for update;

-- name: OpenDeskTriggerWindow :execrows
-- Opens the project's window; nothing when one is open already.
insert into desk_trigger_window (id, project_id, opened_at, state, attempts)
values (sqlc.arg(id), sqlc.arg(project_id), sqlc.arg(opened_at), 'OPEN', 0)
on conflict (project_id) where state = 'OPEN' do nothing;

-- name: AdmitDeskTriggerEvent :execrows
-- One line; nothing when the window, or any window, holds it already.
insert into desk_trigger_event (id, window_id, source, item_ref, item_id, label, cause, comment_id, event_id,
    occurred_at, admitted_at, project_id, shown_ref, shown_project_id, shown_label)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
on conflict do nothing;

-- name: DeleteDeskTriggerWindow :exec
delete from desk_trigger_window where id = $1;

-- name: CountDeskTriggerLinesOfRef :one
-- How many lines of the source name the item, in any window of the project.
select count(*) from desk_trigger_event e join desk_trigger_window w on w.id = e.window_id
where e.source = $1 and e.item_ref = $2 and w.project_id = $3;

-- name: CountDeskTriggerLinesOfItem :one
-- How many lines of the source carry the item id, in any window.
select count(*) from desk_trigger_event where source = $1 and item_id = $2;

-- name: LatestDeskTriggerLineOfItem :one
-- The newest line of the source whose cause starts with that, admitted for an event
-- older than before, in any window: one that carries the item id, or its name when the
-- cause says as asked that the nodes control service said it, or that it did not.
select * from desk_trigger_event
where source = sqlc.arg(source) and starts_with(cause, sqlc.arg(cause)::text) and (item_id = sqlc.arg(item_id)
        or item_ref = sqlc.arg(item_ref) and starts_with(cause, sqlc.arg(nodes_cause)::text) = sqlc.arg(of_nodes)::boolean)
    and occurred_at < sqlc.arg(before)
order by occurred_at desc, admitted_at desc limit 1;

-- name: CountDeskTriggerLinesOfRefBetween :one
-- How many of the source's lines name the item, or have its id and are of that
-- kind, for events of that time.
select count(*) from desk_trigger_event
where source = sqlc.arg(source) and (item_ref = sqlc.arg(item_ref)
        or item_id = sqlc.arg(item_id)::text and starts_with(item_ref, sqlc.arg(kind)))
    and occurred_at between sqlc.arg(after) and sqlc.arg(before);

-- name: CountDeskTriggerChangesOfItem :one
-- How many of the source's lines are about the item, by its id or its name, whose cause
-- starts with that, for events from after until before.
select count(*) from desk_trigger_event
where source = sqlc.arg(source) and (item_id = sqlc.arg(item_id) or item_ref = sqlc.arg(item_ref)) and starts_with(cause, sqlc.arg(cause)::text)
    and occurred_at >= sqlc.arg(after) and occurred_at < sqlc.arg(before);

-- name: LastDeskTriggerCloseOfItem :one
-- When a window last closed that has such a line: from then on the desk is told.
select max(w.closed_at)::timestamptz as closed_at from desk_trigger_event e join desk_trigger_window w on w.id = e.window_id
where e.source = sqlc.arg(source) and (e.item_id = sqlc.arg(item_id) or e.item_ref = sqlc.arg(item_ref)) and starts_with(e.cause, sqlc.arg(cause)::text)
having max(w.closed_at) is not null;

-- name: ListOpenDeskTriggerWindows :many
select id, project_id from desk_trigger_window where state = 'OPEN' order by opened_at;

-- name: CloseDeskTriggerWindow :execrows
-- Closes the OPEN window into the desk's next message; nothing while another
-- one is on its way to the desk, or when somebody else closed it.
update desk_trigger_window w set state = 'OWED', closed_at = sqlc.arg(at)
where w.id = sqlc.arg(id) and w.state = 'OPEN' and not exists (
    select 1 from desk_trigger_window o where o.project_id = w.project_id and o.state in ('OWED', 'SENT', 'QUEUED'));

-- name: ListUnmatchedDeskTriggerLines :many
-- The window's live lines of the sources, comments apart, whose event no wait
-- of the desk is known to have matched.
select e.id, e.occurred_at, e.admitted_at, e.source, e.item_id, e.item_ref, e.cause from desk_trigger_event e join desk_trigger_window w on w.id = e.window_id
where e.window_id = sqlc.arg(window_id) and e.dropped_at is null and e.comment_id is null
    and e.source = any(sqlc.arg(sources)::text[]) and not exists (
        select 1 from desk_trigger_event m join desk_trigger_window mw on mw.id = m.window_id
        where m.source = 'wait' and mw.project_id = w.project_id and m.cause like '% by event ' || e.event_id::text);

-- name: MoveDeskTriggerLines :exec
update desk_trigger_event set window_id = sqlc.arg(window_id) where id = any(sqlc.arg(ids)::uuid[]);

-- name: FindToldWaitWindow :one
-- The window by which the desk was told, or is being told, that a wait of its
-- own matched the event.
select w.id from desk_trigger_event e join desk_trigger_window w on w.id = e.window_id
where e.source = 'wait' and w.project_id = sqlc.arg(project_id) and w.state in ('OWED', 'SENT', 'QUEUED', 'DELIVERED')
    and e.cause like '% by event ' || sqlc.arg(event_id)::text
order by e.admitted_at limit 1;

-- name: LastDeskTriggerTaken :one
-- When the desk was last told a message, and when it was seen to have it.
select accepted_at, confirmed_at from desk_trigger_window
where project_id = $1 and accepted_at is not null order by accepted_at desc limit 1;

-- name: ListOwedDeskTriggerWindows :many
-- The OWED windows, the opening message first, then the oldest, of the projects
-- whose desk took the last one: none is SENT or QUEUED.
select w.id, w.project_id from desk_trigger_window w
where w.state = 'OWED' and not exists (
    select 1 from desk_trigger_window o where o.project_id = w.project_id and o.state in ('SENT', 'QUEUED'))
order by exists (select 1 from desk_trigger_event e where e.window_id = w.id and e.source = 'desk-opening') desc,
    w.closed_at, w.opened_at;

-- name: ClaimOwedDeskTriggerWindow :one
-- The OWED window, locked while it is typed; none when another process types
-- it. The version before (qits-5067) types without the lock, but writes the
-- message first: one never tried is left to it until it had its time.
select id, project_id, opened_at, state, message, closed_at, attempts, last_attempt_at, last_status,
    last_detail, accepted_at, command_id, queue_position, sent_at, nudged_at, confirmed_at, issue, issue_resolved_at
from desk_trigger_window
where id = sqlc.arg(id) and state = 'OWED'
    and (message is null or last_attempt_at is not null or closed_at <= sqlc.arg(untried_since))
for update skip locked;

-- name: LimitDeskTriggerClaim :exec
-- Frees a claim whose connection only fell silent. Longer than any call into
-- a desk; Postgres frees it by itself when the process dies.
select set_config('idle_in_transaction_session_timeout', '60s', true);

-- name: ListUnconfirmedDeskTriggerWindowIDs :many
-- The windows whose turn is still to be confirmed, or whose issue settled.
select id from desk_trigger_window
where state in ('SENT', 'QUEUED') or (state = 'UNDELIVERED' and issue_resolved_at is null)
order by closed_at, opened_at;

-- name: GetDeskTriggerWindow :one
select id, project_id, opened_at, state, message, closed_at, attempts, last_attempt_at, last_status,
    last_detail, accepted_at, command_id, queue_position, sent_at, nudged_at, confirmed_at, issue, issue_resolved_at
from desk_trigger_window where id = $1;

-- name: LockDeskTriggerWindow :one
select id, project_id, opened_at, state, message, closed_at, attempts, last_attempt_at, last_status,
    last_detail, accepted_at, command_id, queue_position, sent_at, nudged_at, confirmed_at, issue, issue_resolved_at
from desk_trigger_window where id = $1 for update;

-- name: SaveDeskTriggerWindow :exec
update desk_trigger_window set state = $2, message = $3, closed_at = $4, attempts = $5, last_attempt_at = $6,
    last_status = $7, last_detail = $8, accepted_at = $9, command_id = $10, queue_position = $11, sent_at = $12,
    nudged_at = $13, confirmed_at = $14, issue = $15, issue_resolved_at = $16
where id = $1;

-- name: ListLiveDeskTriggerLines :many
-- The window's lines no re-check dropped, in the order the message says them.
select * from desk_trigger_event where window_id = $1 and dropped_at is null
order by admitted_at, occurred_at, item_ref;

-- name: DropDeskTriggerLine :execrows
update desk_trigger_event set dropped_at = $2, dropped_reason = $3 where id = $1 and dropped_at is null;

-- name: FindOpenDeskTriggerIssue :one
-- Another undelivered window of the project whose issue is still open.
select id, issue from desk_trigger_window
where project_id = $1 and state = 'UNDELIVERED' and issue is not null and issue_resolved_at is null and id <> $2
limit 1;

-- name: LockOwedDeskOpening :one
-- The project's opening message that its desk was not told yet, locked. One
-- that is being told is waited for, and counts only when it is OWED still.
select w.id from desk_trigger_window w
where w.project_id = $1 and w.state = 'OWED'
    and exists (select 1 from desk_trigger_event e where e.window_id = w.id and e.source = 'desk-opening')
limit 1 for update of w;

-- name: OweDeskTriggerWindow :exec
-- A window that is owed from the start: it gathers nothing.
insert into desk_trigger_window (id, project_id, opened_at, closed_at, state, attempts)
values (@id, @project_id, @at, @at, 'OWED', 0);

-- name: ListDeskTriggerLinesAbout :many
-- The lines of the sources about these items, in any window of the project,
-- newest first, but for those that were found to hold no more.
select e.* from desk_trigger_event e join desk_trigger_window w on w.id = e.window_id
where w.project_id = @project_id and e.source = any(@sources::text[]) and e.item_ref = any(@refs::text[])
    and e.dropped_reason is distinct from 'resolved'
order by e.occurred_at desc, e.admitted_at desc, e.id;
