-- Dossiers (qits-3392, unified on entity_attachment in qits-5883).
-- A page's owner is its epic_id or its ticket_id; its Markdown body lives in
-- entity_attachment (referenced by attachment_id).

-- name: InsertDossierPage :exec
insert into dossier_page (id, epic_id, ticket_id, slug, title, position, body, version, created_at, updated_at, attachment_id)
values ($1, $2, $3, $4, $5, $6, '', 0, $7, $7, $8);

-- name: ListDossierPages :many
-- An owner's pages in their order, with Markdown body read from entity_attachment.
select dp.id, dp.epic_id, dp.ticket_id, dp.slug, dp.title, dp.position,
       convert_from(ea.bytes, 'UTF8')::text as body,
       dp.version, dp.created_at, dp.updated_at, dp.causation_id, dp.attachment_id,
       ea.size
from dossier_page dp
join entity_attachment ea on ea.id = dp.attachment_id
where coalesce(dp.epic_id, dp.ticket_id) = @owner::text
order by dp.position, dp.id;

-- name: ListDossierPagesMeta :many
-- An owner's pages in their order, metadata and size only (never reading bytes).
select dp.id, dp.epic_id, dp.ticket_id, dp.slug, dp.title, dp.position,
       dp.version, dp.created_at, dp.updated_at, dp.causation_id, dp.attachment_id,
       ea.size
from dossier_page dp
join entity_attachment ea on ea.id = dp.attachment_id
where coalesce(dp.epic_id, dp.ticket_id) = @owner::text
order by dp.position, dp.id;

-- name: GetDossierPage :one
select dp.id, dp.epic_id, dp.ticket_id, dp.slug, dp.title, dp.position,
       convert_from(ea.bytes, 'UTF8')::text as body,
       dp.version, dp.created_at, dp.updated_at, dp.causation_id, dp.attachment_id,
       ea.size
from dossier_page dp
join entity_attachment ea on ea.id = dp.attachment_id
where dp.id = $1;

-- name: GetDossierPageBySlug :one
select dp.id, dp.epic_id, dp.ticket_id, dp.slug, dp.title, dp.position,
       convert_from(ea.bytes, 'UTF8')::text as body,
       dp.version, dp.created_at, dp.updated_at, dp.causation_id, dp.attachment_id,
       ea.size
from dossier_page dp
join entity_attachment ea on ea.id = dp.attachment_id
where coalesce(dp.epic_id, dp.ticket_id) = @owner::text and dp.slug = @slug;

-- name: MaxDossierPosition :one
select coalesce(max(position), -1)::integer from dossier_page where coalesce(epic_id, ticket_id) = @owner::text;

-- name: SaveDossierPage :exec
-- Leaves legacy dossier_page.body untouched.
update dossier_page set title = $2, position = $3, version = $4, updated_at = $5 where id = $1;

-- name: SetDossierPagePosition :exec
update dossier_page set position = $2 where id = $1;

-- name: DeleteDossierPage :exec
delete from dossier_page where id = $1;

-- name: CloseDossierGapAfter :exec
-- Moves every page of the owner below position up by one.
update dossier_page set position = position - 1 where coalesce(epic_id, ticket_id) = @owner::text and position > @position;

-- name: ListDossierAssets :many
-- A work item's inlined figures, by label, then id (without bytes).
select id, entity_id, filename, mime_type, size, sha256, created_at, dossier_kind, dossier_label
from entity_attachment
where entity_id = $1 and dossier_kind is not null
order by dossier_label, id;

-- name: ListAssetPages :many
-- The pages referencing an attachment/figure, by page id.
select page_id from dossier_page_attachment where attachment_id = $1 order by page_id;

-- name: ListPageAssets :many
select attachment_id from dossier_page_attachment where page_id = $1;

-- name: InsertPageAsset :exec
insert into dossier_page_attachment (page_id, attachment_id) values ($1, $2) on conflict do nothing;

-- name: DeletePageAsset :exec
delete from dossier_page_attachment where page_id = $1 and attachment_id = $2;

-- name: AttachmentsHeldByEntity :many
-- Which of ids are attachments owned by the work item (figures or regular attachments).
select id from entity_attachment where entity_id = @entity_id and id = any(@ids::text[]);

-- name: DossierFiguresHeldByEntity :many
-- Which of ids are inlined dossier figures of the work item (dossier_kind is not null).
select id from entity_attachment where entity_id = @entity_id and dossier_kind is not null and id = any(@ids::text[]);

-- name: AssetReferenced :one
select exists (select 1 from dossier_page_attachment where attachment_id = $1);

-- name: DeleteDossierAsset :exec
delete from entity_attachment where id = $1 and dossier_kind is not null;
