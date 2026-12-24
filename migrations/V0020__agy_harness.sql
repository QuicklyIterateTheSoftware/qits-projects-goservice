-- The Antigravity CLI (agy) is a third harness (qits-5160). V0007 declared the
-- check inline, so Postgres named it agent_surface_configuration_harness_check.
alter table agent_surface_configuration drop constraint agent_surface_configuration_harness_check;
alter table agent_surface_configuration
    add constraint agent_surface_configuration_harness_check check (harness in ('CLAUDE', 'KIMI', 'AGY'));
