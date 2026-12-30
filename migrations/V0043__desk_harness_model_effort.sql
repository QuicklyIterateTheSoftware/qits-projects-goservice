-- Optional per-harness model and effort for the front desk (qits-5888).
--
-- Null model or effort falls back to the harness's default. Switching next_harness
-- reads that harness's own row so one harness's settings never leak to the other.
set local lock_timeout = '3s';

create table front_desk_harness_config (
    project_id text not null references front_desk(project_id) on delete cascade,
    harness    text not null check (harness in ('CLAUDE', 'AGY')),
    model      text,
    effort     text,
    primary key (project_id, harness)
);
