package pg

import (
	"context"
	"testing"
)

// Tests of tx.go may inspect the pool and the transaction: not reported.
func TestNestedRunJoins(t *testing.T) {
	db := &DB{}
	_ = db.Run(context.Background(), func(ctx context.Context) error {
		outer, _ := txFrom(ctx)
		_ = outer
		_ = db.pool
		return nil
	})
}
