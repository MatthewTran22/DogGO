// Package features reads FEATURES, the list of optional alert channels this
// deployment turns on. Email is always on and is not a feature.
package features

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// Optional alert channels. The names double as notify_channels values.
const (
	Discord = "discord"
	Slack   = "slack"
)

// All lists every feature, in display order.
var All = []string{Discord, Slack}

// None is the FEATURES value that turns every optional channel off. An empty
// FEATURES is an error instead, because an unset CI variable arrives as "".
const None = "none"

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

// Parse reads a comma-separated FEATURES value such as "discord,slack".
func Parse(value string) (Set, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, fmt.Errorf("FEATURES is empty: list the optional alert channels to turn on (%s) or %q", strings.Join(All, ", "), None)
	}
	set := Set{}
	if value == None {
		return set, nil
	}
	for _, part := range strings.Split(value, ",") {
		name := strings.TrimSpace(part)
		if !known(name) {
			return nil, fmt.Errorf("FEATURES: unknown feature %q (known: %s, or %q alone)", name, strings.Join(All, ", "), None)
		}
		set[name] = true
	}
	return set, nil
}

// Load parses the FEATURES environment variable, which is required.
func Load() (Set, error) {
	value, ok := os.LookupEnv("FEATURES")
	if !ok {
		return nil, errors.New("FEATURES is not set: list the optional alert channels to turn on, e.g. FEATURES=discord, or FEATURES=none")
	}
	return Parse(value)
}

func known(name string) bool {
	for _, f := range All {
		if f == name {
			return true
		}
	}
	return false
}
