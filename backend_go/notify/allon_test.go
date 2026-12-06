package notify

// allOn turns every channel on, so Send's restriction keeps each test's choice.
var allOn = map[string]bool{ChannelEmail: true, ChannelDiscord: true, ChannelSlack: true}
