-- Rename the named project agent from ui-builder (surface project.ui-builder)
-- to refiner (surface project.refiner) across named_agent, runner_agent, and
-- non-user entity assignees (qits-6153). Retired agent_surface_* tables
-- (qits-6154) are untouched.
set local lock_timeout = '3s';

update named_agent na
set name = 'refiner', surface = 'project.refiner'
where na.name = 'ui-builder'
  and not exists (
      select 1 from named_agent existing
      where existing.project_id = na.project_id
        and existing.name = 'refiner'
  );

delete from named_agent
where name = 'ui-builder';

update runner_agent ra
set name = 'refiner'
where ra.name = 'ui-builder'
  and not exists (
      select 1 from runner_agent existing
      where existing.project_id = ra.project_id
        and existing.name = 'refiner'
  );

delete from runner_agent
where name = 'ui-builder';

update entity
set assignee = 'refiner'
where lower(btrim(coalesce(assignee, ''))) = 'ui-builder'
  and coalesce(assignee_type, '') <> 'USER';
