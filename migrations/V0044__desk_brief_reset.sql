-- Automatically start a new desk conversation when the desk brief changes, with a wrap-up turn (qits-5894).
--
-- session_brief_hash: the guide.RenderHash(ctx, d, "desk") that session_id started with; null on existing
-- rows until initialized on first pass without triggering a reset.
-- wrap_up_session_id / wrap_up_sent_at: which session was sent a brief-change wrap-up prompt and when;
-- both null or both set.
-- The version before does not know these columns.
set local lock_timeout = '3s';
alter table front_desk
    add column session_brief_hash text,
    add column wrap_up_session_id text,
    add column wrap_up_sent_at timestamptz,
    add constraint ck_front_desk_wrap_up check ((wrap_up_session_id is null) = (wrap_up_sent_at is null));
