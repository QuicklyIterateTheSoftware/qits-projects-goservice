-- The app asks for the open issues of all projects on every page (qits-5417).
create index idx_entity_archetype_status on entity (archetype, status);
