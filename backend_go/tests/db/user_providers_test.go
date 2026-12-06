package dbtests

import (
	"context"
	"sort"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
)

func linkProvider(t *testing.T, q *sqlc.Queries, p sqlc.LinkProviderParams) {
	t.Helper()
	require.NoError(t, q.LinkProvider(context.Background(), p))
}

func text(s string) pgtype.Text { return pgtype.Text{String: s, Valid: true} }

func providerNames(t *testing.T, q *sqlc.Queries, p sqlc.User) []string {
	t.Helper()
	rows, err := q.GetProvidersByUserID(context.Background(), p.ID)
	require.NoError(t, err)
	names := make([]string, 0, len(rows))
	for _, r := range rows {
		names = append(names, r.Provider)
	}
	sort.Strings(names)
	return names
}

func TestUnlinkProvider_RemovesWhenOthersRemain(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "unlink@example.com")
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: user.ID, Provider: "google", ProviderID: "g-1"})
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: user.ID, Provider: "github", ProviderID: "gh-1"})
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: user.ID, Provider: "discord", ProviderID: "d-1"})

	res, err := q.UnlinkProvider(ctx, sqlc.UnlinkProviderParams{UserID: user.ID, Provider: "github"})
	require.NoError(t, err)
	assert.Equal(t, int64(1), res.RowsAffected())
	assert.Equal(t, []string{"discord", "google"}, providerNames(t, q, user))

	// The unlinked identity no longer resolves to the user.
	_, err = q.FindUserByProvider(ctx, sqlc.FindUserByProviderParams{Provider: "github", ProviderID: "gh-1"})
	assert.ErrorIs(t, err, pgx.ErrNoRows)

	// Unlinking a provider that isn't linked: 0 rows, others untouched.
	res, err = q.UnlinkProvider(ctx, sqlc.UnlinkProviderParams{UserID: user.ID, Provider: "github"})
	require.NoError(t, err)
	assert.Equal(t, int64(0), res.RowsAffected())
	assert.Equal(t, []string{"discord", "google"}, providerNames(t, q, user))
}

func TestUnlinkProvider_LastProviderGuard(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "unlink-last@example.com")
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: user.ID, Provider: "google", ProviderID: "g-last"})
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: user.ID, Provider: "github", ProviderID: "gh-last"})

	res, err := q.UnlinkProvider(ctx, sqlc.UnlinkProviderParams{UserID: user.ID, Provider: "google"})
	require.NoError(t, err)
	require.Equal(t, int64(1), res.RowsAffected())

	// github is now the only provider: the guard refuses with 0 rows.
	res, err = q.UnlinkProvider(ctx, sqlc.UnlinkProviderParams{UserID: user.ID, Provider: "github"})
	require.NoError(t, err)
	assert.Equal(t, int64(0), res.RowsAffected())
	assert.Equal(t, []string{"github"}, providerNames(t, q, user))

	found, err := q.FindUserByProvider(ctx, sqlc.FindUserByProviderParams{Provider: "github", ProviderID: "gh-last"})
	require.NoError(t, err)
	assert.Equal(t, user.ID, found.ID)
}

func TestUnlinkProvider_GuardCountsOnlyOwnProviders(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	alice := createTestUser(t, q, "unlink-alice@example.com")
	bob := createTestUser(t, q, "unlink-bob@example.com")
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: alice.ID, Provider: "google", ProviderID: "g-alice"})
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: bob.ID, Provider: "google", ProviderID: "g-bob"})
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: bob.ID, Provider: "github", ProviderID: "gh-bob"})

	// Bob's two providers must not let Alice drop her only one.
	res, err := q.UnlinkProvider(ctx, sqlc.UnlinkProviderParams{UserID: alice.ID, Provider: "google"})
	require.NoError(t, err)
	assert.Equal(t, int64(0), res.RowsAffected())
	assert.Equal(t, []string{"google"}, providerNames(t, q, alice))

	// Bob unlinking google must not touch Alice's google row.
	res, err = q.UnlinkProvider(ctx, sqlc.UnlinkProviderParams{UserID: bob.ID, Provider: "google"})
	require.NoError(t, err)
	assert.Equal(t, int64(1), res.RowsAffected())
	assert.Equal(t, []string{"google"}, providerNames(t, q, alice))
	assert.Equal(t, []string{"github"}, providerNames(t, q, bob))
}

func TestUnlinkProvider_NoProviders(t *testing.T) {
	q, _ := testSetup(t)
	user := createTestUser(t, q, "unlink-none@example.com")
	res, err := q.UnlinkProvider(context.Background(), sqlc.UnlinkProviderParams{UserID: user.ID, Provider: "google"})
	require.NoError(t, err)
	assert.Equal(t, int64(0), res.RowsAffected())
}

func TestProviderTokens_StoreRefreshAndScope(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	alice := createTestUser(t, q, "tokens-alice@example.com")
	bob := createTestUser(t, q, "tokens-bob@example.com")
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: alice.ID, Provider: "discord", ProviderID: "d-alice"})
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: alice.ID, Provider: "github", ProviderID: "gh-alice"})
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: bob.ID, Provider: "discord", ProviderID: "d-bob"})

	// Freshly linked providers have NULL tokens.
	dt, err := q.GetProviderTokens(ctx, sqlc.GetProviderTokensParams{UserID: alice.ID, Provider: "discord"})
	require.NoError(t, err)
	assert.False(t, dt.AccessToken.Valid)
	assert.False(t, dt.RefreshToken.Valid)

	require.NoError(t, q.UpdateProviderTokens(ctx, sqlc.UpdateProviderTokensParams{
		UserID: alice.ID, Provider: "discord", AccessToken: text("a-access-1"), RefreshToken: text("a-refresh-1"),
	}))
	require.NoError(t, q.UpdateProviderTokens(ctx, sqlc.UpdateProviderTokensParams{
		UserID: bob.ID, Provider: "discord", AccessToken: text("b-access"), RefreshToken: text("b-refresh"),
	}))

	dt, err = q.GetProviderTokens(ctx, sqlc.GetProviderTokensParams{UserID: alice.ID, Provider: "discord"})
	require.NoError(t, err)
	assert.Equal(t, "a-access-1", dt.AccessToken.String)
	assert.Equal(t, "a-refresh-1", dt.RefreshToken.String)

	// Updating discord did not touch the github row.
	pt, err := q.GetProviderTokens(ctx, sqlc.GetProviderTokensParams{UserID: alice.ID, Provider: "github"})
	require.NoError(t, err)
	assert.False(t, pt.AccessToken.Valid)

	// Refresh overwrites; Bob's tokens unaffected.
	require.NoError(t, q.UpdateProviderTokens(ctx, sqlc.UpdateProviderTokensParams{
		UserID: alice.ID, Provider: "discord", AccessToken: text("a-access-2"), RefreshToken: text("a-refresh-2"),
	}))
	dt, err = q.GetProviderTokens(ctx, sqlc.GetProviderTokensParams{UserID: alice.ID, Provider: "discord"})
	require.NoError(t, err)
	assert.Equal(t, "a-access-2", dt.AccessToken.String)
	assert.Equal(t, "a-refresh-2", dt.RefreshToken.String)

	bt, err := q.GetProviderTokens(ctx, sqlc.GetProviderTokensParams{UserID: bob.ID, Provider: "discord"})
	require.NoError(t, err)
	assert.Equal(t, "b-access", bt.AccessToken.String)
	assert.Equal(t, "b-refresh", bt.RefreshToken.String)

	// Tokens can be cleared to NULL.
	require.NoError(t, q.UpdateProviderTokens(ctx, sqlc.UpdateProviderTokensParams{UserID: alice.ID, Provider: "discord"}))
	dt, err = q.GetProviderTokens(ctx, sqlc.GetProviderTokensParams{UserID: alice.ID, Provider: "discord"})
	require.NoError(t, err)
	assert.False(t, dt.AccessToken.Valid)
	assert.False(t, dt.RefreshToken.Valid)

	// Updating an unlinked provider is a silent no-op that creates nothing.
	require.NoError(t, q.UpdateProviderTokens(ctx, sqlc.UpdateProviderTokensParams{
		UserID: bob.ID, Provider: "github", AccessToken: text("x"), RefreshToken: text("y"),
	}))
	assert.Equal(t, []string{"discord"}, providerNames(t, q, bob))
}

func TestProviderTokens_NotLinked(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "tokens-none@example.com")
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: user.ID, Provider: "google", ProviderID: "g-none"})

	_, err := q.GetProviderTokens(ctx, sqlc.GetProviderTokensParams{UserID: user.ID, Provider: "discord"})
	assert.ErrorIs(t, err, pgx.ErrNoRows)
	_, err = q.GetProviderTokens(ctx, sqlc.GetProviderTokensParams{UserID: user.ID, Provider: "github"})
	assert.ErrorIs(t, err, pgx.ErrNoRows)
}

func TestLinkProvider_IdentityOwnedByAnotherUserIsNotStolen(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	alice := createTestUser(t, q, "link-alice@example.com")
	bob := createTestUser(t, q, "link-bob@example.com")
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: alice.ID, Provider: "github", ProviderID: "gh-shared"})

	// UNIQUE(provider, provider_id) + ON CONFLICT DO NOTHING: Bob's attempt
	// silently does nothing, and the identity still resolves to Alice.
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: bob.ID, Provider: "github", ProviderID: "gh-shared"})
	assert.Empty(t, providerNames(t, q, bob))

	found, err := q.FindUserByProvider(ctx, sqlc.FindUserByProviderParams{Provider: "github", ProviderID: "gh-shared"})
	require.NoError(t, err)
	assert.Equal(t, alice.ID, found.ID)

	// Re-linking the same provider with a different provider_id (PK user_id,
	// provider) is also a no-op: the original provider_id is kept.
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: alice.ID, Provider: "github", ProviderID: "gh-other"})
	rows, err := q.GetProvidersByUserID(ctx, alice.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "gh-shared", rows[0].ProviderID)
}

func TestUserProviders_CascadeOnUserDelete(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "providers-cascade@example.com")
	linkProvider(t, q, sqlc.LinkProviderParams{UserID: user.ID, Provider: "google", ProviderID: "g-cascade"})
	createTestMonitor(t, q, user.ID, "cascade-mon")

	require.NoError(t, q.DeleteUser(ctx, user.ID))

	_, err := q.FindUserByProvider(ctx, sqlc.FindUserByProviderParams{Provider: "google", ProviderID: "g-cascade"})
	assert.ErrorIs(t, err, pgx.ErrNoRows)
	assert.Empty(t, providerNames(t, q, user))
	usage, err := q.GetMonitorUsage(ctx, user.ID)
	assert.ErrorIs(t, err, pgx.ErrNoRows)
	assert.Zero(t, usage.MonitorCount)
}

func TestUpdateUserProfile(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	alice := createTestUser(t, q, "profile-alice@example.com")
	bob := createTestUser(t, q, "profile-bob@example.com")

	updated, err := q.UpdateUserProfile(ctx, sqlc.UpdateUserProfileParams{
		ID: alice.ID, Name: text("Alice Renamed"), Email: "alice-new@example.com",
	})
	require.NoError(t, err)
	assert.Equal(t, alice.ID, updated.ID)
	assert.Equal(t, "Alice Renamed", updated.Name.String)
	assert.Equal(t, "alice-new@example.com", updated.Email)
	assert.Equal(t, alice.AvatarUrl, updated.AvatarUrl, "avatar untouched")
	assert.True(t, alice.CreatedAt.Equal(updated.CreatedAt))

	// Name can be cleared to NULL.
	updated, err = q.UpdateUserProfile(ctx, sqlc.UpdateUserProfileParams{ID: alice.ID, Email: "alice-new@example.com"})
	require.NoError(t, err)
	assert.False(t, updated.Name.Valid)

	// Other users untouched.
	gotBob, err := q.GetUserByID(ctx, bob.ID)
	require.NoError(t, err)
	assert.Equal(t, bob.Email, gotBob.Email)
	assert.Equal(t, bob.Name, gotBob.Name)

	// Unknown user: ErrNoRows.
	_, err = q.UpdateUserProfile(ctx, sqlc.UpdateUserProfileParams{ID: uuid.New(), Email: "x@example.com"})
	assert.ErrorIs(t, err, pgx.ErrNoRows)
}

// Lookups by user_id are served by PRIMARY KEY (user_id, provider); migration
// 000018 dropped the separate idx_user_providers_user_id that duplicated it.
func TestUserProvidersIndexedByUserID(t *testing.T) {
	_, pool := testSetup(t)
	rows, err := pool.Query(context.Background(),
		`SELECT indexname, indexdef FROM pg_indexes WHERE tablename = 'user_providers' ORDER BY indexname`)
	require.NoError(t, err)
	defs := map[string]string{}
	for rows.Next() {
		var name, def string
		require.NoError(t, rows.Scan(&name, &def))
		defs[name] = def
	}
	require.NoError(t, rows.Err())
	assert.Contains(t, defs["user_providers_pkey"], "(user_id, provider)", "user_id lookups need an index leading with user_id")
	assert.NotContains(t, defs, "idx_user_providers_user_id", "duplicates the primary key")
}
