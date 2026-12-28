-- The desk's conversation is replaced by an empty one, once a day or when a person asks (qits-5513).
--
-- end_session_*: which conversation is to end, since when that is asked for, and by whom; no name is the
-- schedule. A request counts only while its session is the desk's own: the version before records a new
-- session and leaves the request. session_since: when session_id was first recorded, null when that is not
-- known, as for the conversation the desk is in now. conversation_counted_from: when a request was last
-- withdrawn, from which the time to the next one counts.
-- The version before does not know the columns.
set local lock_timeout = '3s';
alter table front_desk
    add column session_since timestamptz,
    add column end_session_id text,
    add column end_session_asked_at timestamptz,
    add column end_session_asked_by text,
    add column conversation_counted_from timestamptz,
    add constraint ck_front_desk_end_session check ((end_session_id is null) = (end_session_asked_at is null)
        and (end_session_id is not null or end_session_asked_by is null));

-- front_desk.new_conversation_every of project.yml, in seconds; null is off.
alter table project add column new_conversation_seconds bigint check (new_conversation_seconds > 0);
