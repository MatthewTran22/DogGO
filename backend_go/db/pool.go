package db

import (
	"context"
	"fmt"
	"io/fs"
	"log"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// migrationFileRE matches filenames like "000009_alert_queue_and_trigger.up.sql"
// and captures the leading numeric version.
var migrationFileRE = regexp.MustCompile(`^(\d+)_.+\.up\.sql$`)

// latestMigrationVersion scans the embedded migrations directory and returns
// the highest version number found. This avoids hardcoding a table name that
// is tied to a specific migration.
func latestMigrationVersion() (uint, error) {
	entries, err := fs.ReadDir(migrations, "migrations")
	if err != nil {
		return 0, fmt.Errorf("read migrations dir: %w", err)
	}

	var latest uint
	for _, e := range entries {
		if m := migrationFileRE.FindStringSubmatch(e.Name()); m != nil {
			v, err := strconv.ParseUint(m[1], 10, 32)
			if err != nil {
				continue
			}
			if uint(v) > latest {
				latest = uint(v)
			}
		}
	}
	if latest == 0 {
		return 0, fmt.Errorf("no migration files found")
	}
	return latest, nil
}

// Connect creates a pgxpool.Pool from the given database URL, pings to verify
// connectivity, and returns the pool.
func Connect(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database URL: %w", err)
	}

	config.MaxConns = 25
	config.MinConns = 2
	config.MaxConnLifetime = 30 * time.Minute
	config.MaxConnIdleTime = 5 * time.Minute
	config.HealthCheckPeriod = 30 * time.Second
	if v := os.Getenv("DB_MAX_CONNS"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 32); err == nil && n > 0 {
			config.MaxConns = int32(n)
		}
	}

	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	return pool, nil
}

// WaitForReady polls until the database schema is fully migrated by checking
// the schema_migrations table (managed by golang-migrate) for the latest
// embedded migration version with dirty=false. This allows worker processes
// to wait for the main app to finish running migrations instead of running
// migrations themselves.
func WaitForReady(ctx context.Context, pool *pgxpool.Pool, timeout time.Duration) error {
	want, err := latestMigrationVersion()
	if err != nil {
		return fmt.Errorf("determine latest migration version: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	const query = `SELECT version, dirty FROM schema_migrations LIMIT 1`

	for {
		var version uint
		var dirty bool
		err := pool.QueryRow(ctx, query).Scan(&version, &dirty)
		if err == nil && version >= want && !dirty {
			return nil
		}

		switch {
		case err != nil:
			log.Printf("db: schema not ready, waiting for migrations to version %d... (%v)", want, err)
		case dirty:
			log.Printf("db: migration %d is dirty, waiting for completion...", version)
		default:
			log.Printf("db: schema at version %d, waiting for version %d...", version, want)
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("timed out waiting for schema migration version %d: %w", want, ctx.Err())
		case <-ticker.C:
		}
	}
}
