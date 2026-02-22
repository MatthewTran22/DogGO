package auth

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"watchemgo/db/sqlc"
)

// UserStore defines the database operations needed for the OAuth user upsert flow.
// The real implementation wraps a *pgxpool.Pool (see pgUserStore in main.go).
type UserStore interface {
	FindUserByProvider(ctx context.Context, arg sqlc.FindUserByProviderParams) (sqlc.User, error)
	CreateUserTx(ctx context.Context, params sqlc.CreateUserParams, provider, providerID string) (sqlc.User, error)
	CleanupOrphan(ctx context.Context, id uuid.UUID)
}

// OAuthIdentity holds the fields from an OAuth provider needed to upsert a user.
type OAuthIdentity struct {
	Provider   string
	ProviderID string
	Email      string
	Name       string
	AvatarURL  string
}

// UpsertUser finds an existing user by OAuth provider or creates a new one.
// It handles a potential race condition where concurrent callbacks for the same
// provider identity both attempt to create a user.
func UpsertUser(ctx context.Context, store UserStore, id OAuthIdentity) (sqlc.User, error) {
	findParams := sqlc.FindUserByProviderParams{
		Provider:   id.Provider,
		ProviderID: id.ProviderID,
	}

	// Try to find existing user.
	user, err := store.FindUserByProvider(ctx, findParams)
	if err == nil {
		return user, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return sqlc.User{}, fmt.Errorf("find user: %w", err)
	}

	// New user — create and link provider in a transaction.
	created, err := store.CreateUserTx(ctx, sqlc.CreateUserParams{
		Email:     id.Email,
		Name:      pgtype.Text{String: id.Name, Valid: id.Name != ""},
		AvatarUrl: pgtype.Text{String: id.AvatarURL, Valid: id.AvatarURL != ""},
	}, id.Provider, id.ProviderID)
	if err != nil {
		return sqlc.User{}, fmt.Errorf("create user: %w", err)
	}

	// Race guard: re-find to verify we own the provider link.
	// If two callbacks raced, LinkProvider's ON CONFLICT DO NOTHING means the
	// loser's link was silently dropped. Re-finding ensures we return the user
	// that actually owns the provider link.
	verified, err := store.FindUserByProvider(ctx, findParams)
	if err != nil {
		return sqlc.User{}, fmt.Errorf("verify user: %w", err)
	}

	// Clean up the orphaned user if the race created a duplicate.
	if verified.ID != created.ID {
		store.CleanupOrphan(ctx, created.ID)
	}

	return verified, nil
}
