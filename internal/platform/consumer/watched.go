package consumer

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// watched is the transaction a handler receives. It remembers whether the
// handler reached the database through it, which it has to in order to have any
// effect (see Handler). Every method of pgx.Tx that reaches the database is
// here, apart from Commit and Rollback, which belong to the consumer.
type watched struct {
	pgx.Tx
	used bool
}

func (w *watched) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	w.used = true
	return w.Tx.Exec(ctx, sql, args...)
}

func (w *watched) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	w.used = true
	return w.Tx.Query(ctx, sql, args...)
}

func (w *watched) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	w.used = true
	return w.Tx.QueryRow(ctx, sql, args...)
}

func (w *watched) Begin(ctx context.Context) (pgx.Tx, error) {
	w.used = true
	return w.Tx.Begin(ctx)
}

func (w *watched) CopyFrom(ctx context.Context, table pgx.Identifier, columns []string, source pgx.CopyFromSource) (int64, error) {
	w.used = true
	return w.Tx.CopyFrom(ctx, table, columns, source)
}

func (w *watched) SendBatch(ctx context.Context, batch *pgx.Batch) pgx.BatchResults {
	w.used = true
	return w.Tx.SendBatch(ctx, batch)
}

func (w *watched) Prepare(ctx context.Context, name, sql string) (*pgconn.StatementDescription, error) {
	w.used = true
	return w.Tx.Prepare(ctx, name, sql)
}

func (w *watched) LargeObjects() pgx.LargeObjects {
	w.used = true
	return w.Tx.LargeObjects()
}

func (w *watched) Conn() *pgx.Conn {
	w.used = true
	return w.Tx.Conn()
}
