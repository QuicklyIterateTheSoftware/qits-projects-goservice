-- Dossiers (qits-3392). A page's owner is its epic_id or its ticket_id;
-- an entity id names one of them.

-- name: InsertDossierPage :exec
insert into dossier_page (id, epic_id, ticket_id, slug, title, position, body, version, created_at, updated_at)
values ($1, $2, $3, $4, $5, $6, $7, 0, $8, $8);

-- name: ListDossierPages :many
-- An owner's pages in their order.
select * from dossier_page where coalesce(epic_id, ticket_id) = @owner::text order by position, id;

-- name: GetDossierPage :one
select * from dossier_page where id = $1;

-- name: GetDossierPageBySlug :one
select * from dossier_page where coalesce(epic_id, ticket_id) = @owner::text and slug = @slug;

-- name: MaxDossierPosition :one
select coalesce(max(position), -1)::integer from dossier_page where coalesce(epic_id, ticket_id) = @owner::text;

-- name: SaveDossierPage :exec
update dossier_page set title = $2, body = $3, position = $4, version = $5, updated_at = $6 where id = $1;

-- name: SetDossierPagePosition :exec
update dossier_page set position = $2 where id = $1;

-- name: DeleteDossierPage :exec
delete from dossier_page where id = $1;

-- name: CloseDossierGapAfter :exec
-- Moves every page of the owner below position up by one.
update dossier_page set position = position - 1 where coalesce(epic_id, ticket_id) = @owner::text and position > @position;

-- name: InsertDossierAsset :exec
insert into dossier_asset (id, epic_id, kind, mime_type, label, bytes, created_at)
values ($1, $2, $3, $4, $5, $6, $7);

-- name: GetDossierAsset :one
select * from dossier_asset where id = $1;

-- name: ListDossierAssets :many
-- An epic's figures, by label, then id.
select * from dossier_asset where epic_id = $1 order by label, id;

-- name: ListAssetPages :many
-- The pages referencing an asset, by page id.
select page_id from dossier_page_asset where asset_id = $1 order by page_id;

-- name: ListPageAssets :many
select asset_id from dossier_page_asset where page_id = $1;

-- name: InsertPageAsset :exec
insert into dossier_page_asset (page_id, asset_id) values ($1, $2);

-- name: DeletePageAsset :exec
delete from dossier_page_asset where page_id = $1 and asset_id = $2;

-- name: AssetsHeldByEpic :many
-- Which of ids are the epic's figures.
select id from dossier_asset where epic_id = @epic_id and id = any(@ids::text[]);

-- name: AssetReferenced :one
select exists (select 1 from dossier_page_asset where asset_id = $1);

-- name: DeleteDossierAsset :exec
delete from dossier_asset where id = $1;
