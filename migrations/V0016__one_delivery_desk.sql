-- The platform has one delivery desk, that of its own project qits, and it
-- hears about every project (qits-5058, owner ruling 2026-12-23).

-- The project a line is about; null, as in the older rows, is the window's
-- own. A window's project is the one whose desk reads it.
alter table desk_trigger_event add column project_id text references project (id) on delete cascade;

-- front_desk.delivery is read from the project qits only.
update project set delivery_enabled = false, delivery_enabled_at = null, delivery_start_refined = false, delivery_approves = '{}'
where slug <> 'qits' and (delivery_enabled or delivery_start_refined or delivery_approves <> '{}');
