-- The image store (qits-5210): images an agent or a desk uploads to a project,
-- to link from comments, dossier pages and prompts by their URL. Each is kept
-- until it is deleted or its project is.
create table image (
    id          text primary key,
    project_id  text not null references project (id) on delete cascade,
    -- Free text, one line; null for none.
    label       text,
    -- Read from the bytes, never from the upload: image/png, image/jpeg,
    -- image/gif or image/webp.
    mime_type   text not null,
    size        integer not null,
    sha256      text not null,
    bytes       bytea not null,
    -- The uploader as a comment's author is named: the agent id, else the
    -- principal's name.
    uploaded_by text,
    created_at  timestamptz not null default now()
);
create index idx_image_project on image (project_id);
