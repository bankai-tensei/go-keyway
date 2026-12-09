package pg

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/platform/pgretry"
)

func TestMapError(t *testing.T) {
	unique := &pgconn.PgError{Code: "23505", Message: "duplicate key"}
	serial := &pgconn.PgError{Code: "40001", Message: "could not serialize"}
	other := errors.New("connection reset")
	tests := []struct {
		name         string
		err          error
		wantIs       error
		wantNotIs    []error
		serializable bool
	}{
		{name: "nil", err: nil},
		{name: "no rows", err: pgx.ErrNoRows, wantIs: domain.ErrNotFound},
		{name: "unique violation", err: unique, wantIs: domain.ErrConflict},
		{name: "serialization failure is not a conflict", err: serial, wantNotIs: []error{domain.ErrConflict, domain.ErrNotFound}, serializable: true},
		{name: "other", err: other, wantIs: other, wantNotIs: []error{domain.ErrConflict, domain.ErrNotFound}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mapError("notes.op", tt.err)
			if tt.err == nil {
				if got != nil {
					t.Fatalf("mapError(nil) = %v", got)
				}
				return
			}
			if tt.wantIs != nil && !errors.Is(got, tt.wantIs) {
				t.Errorf("mapError = %v, want errors.Is %v", got, tt.wantIs)
			}
			for _, e := range tt.wantNotIs {
				if errors.Is(got, e) {
					t.Errorf("mapError = %v must not match %v", got, e)
				}
			}
			if pgretry.IsSerializationFailure(got) != tt.serializable {
				t.Errorf("IsSerializationFailure(%v) = %v, want %v", got, !tt.serializable, tt.serializable)
			}
		})
	}
}

func TestTxFromEmptyContext(t *testing.T) {
	if _, ok := txFrom(context.Background()); ok {
		t.Fatal("txFrom(Background) reported a transaction")
	}
}
