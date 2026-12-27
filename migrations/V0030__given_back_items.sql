-- Giving a work item back (qits-5419).
--
-- An item may need an issue, which is met at RESOLVED. The version before reads such a need as one that
-- is not met, which is right while the issue is open, and writes none.
alter table work_need drop constraint work_need_status_check;
alter table work_need add constraint work_need_status_check check (status in (
    'REPORTED', 'REFINED', 'READY_FOR_DEV', 'IMPLEMENTING', 'IMPLEMENTED',
    'VERIFYING', 'VERIFIED', 'DONE', 'DROPPED', 'RESOLVED'));

-- Since when an open item waits for a new holder, after the agent that held it gave it back or lost it.
-- Such an item comes before all others in the queue. Null while somebody holds the item. The version
-- before does not know the column: an item it assigns keeps the time, which counts for nothing while the
-- item has a holder and is set anew when that one gives it back.
alter table entity add column returned_at timestamptz;
