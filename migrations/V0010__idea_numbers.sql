-- Idea numbers (qits-3611). An idea gets a logical id, as a work item has
-- one: <project slug>-i-<number>, e.g. qits-i-12. The slug is the project's
-- key, already unique (project.slug, V0002). The number counts up per
-- project and is never reused, also after a delete or an archive: it is
-- taken from idea_number_sequence, never from max(number) + 1.

-- The next idea number of each project.
create table idea_number_sequence (
    project_id  text primary key,
    next_number bigint not null
);

alter table idea add column number bigint;

-- The ideas already there are numbered in creation order, the id breaking
-- ties.
with numbered as (
    select id, row_number() over (partition by project_id order by created_at, id) as n
    from idea
)
update idea set number = numbered.n from numbered where idea.id = numbered.id;

insert into idea_number_sequence (project_id, next_number)
select project_id, max(number) + 1 from idea group by project_id;

alter table idea alter column number set not null;
alter table idea add constraint uq_idea_project_number unique (project_id, number);
