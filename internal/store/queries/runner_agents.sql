-- The project agents qits-workspaces runs (qits-4854), as it last reported them.

-- name: SaveRunnerAgent :exec
-- A report without a time of its last activity leaves the one that is known.
insert into runner_agent (project_id, name, agent_id, token_subject, last_active_at)
values (@project_id, @name, @agent_id, @token_subject, @last_active_at)
on conflict (project_id, name) do update set agent_id = excluded.agent_id, token_subject = excluded.token_subject,
    last_active_at = coalesce(excluded.last_active_at, runner_agent.last_active_at);

-- name: ListRunnerAgents :many
select * from runner_agent where project_id = @project_id;

-- name: DeleteRunnerAgentsBut :exec
delete from runner_agent where project_id = @project_id and not (name = any (@names::text[]));

-- name: GetRunnerAgent :one
select * from runner_agent where project_id = @project_id and name = @name;

-- name: FindRunnerAgentBySubject :one
select * from runner_agent where project_id = @project_id and token_subject = @token_subject::text limit 1;

-- name: FindRunnerAgentOfAnyProject :one
select * from runner_agent where token_subject = @token_subject::text order by project_id, name limit 1;

-- name: ListRunnerAgentsNamed :many
-- The project's agents of these names, while qits-workspaces runs its agents (qits-5418).
select a.name, a.agent_id from runner_agent a join front_desk d on d.project_id = a.project_id
    join project p on p.id = a.project_id
where p.slug = @project_slug and a.name = any(@names::text[]) and d.on_workspaces;
