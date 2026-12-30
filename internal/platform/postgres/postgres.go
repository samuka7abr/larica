// Package postgres opens connections and applies migrations.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

// Option changes how Open sets up the pool.
type Option func(*pgxpool.Config)

// AtLeast lets the pool grow to n connections, for a service that needs more
// than the default of max(4, CPUs).
func AtLeast(n int32) Option {
	return func(config *pgxpool.Config) { config.MaxConns = max(config.MaxConns, n) }
}

// Open connects to the database and checks that it answers. A pool_max_conns in
// the URL wins over the options.
func Open(ctx context.Context, url string, options ...Option) (*pgxpool.Pool, error) {
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	// pgxpool takes its own parameters out of what it parses.
	raw, err := pgconn.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	if _, chosen := raw.RuntimeParams["pool_max_conns"]; !chosen {
		for _, option := range options {
			option(config)
		}
	}
	config.AfterConnect = useUUIDs
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return pool, nil
}

// Migrate applies the pending migrations found in the "migrations" directory
// of files. Each set has its own version table, so a service can combine its
// tables with the ones from the platform. Instances starting together take
// turns.
func Migrate(ctx context.Context, pool *pgxpool.Pool, set string, files fs.FS) (err error) {
	dir, err := fs.Sub(files, "migrations")
	if err != nil {
		return fmt.Errorf("open %s migrations: %w", set, err)
	}
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return fmt.Errorf("create migration lock: %w", err)
	}
	db := stdlib.OpenDBFromPool(pool)
	defer func() { err = errors.Join(err, db.Close()) }()

	provider, err := goose.NewProvider(goose.DialectPostgres, db, dir,
		goose.WithTableName("goose_"+set), goose.WithSessionLocker(locker))
	if err != nil {
		return fmt.Errorf("load %s migrations: %w", set, err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("apply %s migrations: %w", set, err)
	}
	return nil
}
