package invariants

import (
	"context"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// One snapshot for all the queries of a database, which cannot write.
var readOnly = pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}

// readOrders returns the status of each order to judge.
func (c *Checker) readOrders(ctx context.Context, report *Report, options Options) (map[string]string, error) {
	accepted := make([]string, len(options.Accepted))
	for i, id := range options.Accepted {
		accepted[i] = id.String()
	}
	orders := map[string]string{}
	err := read(ctx, c.orders, func(tx pgx.Tx) error {
		var id, status string
		rows, err := tx.Query(ctx, "SELECT id::text, status FROM orders WHERE created_at >= $1 OR id = ANY($2::uuid[])",
			options.Since, accepted)
		if err != nil {
			return err
		}
		if _, err := pgx.ForEachRow(rows, []any{&id, &status}, func() error {
			orders[id] = status
			return nil
		}); err != nil {
			return err
		}
		return readOutbox(ctx, tx, report, "Order")
	})
	return orders, err
}

// readPayments asks the simulated provider, which is who moves the money, what
// it did for those orders.
func (c *Checker) readPayments(ctx context.Context, report *Report, orders map[string]string) (map[string]money, error) {
	ids := slices.Collect(maps.Keys(orders))
	found := map[string]money{}
	err := read(ctx, c.payments, func(tx pgx.Tx) error {
		var id, kind string
		var count int
		rows, err := tx.Query(ctx, "SELECT order_id::text FROM payments WHERE order_id = ANY($1::uuid[])", ids)
		if err != nil {
			return err
		}
		if _, err := pgx.ForEachRow(rows, []any{&id}, func() error {
			found[id] = money{known: true}
			return nil
		}); err != nil {
			return err
		}

		// The key is "charge:<order_id>". Anything after the ID still counts
		// as money taken for that order.
		rows, err = tx.Query(ctx, `
			SELECT order_id, kind, count(*) FROM (
				SELECT split_part(idempotency_key, ':', 1) AS kind,
				       split_part(idempotency_key, ':', 2) AS order_id
				FROM simulated_provider_operations WHERE approved
			) AS operations
			WHERE order_id = ANY($1::text[])
			GROUP BY order_id, kind`, ids)
		if err != nil {
			return err
		}
		if _, err := pgx.ForEachRow(rows, []any{&id, &kind, &count}, func() error {
			m := found[id]
			switch kind {
			case "charge":
				m.charges = count
			case "refund":
				m.refunds = count
			}
			found[id] = m
			return nil
		}); err != nil {
			return err
		}
		return readOutbox(ctx, tx, report, "Payment")
	})
	return found, err
}

func readOutbox(ctx context.Context, tx pgx.Tx, report *Report, service string) error {
	var key, topic, eventID string
	rows, err := tx.Query(ctx, "SELECT key, topic, event_id::text FROM outbox WHERE published_at IS NULL")
	if err != nil {
		return err
	}
	_, err = pgx.ForEachRow(rows, []any{&key, &topic, &eventID}, func() error {
		report.add(key, "event %s for topic %s not published by %s", eventID, topic, service)
		return nil
	})
	return err
}

func read(ctx context.Context, pool *pgxpool.Pool, query func(pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, pool, readOnly, query)
}
