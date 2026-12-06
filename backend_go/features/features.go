// Package features holds the switches that turn alert channels on or off.
// Change them with a PR; every process reads the same compiled-in values.
package features

import "watchemgo/notify"

// AlertChannels turns each alert channel on or off. Every channel in
// notify.Channels must be listed, and at least one must be on.
var AlertChannels = map[string]bool{
	notify.ChannelEmail:   true,
	notify.ChannelDiscord: true,
	notify.ChannelSlack:   false,
}
