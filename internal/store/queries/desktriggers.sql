-- The desk trigger windows' writes and the sweep's reads (Java
-- desktriggers/DeskTriggerWindows and DeskTriggerSweep).

-- name: LockOpenDeskTriggerWindow :one
-- The project's OPEN window, locked for the rest of the transaction.
select id from desk_trigger_window where project_id = $1 and state = 'OPEN' for update;

-- name: OpenDeskTriggerWindow :execrows
-- Opens the project's window; nothing when one is open already.
insert into desk_trigger_window (id, project_id, opened_at, closes_at, state, attempts)
values ($1, $2, $3, $4, 'OPEN', 0)
on conflict (project_id) where state = 'OPEN' do nothing;

-- name: AdmitDeskTriggerEvent :execrows
-- One line; nothing when the window, or any window, holds it already.
insert into desk_trigger_event (id, window_id, source, item_ref, item_id, label, cause, comment_id, event_id,
    occurred_at, admitted_at, project_id)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
on conflict do nothing;

-- name: DeleteDeskTriggerWindow :exec
delete from desk_trigger_window where id = $1;

-- name: BringDeskTriggerWindowForward :exec
-- Closes the window at at, never later than it would have.
update desk_trigger_window set closes_at = sqlc.arg(at) where id = sqlc.arg(id) and closes_at > sqlc.arg(at);

-- name: CountDeskTriggerLinesOfRef :one
-- How many lines of the source name the item, in any window of the project.
select count(*) from desk_trigger_event e join desk_trigger_window w on w.id = e.window_id
where e.source = $1 and e.item_ref = $2 and w.project_id = $3;

-- name: CountDeskTriggerLinesOfItem :one
-- How many lines of the source carry the item id, in any window.
select count(*) from desk_trigger_event where source = $1 and item_id = $2;

-- name: LatestDeskTriggerLineOfItem :one
-- The newest line of the source carrying the item id whose cause starts as
-- the pattern says, admitted for an event older than before, in any window.
select * from desk_trigger_event
where source = sqlc.arg(source) and item_id = sqlc.arg(item_id) and cause like sqlc.arg(cause)
    and occurred_at < sqlc.arg(before)
order by occurred_at desc, admitted_at desc limit 1;

-- name: ListOpenDeskTriggerWindowIDs :many
select id from desk_trigger_window where state = 'OPEN' order by closes_at;

-- name: ListDueDeskTriggerWindowIDs :many
select id from desk_trigger_window where state = 'OPEN' and closes_at <= $1 order by closes_at;

-- name: ListOwedDeskTriggerWindows :many
-- The OWED windows, oldest first, of the projects whose desk took the last
-- one: none is SENT or QUEUED.
select w.id, w.project_id from desk_trigger_window w
where w.state = 'OWED' and not exists (
    select 1 from desk_trigger_window o where o.project_id = w.project_id and o.state in ('SENT', 'QUEUED'))
order by w.closed_at, w.opened_at;

-- name: ListUnconfirmedDeskTriggerWindowIDs :many
-- The windows whose turn is still to be confirmed, or whose issue settled.
select id from desk_trigger_window
where state in ('SENT', 'QUEUED') or (state = 'UNDELIVERED' and issue_resolved_at is null)
order by closed_at, opened_at;

-- name: GetDeskTriggerWindow :one
select * from desk_trigger_window where id = $1;

-- name: LockDeskTriggerWindow :one
select * from desk_trigger_window where id = $1 for update;

-- name: SaveDeskTriggerWindow :exec
update desk_trigger_window set state = $2, message = $3, closed_at = $4, attempts = $5, last_attempt_at = $6,
    last_status = $7, last_detail = $8, accepted_at = $9, command_id = $10, queue_position = $11, sent_at = $12,
    nudged_at = $13, confirmed_at = $14, issue = $15, issue_resolved_at = $16, queue_seen_at = $17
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
