-- The project's agents run in qits-workspaces (qits-4854): set once it was told of them, cleared once
-- it was told to let them go. While it is set, this service leases no desk of its own.
alter table front_desk add column on_workspaces boolean not null default false;

-- The project's agents as qits-workspaces last reported them: who a token is, and which agent a
-- prompt goes to. qits-workspaces holds the truth; this is what it said.
create table runner_agent (
  project_id    text not null references project (id) on delete cascade,
  name          text not null,
  agent_id      text not null,
  token_subject text,
  constraint pk_runner_agent primary key (project_id, name)
);
