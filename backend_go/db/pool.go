package db

import (
	"context"
	"fmt"
	"io/fs"
	"log"
	"net"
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

// Connection durability settings. Without them a connection attempt to an
// unreachable host waits for the OS (minutes), a ping to a hung server never
// returns, and a connection that dies while in use goes unnoticed for minutes.
const (
	// Used unless the URL sets connect_timeout.
	defaultConnectTimeout = 3 * time.Second
	// pgx pings connections idle for over 1 s before handing them out; this
	// bounds that ping.
	pingTimeout = 2 * time.Second
	// TCP keepalive: probe after 10 s idle, every 5 s, give up after 3 missed
	// probes, so a dead connection is detected in about 25 s.
	keepAliveIdle     = 10 * time.Second
	keepAliveInterval = 5 * time.Second
	keepAliveCount    = 3
)

// poolConfig parses the URL and applies DogGO's pool and durability settings.
func poolConfig(databaseURL string) (*pgxpool.Config, error) {
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database URL: %w", err)
	}

	if config.ConnConfig.ConnectTimeout == 0 {
		config.ConnConfig.ConnectTimeout = defaultConnectTimeout
	}
	dialer := &net.Dialer{
		Timeout: config.ConnConfig.ConnectTimeout,
		KeepAliveConfig: net.KeepAliveConfig{
			Enable:   true,
			Idle:     keepAliveIdle,
			Interval: keepAliveInterval,
			Count:    keepAliveCount,
		},
	}
	config.ConnConfig.DialFunc = dialer.DialContext
	config.PingTimeout = pingTimeout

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

	return config, nil
}

// Connect creates a pgxpool.Pool from the given database URL, pings to verify
// connectivity, and returns the pool.
func Connect(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	config, err := poolConfig(databaseURL)
	if err != nil {
		return nil, err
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
// migrations themselves. A newer version also counts as ready (schemaReady),
// so an older image rolled back onto a newer schema still starts.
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
		if err == nil && schemaReady(version, want, dirty) {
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
