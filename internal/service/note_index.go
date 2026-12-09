package service

// The index_note job: NoteService keeps one row of derived data per note
// (table note_index: the note's word count) in step with the note. Every
// write of a note (Create, Update, Delete in note.go) enqueues index_note
// with the note's ID after it has committed; the job recomputes the row from
// the note's CURRENT state. This file is the hand-written part of notes
// beyond the generated CRUD (docs/agents/jobs-cron.md, docs/agents/extending.md).

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

// NoteIndexRepository stores the derived data of notes: one index row per
// note (table note_index). It also deletes expired notes, because that must
// delete their index rows in the same transaction. Implemented by
// pg.NoteIndexRepository.
type NoteIndexRepository interface {
	// PutIndex creates or replaces the index row of note noteID.
	PutIndex(ctx context.Context, noteID uuid.UUID, wordCount int64, indexedAt time.Time) error
	// DeleteIndex removes the index row of note noteID; a missing row is
	// not an error.
	DeleteIndex(ctx context.Context, noteID uuid.UUID) error
	// DeleteNotesCreatedBefore deletes up to limit notes created strictly
	// before cutoff, oldest first, with their index rows, and returns how
	// many notes it deleted (the cleanup cron, note_cleanup.go). Call it
	// inside TxRunner.Run.
	DeleteNotesCreatedBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error)
}

// Index brings the index row of note id in line with the note: it stores
// the note's word count (title and body), or removes the row if the note
// no longer exists. It is the index_note job (internal/handler/job).
//
// It is idempotent and order-independent, as at-least-once delivery
// requires: it reads the current note instead of trusting the payload, so
// a duplicate, a late message or a message for a deleted note all converge
// on the same row.
//
// It writes the note row back unchanged before it writes the index row
// (docs/agents/transactions.md 「親の行にワークフロー用のカラムが無いとき」): the rule is "no index row without its
// note", and the cleanup cron (DeleteExpired) deletes notes concurrently.
// Without that write, a cleanup that deletes the note between this
// transaction's read and its PutIndex commits too (the two write different
// rows), leaving an index row with no note. With it, both write the note
// row, so the later one gets 40001 and its retry sees the other's result
// (no note: remove the index row; or cleanup deletes both). Proved by
// TestNoteService_IndexVersusCleanup_Postgres (internal/app).
func (s *NoteService) Index(ctx context.Context, id uuid.UUID) error {
	indexedAt := domain.NormalizeTime(s.clock())
	words := int64(-1) // -1: the note does not exist
	err := s.tx.Run(ctx, func(ctx context.Context) error {
		words = -1
		note, err := s.repo.Get(ctx, id)
		if errors.Is(err, domain.ErrNotFound) {
			return s.index.DeleteIndex(ctx, id)
		}
		if err != nil {
			return err
		}
		// The guard: rewrite the note as read (UpdatedAt included).
		err = s.repo.Update(ctx, note)
		if errors.Is(err, domain.ErrNotFound) { // deleted since the read (no transaction: service.NoTx)
			return s.index.DeleteIndex(ctx, id)
		}
		if err != nil {
			return err
		}
		words = wordCount(note)
		return s.index.PutIndex(ctx, id, words, indexedAt)
	})
	if err != nil {
		return fmt.Errorf("index note %s: %w", id, err)
	}
	if words < 0 {
		s.log.InfoContext(ctx, "note index removed: the note does not exist", slog.String("note_id", id.String()))
		return nil
	}
	s.log.InfoContext(ctx, "note indexed", slog.String("note_id", id.String()), slog.Int64("word_count", words))
	return nil
}

// wordCount is the derived value: whitespace-separated words of the title
// and the body.
func wordCount(n domain.Note) int64 {
	return int64(len(strings.Fields(n.Title)) + len(strings.Fields(n.Body)))
}

// enqueueIndex queues index_note for note id. Call it only AFTER the write
// of the note has committed (after TxRunner.Run returned nil), never inside
// Run: a retried transaction would enqueue once per attempt.
//
// A failed Enqueue does NOT fail the caller. The note is already committed
// and there is no outbox, so returning an error would report a failure for
// a write that happened (and a client retrying POST would create a second
// note). Instead it is logged at ERROR with the note ID; the note's index
// row stays missing or stale until the note is written again (any later
// Create/Update/Delete re-enqueues) or the job is run by hand:
//
//	go run ./cmd/worker index_note '{"note_id":"<id>"}'
//
// See docs/decisions/0003-enqueue-after-commit.md.
func (s *NoteService) enqueueIndex(ctx context.Context, id uuid.UUID) {
	p := domain.IndexNoteJob{NoteID: id}
	if err := s.jobs.Enqueue(ctx, p); err != nil {
		s.log.ErrorContext(ctx, "job not enqueued after commit: the note is saved but its index is stale until the note is written again or the job is re-run",
			slog.String("job", p.JobName()), slog.String("note_id", id.String()), slog.Any("error", err))
	}
}
