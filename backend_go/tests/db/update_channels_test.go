package dbtests

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
)

// Editing a monitor while a channel is turned off keeps that channel's stored
// settings, so turning it back on restores them; a channel that is on is
// written as sent.
func TestUpdateMonitor_KeepsTurnedOffChannels(t *testing.T) {
	q, _ := testSetup(t)
	ctx := context.Background()
	user := createTestUser(t, q, "keep-slack@example.com")
	m, err := q.CreateMonitor(ctx, sqlc.CreateMonitorParams{
		UserID: user.ID, Name: "both", IntervalSec: 60, GracePeriod: 1,
		NotifyEmail: true, NotifySlack: true,
		SlackChannelID: text("C01234567"), SlackWorkspaceID: text("T0001"),
	})
	require.NoError(t, err)

	edit := func(slackOn bool) sqlc.MonitorsLive {
		t.Helper()
		got, err := q.UpdateMonitor(ctx, sqlc.UpdateMonitorParams{
			ID: m.ID, UserID: user.ID, Name: "renamed", IntervalSec: 60, GracePeriod: 1,
			EmailOn: true, NotifyEmail: true, DiscordOn: true,
			SlackOn: slackOn, NotifySlack: false, SlackChannelID: pgtype.Text{}, SlackWorkspaceID: pgtype.Text{},
		})
		require.NoError(t, err)
		return got
	}

	kept := edit(false)
	assert.Equal(t, "renamed", kept.Name)
	assert.True(t, kept.NotifySlack, "slack off: opt-in kept")
	assert.Equal(t, "C01234567", kept.SlackChannelID.String)
	assert.Equal(t, "T0001", kept.SlackWorkspaceID.String)

	cleared := edit(true)
	assert.False(t, cleared.NotifySlack, "slack on: written as sent")
	assert.False(t, cleared.SlackChannelID.Valid)
	assert.False(t, cleared.SlackWorkspaceID.Valid)
}
