-- Where the names under a project's subdomain come from (qits-4993): the
-- `names` list of project.yml as [{"application": …, "path": …}], in its
-- order. Null until the project's configuration was first read, which is not
-- the same as [], a project that states no source.
alter table project
    add column name_sources jsonb;
