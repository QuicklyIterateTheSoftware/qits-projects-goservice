-- name: InsertImage :exec
insert into image (id, project_id, label, mime_type, size, sha256, bytes, uploaded_by, created_at)
values ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: GetImageMeta :one
-- An image without its bytes.
select id, project_id, label, mime_type, size, sha256, uploaded_by, created_at from image where id = $1;

-- name: GetImage :one
select * from image where id = $1;

-- name: DeleteImage :execrows
delete from image where id = $1;
