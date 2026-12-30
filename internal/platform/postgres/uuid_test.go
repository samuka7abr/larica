package postgres_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/samuka7abr/larica/internal/platform/postgres"
	"github.com/samuka7abr/larica/internal/platform/testenv"
)

func TestUUIDsRoundTrip(t *testing.T) {
	t.Parallel()
	pool, err := postgres.Open(t.Context(), testenv.Database(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	id, other := uuid.Must(uuid.NewV7()), uuid.New()
	var got uuid.UUID
	var set, unset *uuid.UUID
	err = pool.QueryRow(t.Context(), "SELECT $1::uuid, $2::uuid, $3::uuid", id, &other, (*uuid.UUID)(nil)).Scan(&got, &set, &unset)
	if err != nil {
		t.Fatal(err)
	}
	if got != id || set == nil || *set != other || unset != nil {
		t.Fatalf("got %v, %v, %v", got, set, unset)
	}
	var found int
	err = pool.QueryRow(t.Context(), "SELECT count(*) FROM unnest($1::uuid[]) u WHERE u = $2::uuid", []uuid.UUID{id, other}, id.String()).Scan(&found)
	if err != nil || found != 1 {
		t.Fatalf("got %d, %v", found, err)
	}
	// NULL leaves a value as it was, as uuid.UUID does by itself.
	if err := pool.QueryRow(t.Context(), "SELECT NULL::uuid").Scan(&got); err != nil || got != id {
		t.Fatalf("got %v, %v", got, err)
	}
}

// pgx does not know google/uuid: left alone, it fails to encode one in binary,
// formats an error and only then tries again as text, for every parameter.
func TestUUIDsAreSentAsTheyAre(t *testing.T) {
	pool, err := postgres.Open(t.Context(), testenv.Database(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()

	types := conn.Conn().TypeMap()
	var id any = uuid.New()
	buf := make([]byte, 0, 16)
	allocations := testing.AllocsPerRun(100, func() {
		if _, err := types.Encode(pgtype.UUIDOID, pgtype.BinaryFormatCode, id, buf); err != nil {
			t.Fatal(err)
		}
	})
	if allocations > 0 {
		t.Errorf("%v allocations to encode a UUID", allocations)
	}
}
