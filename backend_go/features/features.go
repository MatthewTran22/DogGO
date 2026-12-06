// Package features reads features.json, which turns optional alert channels
// on or off. Email is always on and is not listed. The file is embedded in
// every binary, so all processes see the same switches; change it with a PR.
package features

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

// Optional alert channels. The names double as notify_channels values.
const (
	Discord = "discord"
	Slack   = "slack"
)

// All lists every feature, in display order. A new channel is added here and
// in features.json.
var All = []string{Discord, Slack}

//go:embed features.json
var file []byte

// Set is the features turned on.
type Set map[string]bool

// On reports whether name is turned on.
func (s Set) On(name string) bool { return s[name] }

// List returns the features turned on, in display order.
func (s Set) List() []string {
	on := []string{}
	for _, name := range All {
		if s[name] {
			on = append(on, name)
		}
	}
	return on
}

// Load reads the embedded features.json.
func Load() (Set, error) { return Parse(file) }

// Parse reads a features file. Every channel in All must be listed exactly
// once, as true or false, so turning one on or off is always an explicit edit.
func Parse(data []byte) (Set, error) {
	var cfg struct {
		AlertChannels map[string]*bool `json:"alert_channels"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("features.json: %w", err)
	}
	set := Set{}
	for name, on := range cfg.AlertChannels {
		if !known(name) {
			return nil, fmt.Errorf("features.json: unknown alert channel %q (known: %s)", name, strings.Join(All, ", "))
		}
		if on == nil {
			return nil, fmt.Errorf("features.json: alert channel %q must be true or false", name)
		}
		set[name] = *on
	}
	for _, name := range All {
		if _, ok := cfg.AlertChannels[name]; !ok {
			return nil, fmt.Errorf("features.json: alert channel %q is missing; set it to true or false", name)
		}
	}
	return set, nil
}

func known(name string) bool {
	for _, f := range All {
		if f == name {
			return true
		}
	}
	return false
}
