-- The harnesses of new workers, in the order of their turns (qits-5618). The version before does not know the
-- column: what it sets has Claude Code alone, which is all that it can create.
set local lock_timeout = '3s';
alter table work_queue_setting
    add column harnesses text[] not null default array['CLAUDE']
        check (cardinality(harnesses) > 0 and harnesses <@ array['CLAUDE', 'KIMI', 'AGY']);
