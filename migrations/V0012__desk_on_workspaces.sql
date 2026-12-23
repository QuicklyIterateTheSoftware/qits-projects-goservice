-- The project's agents run in qits-workspaces (qits-4854): set once it was told of them, cleared once
-- it was told to let them go. While it is set, this service leases no desk of its own.
alter table front_desk add column on_workspaces boolean not null default false;
