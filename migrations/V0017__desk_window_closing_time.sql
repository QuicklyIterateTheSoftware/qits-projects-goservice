-- A desk trigger window has no closing time (qits-5067, qits-5128): this
-- version neither reads nor writes closes_at. The version before scans it into
-- a value that cannot be null, beside this one and after a rollback, so the
-- column stays not null and a default fills it. The next release drops it.
alter table desk_trigger_window alter column closes_at set default now();
