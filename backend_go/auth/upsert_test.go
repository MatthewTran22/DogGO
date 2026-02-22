package auth

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
)

// --- mock ---

type mockUserStore struct {
	findCalls     int
	findResults   []findResult
	createFn      func(ctx context.Context, params sqlc.CreateUserParams, provider, providerID string) (sqlc.User, error)
	cleanupCalled bool
	cleanupID     uuid.UUID
}

type findResult struct {
	user sqlc.User
	err  error
}

func (m *mockUserStore) FindUserByProvider(_ context.Context, _ sqlc.FindUserByProviderParams) (sqlc.User, error) {
	i := m.findCalls
	m.findCalls++
	if i < len(m.findResults) {
		return m.findResults[i].user, m.findResults[i].err
	}
	return sqlc.User{}, fmt.Errorf("unexpected FindUserByProvider call #%d", i)
}

func (m *mockUserStore) CreateUserTx(ctx context.Context, params sqlc.CreateUserParams, provider, providerID string) (sqlc.User, error) {
	return m.createFn(ctx, params, provider, providerID)
}

func (m *mockUserStore) CleanupOrphan(_ context.Context, id uuid.UUID) {
	m.cleanupCalled = true
	m.cleanupID = id
}

// --- helpers ---

var testOAuth = OAuthIdentity{
	Provider:   "github",
	ProviderID: "gh-123",
	Email:      "alice@example.com",
	Name:       "Alice",
	AvatarURL:  "https://avatar.io/alice",
}

func testUser(id uuid.UUID) sqlc.User {
	return sqlc.User{
		ID:        id,
		Email:     "alice@example.com",
		Name:      pgtype.Text{String: "Alice", Valid: true},
		AvatarUrl: pgtype.Text{String: "https://avatar.io/alice", Valid: true},
		CreatedAt: time.Now().UTC(),
	}
}

// --- tests ---

func TestUpsertUser_ExistingUser(t *testing.T) {
	existing := testUser(uuid.New())
	store := &mockUserStore{
		findResults: []findResult{
			{user: existing, err: nil},
		},
	}

	user, err := UpsertUser(context.Background(), store, testOAuth)

	require.NoError(t, err)
	assert.Equal(t, existing.ID, user.ID)
	assert.Equal(t, 1, store.findCalls, "should only call FindUserByProvider once")
	assert.False(t, store.cleanupCalled)
}

func TestUpsertUser_NewUser(t *testing.T) {
	createdID := uuid.New()
	created := testUser(createdID)
	store := &mockUserStore{
		findResults: []findResult{
			{err: pgx.ErrNoRows},      // first call: not found
			{user: created, err: nil}, // re-find after create: same user
		},
		createFn: func(_ context.Context, params sqlc.CreateUserParams, provider, providerID string) (sqlc.User, error) {
			assert.Equal(t, "alice@example.com", params.Email)
			assert.Equal(t, "Alice", params.Name.String)
			assert.True(t, params.Name.Valid)
			assert.Equal(t, "https://avatar.io/alice", params.AvatarUrl.String)
			assert.True(t, params.AvatarUrl.Valid)
			assert.Equal(t, "github", provider)
			assert.Equal(t, "gh-123", providerID)
			return created, nil
		},
	}

	user, err := UpsertUser(context.Background(), store, testOAuth)

	require.NoError(t, err)
	assert.Equal(t, createdID, user.ID)
	assert.Equal(t, 2, store.findCalls, "should call FindUserByProvider twice (initial + verify)")
	assert.False(t, store.cleanupCalled)
}

func TestUpsertUser_FindError(t *testing.T) {
	store := &mockUserStore{
		findResults: []findResult{
			{err: fmt.Errorf("connection refused")},
		},
	}

	_, err := UpsertUser(context.Background(), store, testOAuth)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "find user")
	assert.Contains(t, err.Error(), "connection refused")
}

func TestUpsertUser_CreateError(t *testing.T) {
	store := &mockUserStore{
		findResults: []findResult{
			{err: pgx.ErrNoRows},
		},
		createFn: func(context.Context, sqlc.CreateUserParams, string, string) (sqlc.User, error) {
			return sqlc.User{}, fmt.Errorf("unique violation")
		},
	}

	_, err := UpsertUser(context.Background(), store, testOAuth)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "create user")
	assert.Contains(t, err.Error(), "unique violation")
}

func TestUpsertUser_VerifyError(t *testing.T) {
	created := testUser(uuid.New())
	store := &mockUserStore{
		findResults: []findResult{
			{err: pgx.ErrNoRows},                  // initial: not found
			{err: fmt.Errorf("connection reset")}, // verify: fails
		},
		createFn: func(context.Context, sqlc.CreateUserParams, string, string) (sqlc.User, error) {
			return created, nil
		},
	}

	_, err := UpsertUser(context.Background(), store, testOAuth)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "verify user")
	assert.Contains(t, err.Error(), "connection reset")
}

func TestUpsertUser_RaceCondition(t *testing.T) {
	orphanID := uuid.New()
	winnerID := uuid.New()
	orphan := testUser(orphanID)
	winner := testUser(winnerID)

	store := &mockUserStore{
		findResults: []findResult{
			{err: pgx.ErrNoRows},      // initial: not found
			{user: winner, err: nil},  // verify: returns winner (different user)
		},
		createFn: func(context.Context, sqlc.CreateUserParams, string, string) (sqlc.User, error) {
			return orphan, nil // we created orphan, but winner owns the link
		},
	}

	user, err := UpsertUser(context.Background(), store, testOAuth)

	require.NoError(t, err)
	assert.Equal(t, winnerID, user.ID, "should return the winner, not the orphan")
	assert.True(t, store.cleanupCalled, "should clean up the orphan")
	assert.Equal(t, orphanID, store.cleanupID, "should clean up the orphan's ID")
}

func TestUpsertUser_EmptyNameAndAvatar(t *testing.T) {
	noNameOAuth := OAuthIdentity{
		Provider:   "google",
		ProviderID: "g-456",
		Email:      "bob@example.com",
		Name:       "",
		AvatarURL:  "",
	}

	createdID := uuid.New()
	created := sqlc.User{ID: createdID, Email: "bob@example.com", CreatedAt: time.Now().UTC()}
	store := &mockUserStore{
		findResults: []findResult{
			{err: pgx.ErrNoRows},
			{user: created, err: nil},
		},
		createFn: func(_ context.Context, params sqlc.CreateUserParams, _ string, _ string) (sqlc.User, error) {
			assert.False(t, params.Name.Valid, "empty name should have Valid=false")
			assert.False(t, params.AvatarUrl.Valid, "empty avatar should have Valid=false")
			return created, nil
		},
	}

	user, err := UpsertUser(context.Background(), store, noNameOAuth)

	require.NoError(t, err)
	assert.Equal(t, createdID, user.ID)
}
