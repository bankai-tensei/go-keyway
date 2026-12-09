// Package pg under a renamed module, after tx.go was reshaped so that DB no
// longer holds the pool: the analyzer must fail loudly instead of passing.
package pg

import "github.com/jackc/pgx/v5/pgxpool"

type Store struct {
	pool *pgxpool.Pool
}
