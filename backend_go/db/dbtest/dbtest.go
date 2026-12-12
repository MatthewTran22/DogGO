// Package dbtest prepares a throwaway test database the way a deploy does:
// provision.Bootstrap as the superuser, then migrations as doggo_app. The code
// under test connects as doggo_app; the superuser in DATABASE_URL is used only
// to prepare the database and truncate tables. Only tests import it.
//
// Roles are per server, not per database, so Prepare resets doggo_app's
// password to Password: point tests at a throwaway PostgreSQL server, never
// one that also serves an app (see .claude/rules/gotchas.md).
package dbtest

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"watchemgo/db"
	"watchemgo/db/provision"
)

// Password is doggo_app's password on test servers.
const Password = "test-doggo_app"

// Prepare bootstraps the database superuserURL names, migrates it as
// doggo_app and returns doggo_app's URL for it.
func Prepare(ctx context.Context, superuserURL string) (appURL string, err error) {
	if err := provision.Bootstrap(ctx, superuserURL, Password); err != nil {
		return "", err
	}
	appURL, err = provision.RoleURL(superuserURL, Password)
	if err != nil {
		return "", err
	}
	if err := db.RunMigrations(appURL); err != nil {
		return "", err
	}
	return appURL, nil
}

// SuperuserURL returns DATABASE_URL (the test server's superuser), skipping
// the test when it is unset.
func SuperuserURL(t testing.TB) string {
	t.Helper()
	u := os.Getenv("DATABASE_URL")
	if u == "" {
		t.Skip("DATABASE_URL not set; skipping Postgres-backed test")
	}
	return u
}

// PrepareURL is Prepare for DATABASE_URL: it skips when that is unset and
// fails the test when the database is unavailable. It returns doggo_app's URL.
func PrepareURL(t testing.TB) string {
	t.Helper()
	appURL, err := Prepare(context.Background(), SuperuserURL(t))
	if err != nil {
		t.Fatalf("prepare test database: %v", err)
	}
	return appURL
}

// Open prepares the test database and returns a pool connected as doggo_app,
// for the code under test, and a superuser pool. Recovery state is cleared
// first, and fixture tables are truncated when the test ends.
func Open(t testing.TB) (app, admin *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	appURL := PrepareURL(t)
	admin, err := db.Connect(ctx, SuperuserURL(t))
	if err != nil {
		t.Fatalf("configured test database unavailable: %v", err)
	}
	t.Cleanup(admin.Close)
	if _, err := admin.Exec(ctx, "TRUNCATE monitoring_runtime, monitoring_gaps"); err != nil {
		t.Fatalf("truncate recovery state: %v", err)
	}
	app, err = db.Connect(ctx, appURL)
	if err != nil {
		t.Fatalf("connect as doggo_app: %v", err)
	}
	t.Cleanup(func() {
		app.Close()
		if _, err := admin.Exec(context.Background(), "TRUNCATE alert_history, monitors, user_providers, users CASCADE"); err != nil {
			t.Logf("cleanup truncate failed: %v", err)
		}
	})
	return app, admin
}
