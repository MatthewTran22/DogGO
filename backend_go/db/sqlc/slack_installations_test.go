package sqlc_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
)

func upsertSlack(t *testing.T, q *sqlc.Queries, p sqlc.UpsertSlackInstallationParams) {
	t.Helper()
	require.NoError(t, q.UpsertSlackInstallation(context.Background(), p))
}

func TestSlackInstallation_UpsertGetList(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "slack-upsert@example.com")

	// No installations yet: empty (non-nil) list and ErrNoRows on token lookup.
	list, err := q.ListSlackInstallations(ctx, user.ID)
	require.NoError(t, err)
	assert.NotNil(t, list)
	assert.Empty(t, list)
	_, err = q.GetSlackInstallationToken(ctx, sqlc.GetSlackInstallationTokenParams{UserID: user.ID, TeamID: "T0001"})
	assert.ErrorIs(t, err, pgx.ErrNoRows)

	upsertSlack(t, q, sqlc.UpsertSlackInstallationParams{UserID: user.ID, TeamID: "T0001", TeamName: "First", BotToken: "tok-1"})
	upsertSlack(t, q, sqlc.UpsertSlackInstallationParams{UserID: user.ID, TeamID: "T0002", TeamName: "Second", BotToken: "tok-2"})

	tok, err := q.GetSlackInstallationToken(ctx, sqlc.GetSlackInstallationTokenParams{UserID: user.ID, TeamID: "T0001"})
	require.NoError(t, err)
	assert.Equal(t, "tok-1", tok)

	list, err = q.ListSlackInstallations(ctx, user.ID)
	require.NoError(t, err)
	require.Len(t, list, 2)
	// ORDER BY created_at ASC — insertion order.
	assert.Equal(t, "T0001", list[0].TeamID)
	assert.Equal(t, "First", list[0].TeamName)
	assert.Equal(t, "T0002", list[1].TeamID)
	assert.Equal(t, "Second", list[1].TeamName)
	assert.False(t, list[0].CreatedAt.After(list[1].CreatedAt))
	assert.NotEqual(t, list[0].ID, list[1].ID)
}

func TestSlackInstallation_UpsertOnConflictUpdatesInPlace(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "slack-reinstall@example.com")

	upsertSlack(t, q, sqlc.UpsertSlackInstallationParams{UserID: user.ID, TeamID: "T0001", TeamName: "Old Name", BotToken: "old-token"})
	before, err := q.ListSlackInstallations(ctx, user.ID)
	require.NoError(t, err)
	require.Len(t, before, 1)

	// Re-installing the same workspace replaces name + token, keeping the row.
	upsertSlack(t, q, sqlc.UpsertSlackInstallationParams{UserID: user.ID, TeamID: "T0001", TeamName: "New Name", BotToken: "new-token"})

	after, err := q.ListSlackInstallations(ctx, user.ID)
	require.NoError(t, err)
	require.Len(t, after, 1, "conflict on (user_id, team_id) must update, not insert")
	assert.Equal(t, before[0].ID, after[0].ID, "row identity preserved")
	assert.True(t, before[0].CreatedAt.Equal(after[0].CreatedAt), "created_at not reset")
	assert.Equal(t, "New Name", after[0].TeamName)

	tok, err := q.GetSlackInstallationToken(ctx, sqlc.GetSlackInstallationTokenParams{UserID: user.ID, TeamID: "T0001"})
	require.NoError(t, err)
	assert.Equal(t, "new-token", tok)

	var n int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM slack_installations").Scan(&n))
	assert.Equal(t, 1, n)
}

func TestSlackInstallation_SameTeamDifferentUsersIsolated(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	alice := createTestUser(t, q, "slack-alice@example.com")
	bob := createTestUser(t, q, "slack-bob@example.com")

	// The same Slack workspace installed by two different users is two rows;
	// one user's upsert must not overwrite the other's token.
	upsertSlack(t, q, sqlc.UpsertSlackInstallationParams{UserID: alice.ID, TeamID: "TSHARED", TeamName: "Alice view", BotToken: "alice-token"})
	upsertSlack(t, q, sqlc.UpsertSlackInstallationParams{UserID: bob.ID, TeamID: "TSHARED", TeamName: "Bob view", BotToken: "bob-token"})
	upsertSlack(t, q, sqlc.UpsertSlackInstallationParams{UserID: bob.ID, TeamID: "TBOBONLY", TeamName: "Bob only", BotToken: "bob-only"})

	tok, err := q.GetSlackInstallationToken(ctx, sqlc.GetSlackInstallationTokenParams{UserID: alice.ID, TeamID: "TSHARED"})
	require.NoError(t, err)
	assert.Equal(t, "alice-token", tok)
	tok, err = q.GetSlackInstallationToken(ctx, sqlc.GetSlackInstallationTokenParams{UserID: bob.ID, TeamID: "TSHARED"})
	require.NoError(t, err)
	assert.Equal(t, "bob-token", tok)

	// Alice cannot read Bob's token for a workspace she never installed.
	_, err = q.GetSlackInstallationToken(ctx, sqlc.GetSlackInstallationTokenParams{UserID: alice.ID, TeamID: "TBOBONLY"})
	assert.ErrorIs(t, err, pgx.ErrNoRows)

	aliceList, err := q.ListSlackInstallations(ctx, alice.ID)
	require.NoError(t, err)
	require.Len(t, aliceList, 1)
	assert.Equal(t, "Alice view", aliceList[0].TeamName)

	bobList, err := q.ListSlackInstallations(ctx, bob.ID)
	require.NoError(t, err)
	assert.Len(t, bobList, 2)
}

func TestSlackInstallation_DeleteIsOwnershipScoped(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	alice := createTestUser(t, q, "slack-del-alice@example.com")
	bob := createTestUser(t, q, "slack-del-bob@example.com")

	upsertSlack(t, q, sqlc.UpsertSlackInstallationParams{UserID: alice.ID, TeamID: "T0001", TeamName: "A", BotToken: "a"})
	upsertSlack(t, q, sqlc.UpsertSlackInstallationParams{UserID: bob.ID, TeamID: "T0001", TeamName: "B", BotToken: "b"})

	// Bob deleting a workspace he doesn't have: 0 rows.
	res, err := q.DeleteSlackInstallation(ctx, sqlc.DeleteSlackInstallationParams{UserID: bob.ID, TeamID: "T9999"})
	require.NoError(t, err)
	assert.Equal(t, int64(0), res.RowsAffected())

	// Bob deleting T0001 removes only his row.
	res, err = q.DeleteSlackInstallation(ctx, sqlc.DeleteSlackInstallationParams{UserID: bob.ID, TeamID: "T0001"})
	require.NoError(t, err)
	assert.Equal(t, int64(1), res.RowsAffected())

	_, err = q.GetSlackInstallationToken(ctx, sqlc.GetSlackInstallationTokenParams{UserID: bob.ID, TeamID: "T0001"})
	assert.ErrorIs(t, err, pgx.ErrNoRows)
	tok, err := q.GetSlackInstallationToken(ctx, sqlc.GetSlackInstallationTokenParams{UserID: alice.ID, TeamID: "T0001"})
	require.NoError(t, err)
	assert.Equal(t, "a", tok, "other user's installation of the same team survives")

	// Deleting again is a no-op.
	res, err = q.DeleteSlackInstallation(ctx, sqlc.DeleteSlackInstallationParams{UserID: bob.ID, TeamID: "T0001"})
	require.NoError(t, err)
	assert.Equal(t, int64(0), res.RowsAffected())
}

func TestSlackInstallation_CascadeOnUserDelete(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	alice := createTestUser(t, q, "slack-cascade@example.com")
	upsertSlack(t, q, sqlc.UpsertSlackInstallationParams{UserID: alice.ID, TeamID: "T0001", TeamName: "A", BotToken: "a"})

	require.NoError(t, q.DeleteUser(ctx, alice.ID))

	list, err := q.ListSlackInstallations(ctx, alice.ID)
	require.NoError(t, err)
	assert.Empty(t, list)
	_, err = q.GetUserByID(ctx, alice.ID)
	assert.ErrorIs(t, err, pgx.ErrNoRows)
}
