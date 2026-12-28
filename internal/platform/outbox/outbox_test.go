package outbox_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/samuka7abr/larica/internal/platform/outbox"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

func TestMessagesFollowTheTransaction(t *testing.T) {
	ctx := t.Context()
	pool := testenv.Pool(t, testenv.Database(t))
	// Running it again on every start must be harmless.
	for range 2 {
		if err := outbox.Migrate(ctx, pool); err != nil {
			t.Fatal(err)
		}
	}

	rolledBack := errors.New("rolled back")
	for _, want := range []error{rolledBack, nil} {
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			err := outbox.Write(ctx, tx,
				outbox.Message{EventID: uuid.New(), Topic: "orders", Key: "1", Payload: []byte("a")},
				outbox.Message{EventID: uuid.New(), Topic: "orders", Key: "1", Payload: []byte("b")})
			return errors.Join(err, want)
		})
		if !errors.Is(err, want) {
			t.Fatal(err)
		}
	}

	rows, err := pool.Query(ctx, "SELECT payload FROM outbox WHERE published_at IS NULL ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	payloads, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		t.Fatal(err)
	}
	if len(payloads) != 2 || string(payloads[0]) != "a" || string(payloads[1]) != "b" {
		t.Fatalf("got %q", payloads)
	}
}
