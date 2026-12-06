package handlers

import "watchemgo/features"

// allOn turns every optional channel on, so tests written before FEATURES
// keep their behavior.
var allOn = features.Set{features.Discord: true, features.Slack: true}
