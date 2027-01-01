-- Maximum number of parallel active worker workspaces (qits-6150). The version before does not know
-- the column: what it sets receives the default 2.
set local lock_timeout = '3s';
alter table work_queue_setting
    add column max_worker_workspaces integer not null default 2
        check (max_worker_workspaces between 1 and 50);
