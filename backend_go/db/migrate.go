package db

import (
	"embed"
	"errors"
	"fmt"
	"log"
	"net/url"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

//go:embed migrations/*.sql
var migrations embed.FS

// schemaReady is the one readiness rule, shared by RunMigrations and
// WaitForReady: the schema is at or past want and no migration is half-done.
func schemaReady(version, want uint, dirty bool) bool {
	return version >= want && !dirty
}

// RunMigrations applies all pending migrations to the database at the given
// URL. A database already at or past this binary's newest migration is left
// alone, matching WaitForReady, so an image rolled back onto a newer schema
// does not fail on migrations it doesn't know. A dirty database is an error.
func RunMigrations(databaseURL string) error {
	want, err := latestMigrationVersion()
	if err != nil {
		return err
	}
	source, err := iofs.New(migrations, "migrations")
	if err != nil {
		return fmt.Errorf("create migration source: %w", err)
	}

	// golang-migrate's pgx/v5 driver registers as "pgx5", not "postgres".
	// Parse properly to handle both postgres:// and postgresql:// schemes.
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		// url.Parse's error quotes the URL, and so its password.
		return errors.New("parse database URL: invalid URL")
	}
	parsed.Scheme = "pgx5"

	m, err := migrate.NewWithSourceInstance("iofs", source, parsed.String())
	if err != nil {
		return fmt.Errorf("create migrate instance: %w", err)
	}
	defer func() {
		srcErr, dbErr := m.Close()
		if srcErr != nil {
			log.Printf("migrate: source close error: %v", srcErr)
		}
		if dbErr != nil {
			log.Printf("migrate: database close error: %v", dbErr)
		}
	}()

	current, dirty, err := m.Version()
	switch {
	case errors.Is(err, migrate.ErrNilVersion):
		// Empty database: apply everything.
	case err != nil:
		return fmt.Errorf("read schema version: %w", err)
	case schemaReady(current, want, dirty):
		if current > want {
			log.Printf("migrate: schema version %d is newer than this image's %d; nothing to do", current, want)
		}
		return nil
	case dirty:
		return fmt.Errorf("schema version %d is dirty: a migration failed part-way and needs fixing by hand", current)
	}

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("run migrations: %w", err)
	}
	return nil
}
