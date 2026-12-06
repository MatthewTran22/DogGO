package features

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/notify"
)

// Every channel is switched explicitly, nothing else is listed, and at least
// one channel is on so every alert has somewhere to go.
func TestAlertChannelsListsEveryChannel(t *testing.T) {
	for _, ch := range notify.Channels {
		_, listed := AlertChannels[ch]
		assert.True(t, listed, "%s is missing from AlertChannels", ch)
	}
	assert.Len(t, AlertChannels, len(notify.Channels), "AlertChannels lists only known channels")
	require.NotEmpty(t, notify.ChannelsOn(AlertChannels), "at least one channel must be on")
}
