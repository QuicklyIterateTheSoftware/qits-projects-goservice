-- What a work item waits for that is no work item (qits-5194): a release
-- request, a branch or a time. Its state is read from qits-release and the
-- git host, and kept, because it is asked for while they may not answer.
create table work_need_outside (
    entity_id        text not null references entity (id) on delete cascade,
    -- What is needed, in one text: an item needs it once.
    key              text not null,
    kind             text not null check (kind in ('RELEASE_REQUEST', 'BRANCH', 'DATE')),
    -- RELEASE_REQUEST: its qualified id. follows is the request that took
    -- its branches over when it became OBSOLETE.
    release_request  text,
    follows          text,
    -- BRANCH: the project may be another one than the item's.
    project_id       text,
    project_slug     text,
    repository_id    text,
    repository       text,
    branch           text,
    -- DATE
    due_at           timestamptz,
    -- MET stays: what was released once is not taken back by a later push.
    state            text not null default 'OPEN' check (state in ('OPEN', 'MET', 'IMPOSSIBLE')),
    -- The request's state or the branch's step, as last read; '' for none.
    current_status   text not null default '',
    -- Why it can no longer be met.
    reason           text,
    created_at       timestamptz not null,
    changed_at       timestamptz not null,
    -- When the holder was told that all needs of the item are met.
    told_at          timestamptz,
    primary key (entity_id, key),
    check (kind <> 'RELEASE_REQUEST' or release_request is not null),
    check (kind <> 'BRANCH' or (project_id is not null and project_slug is not null and repository_id is not null
        and repository is not null and branch is not null)),
    check (kind <> 'DATE' or due_at is not null)
);
create index idx_work_need_outside_request on work_need_outside (release_request);
create index idx_work_need_outside_follows on work_need_outside (follows);
create index idx_work_need_outside_branch on work_need_outside (repository_id, branch);
create index idx_work_need_outside_due on work_need_outside (due_at) where kind = 'DATE' and state = 'OPEN';
