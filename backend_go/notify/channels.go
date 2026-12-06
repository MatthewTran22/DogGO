package notify

// Alert channel names: the values of a monitor's notify_channels, the names
// Send reports as succeeded, and the entries of alert_queue.channels_completed.
const (
	ChannelEmail   = "email"
	ChannelDiscord = "discord"
	ChannelSlack   = "slack"
)

// Channels lists every alert channel in display order, which is also the
// order Restrict falls back in.
var Channels = []string{ChannelEmail, ChannelDiscord, ChannelSlack}

// ChannelsOn returns the channels that are on, in display order.
func ChannelsOn(on map[string]bool) []string {
	list := []string{}
	for _, ch := range Channels {
		if on[ch] {
			list = append(list, ch)
		}
	}
	return list
}

// switches returns the monitor's per-channel opt-ins, keyed by channel name.
func (ac *AlertContext) switches() map[string]*bool {
	return map[string]*bool{
		ChannelEmail:   &ac.NotifyEmail,
		ChannelDiscord: &ac.NotifyDiscord,
		ChannelSlack:   &ac.NotifySlack,
	}
}

// Restrict turns off the channels that are not on. If that leaves a monitor
// with no channel, it falls back to the first channel that is on, so its
// alerts never complete unseen. A monitor that chose nothing stays that way
// (the frontend's restrictChannels behaves the same). The stored opt-ins are
// untouched, so turning a channel back on restores the monitor's own choice.
func (ac AlertContext) Restrict(on map[string]bool) AlertContext {
	sw := ac.switches()
	hid, left := false, false
	for _, ch := range Channels {
		hid = hid || (*sw[ch] && !on[ch])
		*sw[ch] = *sw[ch] && on[ch]
		left = left || *sw[ch]
	}
	if hid && !left {
		for _, ch := range Channels {
			if on[ch] {
				*sw[ch] = true
				break
			}
		}
	}
	return ac
}
