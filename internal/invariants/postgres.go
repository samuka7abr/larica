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
		// What Payment recorded, and what the provider approved. Its key is
		// "charge:<order_id>", and anything after the ID still counts as money
		// moved for that order.
		var id, kind string
		var count int
		rows, err := tx.Query(ctx, `
			SELECT order_id::text, 'payment', 1 FROM payments WHERE order_id::text = ANY($1)
			UNION ALL
			SELECT split_part(idempotency_key, ':', 2), split_part(idempotency_key, ':', 1), count(*)
			FROM simulated_provider_operations
			WHERE approved AND split_part(idempotency_key, ':', 2) = ANY($1)
			GROUP BY 1, 2`, ids)
		if err != nil {
			return err
		}
		if _, err := pgx.ForEachRow(rows, []any{&id, &kind, &count}, func() error {
			m := found[id]
			switch kind {
			case "payment":
				m.known = true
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
