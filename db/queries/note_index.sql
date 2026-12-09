-- note_index: derived data of notes, one row per note, maintained by the
-- index_note job (internal/service/note_index.go).

-- name: PutNoteIndex :exec
INSERT INTO note_index (note_id, word_count, indexed_at)
VALUES (@note_id, @word_count, @indexed_at)
ON CONFLICT (note_id) DO UPDATE
SET word_count = EXCLUDED.word_count, indexed_at = EXCLUDED.indexed_at;

-- name: GetNoteIndex :one
SELECT note_id, word_count, indexed_at
FROM note_index
WHERE note_id = @note_id;

-- name: DeleteNoteIndex :exec
DELETE FROM note_index
WHERE note_id = @note_id;

-- The cleanup cron (NoteService.DeleteExpired) deletes expired notes with
-- their index rows, one batch per transaction: both statements select the
-- same notes (same snapshot, same deterministic order), so run them in one
-- transaction, index rows first. notes_created_at_idx serves the subquery.

-- name: DeleteNoteIndexOfNotesCreatedBefore :execrows
DELETE FROM note_index
WHERE note_id IN (
    SELECT expired.id FROM notes AS expired
    WHERE expired.created_at < @cutoff
    ORDER BY expired.created_at, expired.id
    LIMIT @batch_size
);

-- name: DeleteNotesCreatedBefore :execrows
DELETE FROM notes
WHERE id IN (
    SELECT expired.id FROM notes AS expired
    WHERE expired.created_at < @cutoff
    ORDER BY expired.created_at, expired.id
    LIMIT @batch_size
);
