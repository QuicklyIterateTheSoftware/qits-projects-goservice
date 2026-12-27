-- The agent that made a work item, and the item it works on, as entity_comment keeps them (qits-5164).
-- created_by names only the agent's token, which has the first 18 characters of its id, so nobody can look
-- the agent up. No foreign key, as in entity_comment: the item an agent worked on may go. The version before
-- does not know the columns: an item it makes has none and shows "an agent".
set local lock_timeout = '3s';
alter table entity
    add column created_by_agent_id text,
    add column created_by_work_id  text;
