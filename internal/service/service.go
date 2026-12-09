// Package service holds the business logic: one <Resource>Service per
// resource (in <resource>.go, next to the repository interface it needs),
// plus the few pieces every service shares (this file).
//
// A service owns everything a store must not decide: generating IDs,
// setting CreatedAt/UpdatedAt from the injected Clock, normalizing every
// time with domain.NormalizeTime, clamping list limits, preserving
// CreatedAt on update, and transaction boundaries (TxRunner). It knows
// nothing about HTTP, the generated API types, pgx or the AWS SDK
// (depguard enforces this), and the same service code runs on every store:
// only the injected repository and TxRunner differ.
package service

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
)

// TxRunner runs fn as one transaction. Repository calls made with the ctx
// passed to fn take part in it. fn may be called more than once (an
// optimistic-concurrency conflict is retried), so it must be idempotent:
// recompute its results on every call and do not enqueue jobs or call
// external services inside it; do that after Run returns.
//
// internal/repository/pg provides the Postgres implementation. A
// DynamoDB-backed service is wired with NoTx.
type TxRunner interface {
	Run(ctx context.Context, fn func(ctx context.Context) error) error
}

// NoTx is a TxRunner that just calls fn once with ctx. It provides NO
// atomicity and NO isolation: the repository calls inside fn run one by
// one, and another request can interleave between them. DynamoDB-backed
// services are wired with NoTx (DynamoDB transactions are limited to
// TransactWriteItems inside one repository). If a use case needs a real
// transaction across calls, store that resource in Postgres.
type NoTx struct{}

// Run calls fn(ctx).
func (NoTx) Run(ctx context.Context, fn func(ctx context.Context) error) error {
	return fn(ctx)
}

// Clock returns the current time. Services call it for CreatedAt and
// UpdatedAt and normalize the result; tests inject a fixed clock.
type Clock func() time.Time

// Now is the production Clock: the current time in UTC.
func Now() time.Time {
	return time.Now().UTC()
}

// IDGenerator returns a new entity ID. Tests inject a deterministic one.
type IDGenerator func() (uuid.UUID, error)

// NewID is the production IDGenerator: a UUIDv7, so IDs sort by creation
// time (lists are ordered by ID descending, newest first).
func NewID() (uuid.UUID, error) {
	return uuid.NewV7()
}

// listParams validates and normalizes p before it reaches a repository:
// Limit 0 (not given) becomes domain.DefaultLimit, and a Limit outside
// [1, domain.MaxLimit] is domain.ErrInvalidArgument. The cursor is passed
// through; the repository decodes it (domain.ErrInvalidCursor if malformed).
func listParams(p domain.ListParams) (domain.ListParams, error) {
	switch {
	case p.Limit == 0:
		p.Limit = domain.DefaultLimit
	case p.Limit < 1 || p.Limit > domain.MaxLimit:
		return domain.ListParams{}, domain.InvalidArgument(domain.FieldError{
			Field:   "limit",
			Message: fmt.Sprintf("must be between 1 and %d", domain.MaxLimit),
		})
	}
	return p, nil
}
