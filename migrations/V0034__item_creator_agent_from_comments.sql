-- The agents of the items there are, as far as the comments tell them (qits-5164). In a file of its own: it
-- runs without the table lock of the one before, and locks only the rows it writes.
--
-- The name of an agent's token has the first 18 characters of its id. An item gets the agent only when exactly
-- one that wrote a comment has such an id, and the item that agent works on only when its comments name one.
-- No text of a row is ever a pattern.
set local lock_timeout = '3s';
with agent as (
    select lower(author) as id, left(lower(author), 18) as start,
        case when count(distinct author_work_id) = 1 then min(author_work_id) end as work_id
    from entity_comment
    where author ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
    group by lower(author)
), sole as (
    select start, min(id) as id, min(work_id) as work_id from agent group by start having count(*) = 1
)
update entity set created_by_agent_id = sole.id, created_by_work_id = sole.work_id
from sole
where entity.created_by_agent_id is null
    and sole.start = lower(substring(entity.created_by
        from '(?i)^tok-workspace-(?:admin-)?agent-([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4})-.'));
