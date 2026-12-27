-- The branches of a work item that somebody gave up (qits-5025): their work is
-- never released. The git host deletes the branch and keeps its last commit.
-- kept_at is null until the git host confirmed that: such a row says nothing
-- yet. The version before does not know this table and runs beside it.
create table given_up_branch (
    entity_id        varchar(255) not null references entity (id) on delete cascade,
    repository_id    varchar(255) not null,
    -- The repository's name at that time.
    repository       varchar(255) not null,
    branch           varchar(255) not null,
    commit_sha       varchar(64)  not null,
    reason           text         not null,
    given_up_by      varchar(255),
    given_up_by_name varchar(255),
    given_up_at      timestamptz  not null,
    kept_at          timestamptz,
    primary key (entity_id, repository_id, branch)
);
