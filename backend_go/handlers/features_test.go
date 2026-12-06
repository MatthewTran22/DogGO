package handlers

import (
	"watchemgo/notify"
)

// allOn turns every channel on, so tests written before feature flags keep
// their behavior.
var allOn = map[string]bool{notify.ChannelEmail: true, notify.ChannelDiscord: true, notify.ChannelSlack: true}
