// Package provision is the superuser-only database step (cmd/dbsetup, and the
// test fixtures in db/dbtest): it creates the doggo_app role, sets its
// password and makes it own schema public. The API and worker binaries never
// import it; they only connect as doggo_app.
//
// See docs/adr/0003-non-superuser-database-role.md.
package provision

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	// Role is the one non-superuser role every DogGO process connects as. It
	// owns schema public and every object in it, so the API can migrate.
	Role = "doggo_app"
	// PasswordEnv holds Role's login password.
	PasswordEnv = "DOGGO_APP_DB_PASSWORD"
	// attributes are re-applied on every bootstrap, so drift is corrected.
	attributes = "LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS"
)

// Passwords are pasted into DATABASE_URLs by Docker Compose and the deploy
// workflow, so they must not need URL escaping or shell quoting.
var passwordRE = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)

// ValidatePassword reports whether password can be used for Role. The error
// never contains the password.
func ValidatePassword(password string) error {
	switch {
	case password == "":
		return errors.New(PasswordEnv + " is required")
	case !passwordRE.MatchString(password):
		return errors.New(PasswordEnv + " may contain only letters, digits and . _ ~ - (it is placed in a URL; generate one with `openssl rand -hex 32`)")
	}
	return nil
}

// PasswordFromEnv reads and validates PasswordEnv. There is no fallback.
func PasswordFromEnv() (string, error) {
	password := os.Getenv(PasswordEnv)
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	return password, nil
}

// connectTimeout bounds Bootstrap's connection unless the URL sets
// connect_timeout. dbsetup has already waited for the database to accept
// connections.
const connectTimeout = 10 * time.Second

// lockTimeout bounds each wait for a table lock while ownership moves. Only
// the first bootstrap of an existing database changes owners (and so locks
// tables); later runs find nothing to move.
const lockTimeout = "30s"

// bootstrapLock serialises concurrent bootstraps (role creation is not
// idempotent under a race).
const bootstrapLock = 87023146

// ownershipSQL hands schema public and everything in it to Role.
//
//go:embed bootstrap.sql
var ownershipSQL string

// Bootstrap prepares a database for the non-superuser role. Run it as the
// bootstrap superuser (POSTGRES_USER) before the processes start, on every
// deploy: it creates Role if missing, (re)applies its attributes and
// password, and makes it own schema public and every object in it. It does
// not migrate; the API does that at startup, as Role. One transaction: it
// either all happens or nothing does.
//
// The password is hashed (SCRAM-SHA-256) before it is sent, so the plain text
// reaches neither the server nor its statement log.
func Bootstrap(ctx context.Context, superuserURL, password string) error {
	if err := ValidatePassword(password); err != nil {
		return fmt.Errorf("bootstrap: %w", err)
	}
	cfg, err := pgx.ParseConfig(superuserURL)
	if err != nil {
		return errors.New("bootstrap: parse database URL: invalid URL")
	}
	if cfg.ConnectTimeout == 0 {
		cfg.ConnectTimeout = connectTimeout
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return fmt.Errorf("bootstrap: connect: %w", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("bootstrap: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", int64(bootstrapLock)); err != nil {
		return fmt.Errorf("bootstrap: lock: %w", err)
	}
	var super bool
	if err := tx.QueryRow(ctx, "SELECT rolsuper FROM pg_roles WHERE rolname = current_user").Scan(&super); err != nil {
		return fmt.Errorf("bootstrap: check current role: %w", err)
	}
	if !super {
		return errors.New("bootstrap: DATABASE_URL must name the bootstrap superuser (POSTGRES_USER)")
	}
	if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '"+lockTimeout+"'"); err != nil {
		return fmt.Errorf("bootstrap: set lock_timeout: %w", err)
	}
	if err := ensureRole(ctx, tx, password); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, ownershipSQL); err != nil {
		return fmt.Errorf("bootstrap: transfer ownership to %s: %w", Role, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("bootstrap: commit: %w", err)
	}
	return nil
}

func ensureRole(ctx context.Context, tx pgx.Tx, password string) error {
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)", Role).Scan(&exists); err != nil {
		return fmt.Errorf("bootstrap: look up role %s: %w", Role, err)
	}
	if !exists {
		if _, err := tx.Exec(ctx, "CREATE ROLE "+pgx.Identifier{Role}.Sanitize()); err != nil {
			return fmt.Errorf("bootstrap: create role %s: %w", Role, err)
		}
	}
	verifier, err := scramSHA256Verifier(password)
	if err != nil {
		return fmt.Errorf("bootstrap: hash password for %s: %w", Role, err)
	}
	// Utility statements take no bind parameters, so the server quotes the
	// verifier into the statement (format %L) instead of Go.
	var stmt string
	if err := tx.QueryRow(ctx, "SELECT format('ALTER ROLE %I WITH "+attributes+" PASSWORD %L', $1::text, $2::text)",
		Role, verifier).Scan(&stmt); err != nil {
		return fmt.Errorf("bootstrap: build ALTER ROLE for %s: %w", Role, err)
	}
	if _, err := tx.Exec(ctx, stmt); err != nil {
		return fmt.Errorf("bootstrap: alter role %s: %w", Role, err)
	}
	return nil
}

// scramSHA256Verifier returns the SCRAM-SHA-256 verifier PostgreSQL stores
// for password (RFC 5802/7677; the same format psql's \password sends).
// Passwords are restricted to ASCII, for which SASLprep changes nothing.
func scramSHA256Verifier(password string) (string, error) {
	const iterations = 4096
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	salted, err := pbkdf2.Key(sha256.New, password, salt, iterations, sha256.Size)
	if err != nil {
		return "", err
	}
	mac := func(key []byte, msg string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(msg))
		return h.Sum(nil)
	}
	stored := sha256.Sum256(mac(salted, "Client Key"))
	server := mac(salted, "Server Key")
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", iterations, b64(salt), b64(stored[:]), b64(server)), nil
}

// RoleURL returns base (a database URL) with Role and password as its user;
// host, database and parameters are unchanged. The error never echoes the URL.
func RoleURL(base, password string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", errors.New("parse database URL: invalid URL")
	}
	u.User = url.UserPassword(Role, password)
	return u.String(), nil
}
