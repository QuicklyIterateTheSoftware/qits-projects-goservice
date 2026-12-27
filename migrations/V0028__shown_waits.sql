-- What a person is shown of a line from a wait (qits-5450). item_ref, label and
-- cause stay the wait's id, the turn the desk reads and the event that matched:
-- the check for a repeat and the desk's message use them.
--
-- shown_label is null for a line of another source, and for one that was stored
-- before or by the version before, which names its columns and so runs beside
-- this one. shown_ref is null when the wait was about nothing that has a name,
-- shown_project_id when that is of no known project.
alter table desk_trigger_event add column shown_ref text;
alter table desk_trigger_event add column shown_project_id text references project (id) on delete cascade;
alter table desk_trigger_event add column shown_label text;
