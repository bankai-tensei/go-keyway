-- name: CreateNote :exec
INSERT INTO notes (id, title, body, published_at, created_at, updated_at)
VALUES (@id, @title, @body, @published_at, @created_at, @updated_at);

-- name: GetNote :one
SELECT id, title, body, published_at, created_at, updated_at
FROM notes
WHERE id = @id;

-- name: ListNotes :many
SELECT id, title, body, published_at, created_at, updated_at
FROM notes
ORDER BY id DESC
LIMIT @page_size;

-- name: ListNotesAfter :many
SELECT id, title, body, published_at, created_at, updated_at
FROM notes
WHERE id < @after
ORDER BY id DESC
LIMIT @page_size;

-- name: UpdateNote :execrows
UPDATE notes
SET title = @title, body = @body, published_at = @published_at, created_at = @created_at, updated_at = @updated_at
WHERE id = @id;

-- name: DeleteNote :execrows
DELETE FROM notes
WHERE id = @id;
