-- Unify dossier pages and figures on entity_attachment (qits-5883).
-- Legacy tables and columns (dossier_asset, dossier_page_asset, dossier_page.body)
-- are kept intact as the pre-migration snapshot until explicit owner approval.

alter table entity_attachment
    add column dossier_kind text check (dossier_kind in ('IMAGE', 'DESIGN')),
    add column dossier_label text;

create index idx_entity_attachment_dossier_figures
    on entity_attachment (entity_id, dossier_label, id)
    where dossier_kind is not null;

alter table dossier_page
    add column attachment_id text,
    alter column body set default '';

create table dossier_page_attachment (
    page_id       text not null references dossier_page (id) on delete cascade,
    attachment_id text not null references entity_attachment (id) on delete cascade,
    primary key (page_id, attachment_id)
);

create index idx_dossier_page_attachment_attachment
    on dossier_page_attachment (attachment_id);

-- 1. Backfill dossier_asset rows into entity_attachment, keeping exact ids.
insert into entity_attachment (
    id, entity_id, filename, mime_type, size, sha256, bytes, created_at, dossier_kind, dossier_label
)
select
    da.id,
    da.epic_id,
    coalesce(
        nullif(
            nullif(
                nullif(
                    left(
                        btrim(regexp_replace(da.label, E'[\\x00-\\x1f\\x7f/\\\\]+', '-', 'g')),
                        200
                    ),
                    ''
                ),
                '.'
            ),
            '..'
        ),
        'figure'
    ) || case da.mime_type
        when 'image/png' then '.png'
        when 'image/jpeg' then '.jpg'
        when 'image/gif' then '.gif'
        when 'image/webp' then '.webp'
        when 'text/html' then '.html'
        else '.bin'
    end,
    da.mime_type,
    octet_length(da.bytes),
    encode(sha256(da.bytes), 'hex'),
    da.bytes,
    da.created_at,
    da.kind,
    da.label
from dossier_asset da;

-- 2. Backfill dossier_page_asset rows into dossier_page_attachment.
insert into dossier_page_attachment (page_id, attachment_id)
select dpa.page_id, dpa.asset_id
from dossier_page_asset dpa;

-- 3. Backfill dossier_page rows into entity_attachment and link attachment_id.
update dossier_page
set attachment_id = gen_random_uuid()::text
where attachment_id is null;

insert into entity_attachment (
    id, entity_id, filename, mime_type, size, sha256, bytes, created_at
)
select
    dp.attachment_id,
    coalesce(dp.epic_id, dp.ticket_id),
    dp.slug || '.md',
    'text/markdown',
    octet_length(convert_to(dp.body, 'UTF8')),
    encode(sha256(convert_to(dp.body, 'UTF8')), 'hex'),
    convert_to(dp.body, 'UTF8'),
    dp.created_at
from dossier_page dp;

alter table dossier_page
    alter column attachment_id set not null,
    add constraint fk_dossier_page_attachment
        foreign key (attachment_id) references entity_attachment (id) on delete cascade;

create unique index ux_dossier_page_attachment
    on dossier_page (attachment_id);

-- 4. Transactional row-count and SHA-256 verification before commit.
do $$
declare
    src_assets       bigint;
    dst_assets       bigint;
    bad_assets       bigint;
    src_pages        bigint;
    bad_pages        bigint;
    src_links        bigint;
    dst_links        bigint;
begin
    select count(*) into src_assets from dossier_asset;
    select count(*) into dst_assets from entity_attachment where dossier_kind is not null;
    if src_assets <> dst_assets then
        raise exception 'V0041 figure count mismatch: dossier_asset=%, entity_attachment=%', src_assets, dst_assets;
    end if;

    select count(*) into bad_assets
    from dossier_asset da
    left join entity_attachment ea on ea.id = da.id
    where ea.id is null
       or ea.entity_id <> da.epic_id
       or ea.size <> octet_length(da.bytes)
       or ea.sha256 <> encode(sha256(da.bytes), 'hex')
       or ea.dossier_kind <> da.kind
       or ea.dossier_label <> da.label;
    if bad_assets <> 0 then
        raise exception 'V0041 figure checksum/metadata mismatch: % rows failed verification', bad_assets;
    end if;

    select count(*) into src_pages from dossier_page;
    select count(*) into bad_pages
    from dossier_page dp
    left join entity_attachment ea on ea.id = dp.attachment_id
    where dp.attachment_id is null
       or ea.id is null
       or ea.entity_id <> coalesce(dp.epic_id, dp.ticket_id)
       or ea.size <> octet_length(convert_to(dp.body, 'UTF8'))
       or ea.sha256 <> encode(sha256(convert_to(dp.body, 'UTF8')), 'hex');
    if bad_pages <> 0 then
        raise exception 'V0041 page checksum/metadata mismatch: % of % rows failed verification', bad_pages, src_pages;
    end if;

    select count(*) into src_links from dossier_page_asset;
    select count(*) into dst_links from dossier_page_attachment;
    if src_links <> dst_links then
        raise exception 'V0041 page-asset link count mismatch: dossier_page_asset=%, dossier_page_attachment=%', src_links, dst_links;
    end if;
end $$;
