-- name: InsertEntityAttachment :exec
insert into entity_attachment (id, entity_id, filename, mime_type, size, sha256, bytes, uploaded_by, created_at)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: InsertDossierFigureAttachment :exec
insert into entity_attachment (id, entity_id, filename, mime_type, size, sha256, bytes, created_at, dossier_kind, dossier_label)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);

-- name: UpdateEntityAttachmentContent :exec
update entity_attachment
set bytes = $2, size = $3, sha256 = $4
where id = $1;

-- name: ListEntityAttachmentsMeta :many
-- Every attachment of one work item, without its bytes, oldest first.
select id, entity_id, filename, mime_type, size, sha256, uploaded_by, created_at
from entity_attachment
where entity_id = $1
order by created_at asc, id asc;

-- name: GetEntityAttachmentMeta :one
-- One attachment of a work item, without its bytes.
select id, entity_id, filename, mime_type, size, sha256, uploaded_by, created_at
from entity_attachment
where id = $1 and entity_id = $2;

-- name: GetEntityAttachment :one
select * from entity_attachment where id = $1 and entity_id = $2;

-- name: GetEntityAttachmentByID :one
select * from entity_attachment where id = $1;

-- name: EntityAttachmentUsage :one
select count(*)::integer as count, coalesce(sum(size), 0)::bigint as total_bytes
from entity_attachment
where entity_id = $1;

-- name: IsDossierPageAttachment :one
select exists (select 1 from dossier_page where attachment_id = $1);

-- name: DeleteEntityAttachment :execrows
delete from entity_attachment where id = $1 and entity_id = $2;

-- name: DeleteEntityAttachmentByID :exec
delete from entity_attachment where id = $1;
