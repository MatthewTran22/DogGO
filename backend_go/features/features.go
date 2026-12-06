// Package features holds the switches that turn alert channels on or off.
// Change them with a PR; every process reads the same compiled-in values.
package features

import "watchemgo/notify"

// AlertChannels turns each alert channel on or off. Every channel in
// notify.Channels must be listed, and at least one must be on.
var AlertChannels = Set{
	notify.ChannelEmail:   true,
	notify.ChannelDiscord: true,
	notify.ChannelSlack:   false,
}

// Set maps a channel name to whether it is on.
type Set map[string]bool

// On reports whether channel is on.
func (s Set) On(channel string) bool { return s[channel] }

// List returns the channels that are on, in display order.
func (s Set) List() []string {
	on := []string{}
	for _, ch := range notify.Channels {
		if s[ch] {
			on = append(on, ch)
		}
	}
	return on
}
