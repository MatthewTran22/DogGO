package handlers

import (
	"watchemgo/features"
	"watchemgo/notify"
)

// allOn turns every channel on, so tests written before feature flags keep
// their behavior.
var allOn = features.Set{notify.ChannelEmail: true, notify.ChannelDiscord: true, notify.ChannelSlack: true}
