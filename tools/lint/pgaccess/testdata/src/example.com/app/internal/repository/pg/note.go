package pg

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type NoteRepository struct {
	db *DB
}

// Get is the correct shape: through r.db.do with the Querier it is given.
func (r *NoteRepository) Get(ctx context.Context, id uuid.UUID) (string, error) {
	var title string
	err := r.db.do(ctx, "notes.get", func(q Querier) error {
		return q.QueryRow(ctx, `SELECT title FROM notes WHERE id = $1`, id).Scan(&title)
	})
	return title, err
}

// Count bypasses do and uses the pool: outside the caller's transaction,
// no retry, no error mapping.
func (r *NoteRepository) Count(ctx context.Context) (int64, error) {
	var n int64
	err := r.db.pool.QueryRow(ctx, `SELECT count(*) FROM notes`).Scan(&n) // want `^pgaccess: pool \(pgxpool.Pool\) used outside tx.go: repository methods reach the database only through r.db.do / r.db.doAffecting, which join the transaction on ctx, retry SQLSTATE 40001 and map errors to domain errors \(docs/agents/transactions.md\)$`
	return n, err
}

// InTx reaches for the transaction itself.
func (r *NoteRepository) InTx(ctx context.Context) error {
	tx, ok := txFrom(ctx) // want `pgaccess: tx \(pgx.Tx\) used outside tx.go`
	if !ok {
		return nil
	}
	_, err := tx.Query(ctx, `SELECT 1`) // want `pgaccess: tx \(pgx.Tx\) used outside tx.go`
	return err
}

// A repository holding its own pool.
type rawRepo struct {
	pool *pgxpool.Pool // want `pgaccess: pool \(pgxpool.Pool\) used outside tx.go` `pgaccess: Pool \(pgxpool.Pool\) used outside tx.go`
}

func (r rawRepo) conn(ctx context.Context) (*pgx.Conn, error) { // want `pgaccess: Conn \(pgx.Conn\) used outside tx.go`
	return nil, nil
}

// pgx's error values and row types are fine outside tx.go.
var _ = pgx.ErrNoRows

func scan(row pgx.Row) error { return row.Scan() }
