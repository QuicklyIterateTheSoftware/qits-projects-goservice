-- Lifetime target of items per worker (qits-6222), separate from the initial/concurrent cap (per_worker).
-- Existing rows backfill to 2 * per_worker; the version before does not know the column, so the default is 20.
set local lock_timeout = '3s';
alter table work_queue_setting
    add column target_per_worker integer;
update work_queue_setting
    set target_per_worker = per_worker * 2
    where target_per_worker is null;
alter table work_queue_setting
    alter column target_per_worker set not null,
    alter column target_per_worker set default 20,
    add check (target_per_worker between 1 and 100 and target_per_worker >= per_worker);
