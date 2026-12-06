package notify

import "watchemgo/features"

// Alert channel names: the values of a monitor's notify_channels, the names
// Send reports as succeeded, and the entries of alert_queue.channels_completed.
// Email is always available; the others are optional features.
const (
	ChannelEmail   = "email"
	ChannelDiscord = features.Discord
	ChannelSlack   = features.Slack
)

// Restrict turns off the channels whose feature is off. A monitor left with
// no channel falls back to email, so its alerts never complete unseen; turning
// the feature back on restores the monitor's own choice.
func (ac AlertContext) Restrict(feats features.Set) AlertContext {
	ac.NotifyDiscord = ac.NotifyDiscord && feats.On(ChannelDiscord)
	ac.NotifySlack = ac.NotifySlack && feats.On(ChannelSlack)
	if !ac.NotifyEmail && !ac.NotifyDiscord && !ac.NotifySlack {
		ac.NotifyEmail = true
	}
	return ac
}
