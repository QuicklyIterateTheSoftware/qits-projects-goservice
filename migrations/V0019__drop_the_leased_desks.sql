-- What the desks left that this service leased at qits-system itself
-- (qits-4856): qits-workspaces runs them since 2026-12-23. No query of the
-- version before names these any more, nor selects them with a *, so it runs
-- beside this one and after a rollback. The columns of the tokens wait: the
-- version before still reads and clears them.
alter table front_desk
    drop column queued_at,
    drop column placed_at,
    drop column spec_json,
    drop column spec_hash,
    drop column reported_state,
    drop column reported_spec_hash,
    drop column reported_at,
    drop column failure_detail,
    drop column roll_requested_at,
    drop column lease_id, -- and its index ix_front_desk_lease
    drop column target_id,
    drop column adopted_volume,
    drop column lease_detail;

alter table named_agent drop column pending_prompt;

drop table legacy_placement;
