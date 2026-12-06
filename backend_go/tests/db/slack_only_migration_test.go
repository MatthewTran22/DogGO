package dbtests

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// Migration 000020 switches Slack-only monitors to email so their alerts
// don't complete silently. Re-running the migration file must fix those rows
// and leave monitors that still have a channel alone.
func TestSlackOnlyMonitorsGetEmail(t *testing.T) {
	q, pool := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "slack-only@example.com")
	slackOnly := createTestMonitor(t, q, user.ID, "slack-only")
	discordOnly := createTestMonitor(t, q, user.ID, "discord-only")
	_, err := pool.Exec(ctx, `UPDATE monitors SET notify_email = false, notify_slack = true WHERE id = $1`, slackOnly.ID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `UPDATE monitors SET notify_email = false, notify_discord = true, notify_slack = true WHERE id = $1`, discordOnly.ID)
	require.NoError(t, err)

	migration, err := os.ReadFile("../../db/migrations/000020_slack_only_monitors_to_email.up.sql")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, string(migration))
	require.NoError(t, err)

	var email bool
	require.NoError(t, pool.QueryRow(ctx, `SELECT notify_email FROM monitors WHERE id = $1`, slackOnly.ID).Scan(&email))
	require.True(t, email, "a Slack-only monitor alerts by email")
	require.NoError(t, pool.QueryRow(ctx, `SELECT notify_email FROM monitors WHERE id = $1`, discordOnly.ID).Scan(&email))
	require.False(t, email, "a monitor that still has Discord is left alone")
}
