-- The release of a VERIFIED item is the platform's to ask for (qits-5420).
--
-- Since when it is, for an item that the status API moved to VERIFIED: a restart between the move and
-- the asking loses nothing, and the platform needs no agent of the item. An epic's is null again once it
-- was asked for; every item's is when it leaves VERIFIED. The items that are VERIFIED already have none:
-- the platform releases no old branch that nobody expects. The version before does not know the column.
alter table entity add column release_due_at timestamptz;

-- What the platform releases of an item is fixed when the item is moved to VERIFIED: the branches that
-- were there then, each with its commit when that was read. A later move has a later due_at and rows of its
-- own; the old ones tell that a withdrawn request is asked for anew. taken_at is when a branch was first seen
-- on a request or released: it is not asked for a second time for the same move.
create table item_release_branch (
    entity_id     text        not null references entity (id) on delete cascade,
    due_at        timestamptz not null,
    repository_id text        not null,
    branch        text        not null,
    commit_sha    text,
    taken_at      timestamptz,
    primary key (entity_id, due_at, repository_id, branch)
);

-- Which replica asks for an item's release now, and until when at most: no connection is held while the
-- other services are read. swept_for is the due_at for which every repository was read.
create table item_release (
    entity_id  text primary key references entity (id) on delete cascade,
    holder     text,
    held_until timestamptz,
    swept_for  timestamptz
);
