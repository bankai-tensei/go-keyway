// Package service mirrors the real internal/service (TxRunner, JobEnqueuer
// and NoteService.Create with its index_note job).
package service

import (
	"context"

	"github.com/google/uuid"

	"example.com/app/internal/domain"
	"example.com/app/internal/notify"
)

type TxRunner interface {
	Run(ctx context.Context, fn func(ctx context.Context) error) error
}

type JobEnqueuer interface {
	Enqueue(ctx context.Context, p domain.JobPayload) error
}

type NoteRepository interface {
	Create(ctx context.Context, item domain.Note) error
	Get(ctx context.Context, id uuid.UUID) (domain.Note, error)
	Update(ctx context.Context, item domain.Note) error
}

type NoteService struct {
	repo  NoteRepository
	tx    TxRunner
	jobs  JobEnqueuer
	newID func() (uuid.UUID, error)
}

// Create is the correct shape: Enqueue after Run returned nil.
func (s *NoteService) Create(ctx context.Context, title string) (domain.Note, error) { // want Create:`enqueues: \(\*service.NoteService\).Create → service.JobEnqueuer.Enqueue`
	id, err := s.newID()
	if err != nil {
		return domain.Note{}, err
	}
	item := domain.Note{ID: id, Title: title}
	if err := s.tx.Run(ctx, func(ctx context.Context) error {
		return s.repo.Create(ctx, item)
	}); err != nil {
		return domain.Note{}, err
	}
	if err := s.jobs.Enqueue(ctx, domain.IndexNoteJob{NoteID: item.ID}); err != nil {
		return domain.Note{}, err
	}
	return item, nil
}

// CreateBad enqueues inside the transaction.
func (s *NoteService) CreateBad(ctx context.Context, title string) (domain.Note, error) {
	id, err := s.newID()
	if err != nil {
		return domain.Note{}, err
	}
	item := domain.Note{ID: id, Title: title}
	err = s.tx.Run(ctx, func(ctx context.Context) error {
		if err := s.repo.Create(ctx, item); err != nil {
			return err
		}
		return s.jobs.Enqueue(ctx, domain.IndexNoteJob{NoteID: item.ID}) // want `^txenqueue: Enqueue inside the function passed to TxRunner.Run: Run re-runs that function on a serialization conflict \(SQLSTATE 40001\), so the job would be sent once per attempt, including rolled-back ones; call Enqueue after Run returns successfully \(docs/agents/jobs-cron.md 「投入」\)$`
	})
	return item, err
}

// Nested closures, defer and go statements inside Run are still inside it.
func (s *NoteService) Nested(ctx context.Context, id uuid.UUID) error {
	return s.tx.Run(ctx, func(ctx context.Context) error {
		defer func() {
			_ = s.jobs.Enqueue(ctx, domain.IndexNoteJob{NoteID: id}) // want `txenqueue: Enqueue inside` `txenqueue: the error of Enqueue is discarded`
		}()
		each := func(f func()) { f() }
		each(func() {
			_ = s.jobs.Enqueue(ctx, domain.IndexNoteJob{NoteID: id}) // want `txenqueue: Enqueue inside` `txenqueue: the error of Enqueue is discarded`
		})
		go s.jobs.Enqueue(ctx, domain.IndexNoteJob{NoteID: id}) // want `txenqueue: Enqueue inside`
		return nil
	})
}

// A Run nested in a Run: reported once.
func (s *NoteService) NestedRun(ctx context.Context, id uuid.UUID) error {
	return s.tx.Run(ctx, func(ctx context.Context) error {
		return s.tx.Run(ctx, func(ctx context.Context) error {
			return s.jobs.Enqueue(ctx, domain.IndexNoteJob{NoteID: id}) // want `txenqueue: Enqueue inside`
		})
	})
}

// notify is a helper that enqueues.
func (s *NoteService) notify(ctx context.Context, n domain.Note) error { // want notify:"enqueues"
	return s.jobs.Enqueue(ctx, domain.IndexNoteJob{NoteID: n.ID})
}

// touch enqueues through notify (transitively).
func (s *NoteService) touch(ctx context.Context, n domain.Note) error { // want touch:"enqueues"
	return s.notify(ctx, n)
}

func (s *NoteService) UpdateWithHelper(ctx context.Context, id uuid.UUID) error {
	return s.tx.Run(ctx, func(ctx context.Context) error {
		n, err := s.repo.Get(ctx, id)
		if err != nil {
			return err
		}
		if err := s.repo.Update(ctx, n); err != nil {
			return err
		}
		return s.touch(ctx, n) // want `^txenqueue: \(\*service.NoteService\).touch, called inside the function passed to TxRunner.Run, enqueues a job \(\(\*service.NoteService\).touch → \(\*service.NoteService\).notify → service.JobEnqueuer.Enqueue\): Run re-runs that function .*; call it after Run returns successfully \(docs/agents/jobs-cron.md 「投入」\)$`
	})
}

// A helper in another package (analysis fact).
func (s *NoteService) UpdateWithOtherPackage(ctx context.Context, id uuid.UUID) error {
	return s.tx.Run(ctx, func(ctx context.Context) error {
		n, err := s.repo.Get(ctx, id)
		if err != nil {
			return err
		}
		return notify.NoteChanged(ctx, s.jobs, n) // want `txenqueue: notify.NoteChanged, called inside the function passed to TxRunner.Run, enqueues a job \(notify.NoteChanged → notify.enqueuer.Enqueue\)`
	})
}

// Calling a method that enqueues after its own Run (Create) inside another
// Run joins the outer transaction: the outer retry would enqueue again.
func (s *NoteService) CreateTwo(ctx context.Context) error {
	return s.tx.Run(ctx, func(ctx context.Context) error {
		if _, err := s.Create(ctx, "a"); err != nil { // want `txenqueue: \(\*service.NoteService\).Create, called inside the function passed to TxRunner.Run, enqueues a job`
			return err
		}
		return nil
	})
}

// A named function or method value passed to Run.
func (s *NoteService) indexInTx(ctx context.Context) error { // want indexInTx:"enqueues"
	return s.notify(ctx, domain.Note{})
}

func (s *NoteService) PassMethodValue(ctx context.Context) error {
	return s.tx.Run(ctx, s.indexInTx) // want `txenqueue: \(\*service.NoteService\).indexInTx is passed to TxRunner.Run but enqueues a job`
}

func indexAll(ctx context.Context) error { // want indexAll:"enqueues"
	return notify.NoteChanged(ctx, nil, domain.Note{})
}

func PassFunc(ctx context.Context, tx TxRunner) error {
	return tx.Run(ctx, indexAll) // want `txenqueue: service.indexAll is passed to TxRunner.Run but enqueues a job \(service.indexAll → notify.NoteChanged → notify.enqueuer.Enqueue\)`
}

// Fine: the closure built by notify.Later is stored, not run, inside Run,
// the helpers called inside Run do not enqueue, and Enqueue runs after Run.
func (s *NoteService) Fine(ctx context.Context, id uuid.UUID) error {
	var later func(context.Context) error
	err := s.tx.Run(ctx, func(ctx context.Context) error {
		n, err := s.repo.Get(ctx, id)
		if err != nil {
			return err
		}
		later = notify.Later(s.jobs, n)
		return s.repo.Update(ctx, n)
	})
	if err != nil {
		return err
	}
	return later(ctx)
}

// DropError discards the error of Enqueue: the job may silently never run.
// (errcheck reports a bare s.jobs.Enqueue(...) statement; `_ =` hides it
// from errcheck.)
func (s *NoteService) DropError(ctx context.Context, n domain.Note) { // want DropError:"enqueues"
	_ = s.jobs.Enqueue(ctx, domain.IndexNoteJob{NoteID: n.ID}) // want `txenqueue: the error of Enqueue is discarded`
	var err error
	if err = s.jobs.Enqueue(ctx, domain.IndexNoteJob{NoteID: n.ID}); err != nil {
		return // fine: checked
	}
}
