-- Worker harness transitions (qits-5988): tracks transitioning a live worker from one
-- harness to another by ending the source worker cleanly, capturing its open items,
-- spawning a replacement worker on the target harness, and assigning those items to it.
create table worker_transition (
    id                      bigint generated always as identity primary key,
    source_worker_id        uuid        not null,
    source_harness          text        not null check (source_harness in ('CLAUDE', 'KIMI', 'AGY')),
    target_harness          text        not null check (target_harness in ('CLAUDE', 'KIMI', 'AGY')),
    status                  text        not null check (status in ('ENDING', 'SPAWNING', 'COMPLETED', 'FAILED')),
    requested_by            text        not null,
    requested_by_name       text        not null,
    reason                  text        not null default '',
    request_key             text        not null,
    captured_item_ids       text[]      not null default '{}',
    replacement_worker_id   uuid,
    replacement_worker_name text,
    failure_reason          text,
    created_at              timestamptz not null,
    updated_at              timestamptz not null,
    completed_at            timestamptz,
    check (source_harness <> target_harness)
);
create unique index ux_worker_transition_active on worker_transition (source_worker_id) where status in ('ENDING', 'SPAWNING');
create index ix_worker_transition_source on worker_transition (source_worker_id);
create index ix_worker_transition_status on worker_transition (status) where status in ('ENDING', 'SPAWNING');
