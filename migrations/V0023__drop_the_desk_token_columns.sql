-- The tokens of the old desks (qits-5213): qits-workspaces mints an agent's
-- token since qits-4854, and runner_agent.token_subject says whose one is.
-- Nothing reads or writes these columns, nor queue_seen_at, since the version
-- before, which runs beside this one and after a rollback.
alter table refinement
    drop column token_id,
    drop column token_value,
    drop column token_subject;

alter table named_agent
    drop column token_id,
    drop column token_value,
    drop column token_subject;

alter table front_desk
    drop column token_id,
    drop column token_value,
    drop column token_subject,
    drop column delivery_token_id,
    drop column delivery_token_value,
    drop column delivery_token_subject,
    drop column session_token_id,
    drop column session_token_value,
    drop column session_token_subject;

alter table desk_trigger_window drop column queue_seen_at;
