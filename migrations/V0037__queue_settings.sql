-- The queue's settings, set by hand for the platform (qits-5552), instead of an environment variable and of
-- numbers in project.yml. One row for each change; the newest counts, and none is the defaults. changed_by is
-- who, as their token names them, and changed_by_name how people read it. No lock on a table that is in use.
create table work_queue_setting (
    id                    bigint generated always as identity primary key,
    mode                  text        not null check (mode in ('OFF', 'DRY', 'ON')),
    per_worker            integer     not null check (per_worker between 1 and 50),
    new_worker_at         integer     not null check (new_worker_at between 0 and 49),
    workers_per_workspace integer     not null check (workers_per_workspace between 1 and 10),
    changed_by            text        not null,
    changed_by_name       text        not null,
    changed_at            timestamptz not null,
    check (new_worker_at < per_worker)
);

-- The workers that somebody made or asked to end by hand: who, when and why. END is the orderly end, FORCE the
-- one at once. A row of an end is written before qits-workspaces is asked, and taken back when it refuses.
create table worker_by_hand (
    id       bigint generated always as identity primary key,
    agent_id uuid        not null,
    action   text        not null check (action in ('CREATE', 'END', 'FORCE')),
    by       text        not null,
    by_name  text        not null,
    reason   text        not null default '',
    at       timestamptz not null
);
create index ix_worker_by_hand_agent on worker_by_hand (agent_id);
