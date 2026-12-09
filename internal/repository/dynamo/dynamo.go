// Package dynamo implements the service layer's repository interfaces on
// DynamoDB, one file per resource (<resource>.go), each a thin wrapper over
// the generated table code in internal/gen/dynamo. This file holds what
// every DynamoDB repository shares; keep resource-specific code out of it.
//
// Semantics (the contract in internal/repository/contracttest):
//   - Get is a strongly consistent read.
//   - Create / Update / Delete are conditional writes; their sentinel
//     errors become domain.ErrConflict / domain.ErrNotFound here.
//   - List reads the table's "list" GSI (constant partition key, sort key
//     id) and is eventually consistent; a cursor is a keyset position.
//   - Transactions are limited to TransactWriteItems on one table (the
//     generated <Table>.Transact). Operations that must span resources
//     belong on pg.
package dynamo

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/platform/ddb"
)

// mapErr converts the runtime's sentinel errors into domain errors and
// adds what was being done. Other errors are wrapped unchanged.
func mapErr(op string, id uuid.UUID, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ddb.ErrItemExists):
		return fmt.Errorf("dynamo: %s %s: %w: %w", op, id, domain.ErrConflict, err)
	case errors.Is(err, ddb.ErrItemNotFound):
		return fmt.Errorf("dynamo: %s %s: %w: %w", op, id, domain.ErrNotFound, err)
	default:
		return fmt.Errorf("dynamo: %s %s: %w", op, id, err)
	}
}

// listQuery reads up to limit items of a "list" index in descending ID
// order, strictly below after when it is non-nil (the generated
// Query<Index> with After and Limit).
type listQuery[I any] func(ctx context.Context, after *uuid.UUID, limit int) ([]I, error)

// list returns one page of a list: it decodes the cursor, fetches
// Limit+1 items below it (the query returns exactly that many when they
// exist) and lets domain.NewPage decide NextCursor.
func list[T, I any](ctx context.Context, op string, p domain.ListParams, query listQuery[I], toDomain func(I) T, id func(T) uuid.UUID) (domain.Page[T], error) {
	after, ok, err := p.After()
	if err != nil {
		return domain.Page[T]{}, fmt.Errorf("dynamo: %s: %w", op, err)
	}
	var afterP *uuid.UUID
	if ok {
		afterP = &after
	}
	items, err := query(ctx, afterP, p.Limit+1)
	if err != nil {
		return domain.Page[T]{}, fmt.Errorf("dynamo: %s: %w", op, err)
	}
	fetched := make([]T, len(items))
	for i, it := range items {
		fetched[i] = toDomain(it)
	}
	return domain.NewPage(fetched, p.Limit, id), nil
}
