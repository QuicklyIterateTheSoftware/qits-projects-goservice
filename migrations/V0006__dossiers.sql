-- Dossiers (qits-3392): the long form of an epic or a ticket, a flat
-- ordered list of Markdown pages, and the figures an epic's pages inline.
-- The Java tables `dossier_page`, `dossier_asset` and `dossier_page_asset`
-- of qits_epics (its V5, V6, V8 and V12), with the same columns.
--
-- What the import must change: nothing in the rows. It copies the pages and
-- assets after the work items they belong to. The figure bytes are copied as
-- they are: they live in Postgres in Java too.

create table dossier_page (
    id           text primary key,
    -- Exactly one owner: an epic or a ticket.
    epic_id      text references entity (id) on delete cascade,
    ticket_id    text references entity (id) on delete cascade,
    -- Minted from the title at create and never changed: it is in URLs.
    slug         text not null,
    title        text not null,
    -- 0-based, without gaps.
    position     integer not null,
    body         text not null,
    -- Bumped on every write; a stale write is refused with 409.
    version      bigint not null,
    created_at   timestamptz not null,
    updated_at   timestamptz not null,
    causation_id uuid,
    constraint ck_dossier_page_one_owner check ((epic_id is null) <> (ticket_id is null))
);
create unique index ux_dossier_page_epic_slug on dossier_page (epic_id, slug) where epic_id is not null;
create unique index ux_dossier_page_ticket_slug on dossier_page (ticket_id, slug) where ticket_id is not null;
create index idx_dossier_page_epic on dossier_page (epic_id, position);
create index idx_dossier_page_ticket on dossier_page (ticket_id, position);

-- An epic's copy of an inlined figure, keyed by the source figure's id. A
-- snapshot: rewriting the source does not change it.
create table dossier_asset (
    id           text primary key,
    epic_id      text not null references entity (id) on delete cascade,
    kind         text not null check (kind in ('IMAGE', 'DESIGN')),
    mime_type    text not null,
    label        text not null,
    bytes        bytea not null,
    created_at   timestamptz not null,
    causation_id uuid
);
create index idx_dossier_asset_epic on dossier_asset (epic_id);

-- Which page references which figure; a figure no page references is
-- deleted with the write that dropped its last reference.
create table dossier_page_asset (
    page_id  text not null references dossier_page (id) on delete cascade,
    asset_id text not null references dossier_asset (id) on delete cascade,
    primary key (page_id, asset_id)
);
create index idx_dossier_page_asset_asset on dossier_page_asset (asset_id);
