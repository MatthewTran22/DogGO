// Command dbsetup is the one-shot superuser step before the app starts
// (docs/adr/0003-non-superuser-database-role.md). With DATABASE_URL naming the
// Postgres superuser and DOGGO_APP_DB_PASSWORD set, it creates or updates the
// doggo_app role and makes it own schema public and every object in it. It
// does not migrate: the API does that at startup, as doggo_app. Safe to run
// on every deploy.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"

	"github.com/joho/godotenv"

	"watchemgo/db"
	"watchemgo/db/provision"
)

func main() {
	_ = godotenv.Load("../.env")
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
	log.Printf("dbsetup: %s is up to date and owns schema public", provision.Role)
}

func run(ctx context.Context) error {
	// Configuration errors fail before any waiting.
	password, err := provision.PasswordFromEnv()
	if err != nil {
		return fmt.Errorf("dbsetup: %w", err)
	}
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		return errors.New("dbsetup: DATABASE_URL is required (the Postgres superuser)")
	}
	if err := db.WaitForConnection(ctx, databaseURL); err != nil {
		return err
	}
	return provision.Bootstrap(ctx, databaseURL, password)
}
