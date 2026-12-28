package testenv_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/samuka7abr/larica/internal/platform/testenv"
)

const insufficientPrivilege = "42501"

func TestDatabaseIsolation(t *testing.T) {
	ctx := t.Context()
	services := []string{"order", "payment", "restaurant", "delivery"}

	pg, err := testenv.StartPostgres(ctx, services...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })

	for _, user := range services {
		for _, database := range append([]string{"postgres", "template1"}, services...) {
			t.Run(user+" connects to "+database, func(t *testing.T) {
				conn, err := pgx.Connect(ctx, pg.URL(user, database))
				if err == nil {
					defer func() { _ = conn.Close(ctx) }()
				}

				if user == database {
					if err != nil {
						t.Fatalf("own database refused: %v", err)
					}
					if _, err := conn.Exec(ctx, "CREATE TABLE probe (id int)"); err != nil {
						t.Fatalf("cannot create a table in its own database: %v", err)
					}
					return
				}

				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != insufficientPrivilege {
					t.Fatalf("got %v, want SQLSTATE %s", err, insufficientPrivilege)
				}
			})
		}
	}
}
