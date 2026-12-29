-- The harness of the desk's next conversation, and a new one at once (qits-5859).
--
-- next_harness is what somebody chose for the desk's next new conversation; null while nobody has.
-- end_session_forced_at is the time of the request that is a forced one: it counts only while it equals
-- end_session_asked_at, so that a request which the version before makes later is none. A forced request names no
-- conversation at first: it ends whichever the desk has, or its start that has none yet. Once qits-workspaces has done
-- it, it names the one that ended, until the new one is recorded.
-- The version before does not know the columns, and takes a request without a conversation for none.
set local lock_timeout = '3s';
alter table front_desk
    add column next_harness text check (next_harness in ('CLAUDE', 'AGY')),
    add column end_session_forced_at timestamptz,
    drop constraint ck_front_desk_end_session,
    add constraint ck_front_desk_end_session check (
        (end_session_id is null or end_session_asked_at is not null)
        and (end_session_asked_at is null or end_session_id is not null or end_session_forced_at is not distinct from end_session_asked_at)
        and (end_session_asked_at is not null or end_session_asked_by is null));
