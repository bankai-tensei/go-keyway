// Package service mirrors the real internal/service (NoteService.Update).
package service

import (
	"context"

	"github.com/google/uuid"
)

type TxRunner interface {
	Run(ctx context.Context, fn func(ctx context.Context) error) error
}

type Note struct {
	ID        uuid.UUID
	CreatedAt int64
}

type NoteRepository interface {
	Get(ctx context.Context, id uuid.UUID) (Note, error)
	Update(ctx context.Context, item Note) error
}

type NoteService struct {
	repo NoteRepository
	tx   TxRunner
	ctx  context.Context // a stored context (itself a smell)
}

// Update is the correct shape: the closure's parameter shadows the outer ctx.
func (s *NoteService) Update(ctx context.Context, id uuid.UUID, in Note) (Note, error) {
	var item Note
	err := s.tx.Run(ctx, func(ctx context.Context) error {
		cur, err := s.repo.Get(ctx, id)
		if err != nil {
			return err
		}
		item = in
		item.CreatedAt = cur.CreatedAt
		return s.repo.Update(ctx, item)
	})
	return item, err
}

// UpdateBad names the closure's parameter differently and keeps using the
// outer ctx: Get and Update run outside the transaction.
func (s *NoteService) UpdateBad(ctx context.Context, id uuid.UUID, in Note) (Note, error) {
	var item Note
	err := s.tx.Run(ctx, func(txCtx context.Context) error {
		cur, err := s.repo.Get(ctx, id) // want `^txctx: ctx is a context from outside the function passed to TxRunner.Run; use the closure's own ctx parameter: the transaction travels on it, and calls made with ctx run outside the transaction \(not rolled back, repeated on retry\) \(docs/agents/transactions.md\)$`
		if err != nil {
			return err
		}
		item = in
		item.CreatedAt = cur.CreatedAt
		return s.repo.Update(txCtx, item)
	})
	return item, err
}

// Blank and unnamed parameters cannot be used at all.
func (s *NoteService) Blank(ctx context.Context, id uuid.UUID) error {
	return s.tx.Run(ctx, func(_ context.Context) error {
		_, err := s.repo.Get(ctx, id) // want `txctx: ctx is a context from outside .*; name the closure's parameter ctx \(func\(ctx context.Context\) error\) and use it`
		return err
	})
}

func (s *NoteService) Unnamed(parent context.Context, id uuid.UUID) error {
	return s.tx.Run(parent, func(context.Context) error {
		_, err := s.repo.Get(parent, id) // want `txctx: parent is a context from outside .*; name the closure's parameter ctx`
		return err
	})
}

// Nested closures inside the function are inside it; a stored context
// field is from outside too.
func (s *NoteService) Nested(ctx context.Context, ids []uuid.UUID) error {
	return s.tx.Run(ctx, func(tctx context.Context) error {
		for _, id := range ids {
			get := func() error {
				_, err := s.repo.Get(ctx, id) // want `txctx: ctx is a context from outside`
				return err
			}
			if err := get(); err != nil {
				return err
			}
		}
		_, err := s.repo.Get(s.ctx, uuid.UUID{}) // want `txctx: ctx is a context from outside`
		return err
	})
}

// Contexts derived inside the function from its parameter are fine; so is
// a nested Run that uses its own parameter.
func (s *NoteService) Derived(ctx context.Context, id uuid.UUID) error {
	return s.tx.Run(ctx, func(ctx context.Context) error {
		inner, cancel := context.WithCancel(ctx)
		defer cancel()
		return s.tx.Run(inner, func(ctx context.Context) error {
			_, err := s.repo.Get(ctx, id)
			return err
		})
	})
}

// A nested Run whose closure uses the enclosing closure's ctx: reported
// once, by the inner Run.
func (s *NoteService) NestedOuter(ctx context.Context, id uuid.UUID) error {
	return s.tx.Run(ctx, func(ctx context.Context) error {
		return s.tx.Run(ctx, func(inner context.Context) error {
			_, err := s.repo.Get(ctx, id) // want `txctx: ctx is a context from outside`
			return err
		})
	})
}

// Other functions that take a closure are not checked.
func (s *NoteService) NotRun(ctx context.Context, id uuid.UUID, each func(func(context.Context) error) error) error {
	return each(func(context.Context) error {
		_, err := s.repo.Get(ctx, id)
		return err
	})
}
