package notify

import "strings"

// Alert channel names. They are the values of a monitor's notify_channels,
// the names Send reports as succeeded, and the entries stored in
// alert_queue.channels_completed.
const (
	ChannelEmail   = "email"
	ChannelDiscord = "discord"
)

// Channels lists every alert channel, in display order.
var Channels = []string{ChannelEmail, ChannelDiscord}

// ChannelList is Channels joined for messages, e.g. "email or discord".
func ChannelList() string { return strings.Join(Channels, " or ") }
