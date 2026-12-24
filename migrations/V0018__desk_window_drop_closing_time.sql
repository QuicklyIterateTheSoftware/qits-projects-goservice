-- Nothing reads or writes the closing time since V0017 (qits-5128), nor does
-- the version before, which runs beside this one and after a rollback.
alter table desk_trigger_window drop column closes_at;
