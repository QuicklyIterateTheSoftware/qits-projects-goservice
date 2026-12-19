-- Standing agents and disabled plugins (qits-4213): per-surface disabled
-- harness plugins and the standing agents declared in project.yml.

alter table agent_surface_configuration
    add column disabled_plugins text[] not null default '{}';

alter table project
    add column standing_agents jsonb not null default '[]'::jsonb;
