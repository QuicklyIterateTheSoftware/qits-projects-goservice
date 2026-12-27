-- When qits-workspaces last showed an agent at work, or since when it sat idle (qits-5413). An agent
-- whose container was replaced has no such time until its next turn; this one stands in for it. Null for
-- the agents there are: the next pass sets it. The version before names its columns in every write and
-- reads none it does not know, so it runs beside this one.
alter table runner_agent add column last_active_at timestamptz;
