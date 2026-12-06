package features

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The shipped file must parse, or every process fails at startup.
func TestShippedFileLoads(t *testing.T) {
	set, err := Load()
	require.NoError(t, err)
	for _, name := range All {
		_, listed := set[name]
		assert.True(t, listed, "%s is listed in features.json", name)
	}
}

func TestParse(t *testing.T) {
	set, err := Parse([]byte(`{"alert_channels": {"discord": true, "slack": false}}`))
	require.NoError(t, err)
	assert.Equal(t, []string{"discord"}, set.List())
	assert.True(t, set.On(Discord))
	assert.False(t, set.On(Slack))

	set, err = Parse([]byte(`{"alert_channels": {"slack": true, "discord": true}}`))
	require.NoError(t, err)
	assert.Equal(t, []string{"discord", "slack"}, set.List(), "display order, not file order")
}

func TestParseRejects(t *testing.T) {
	for name, data := range map[string]string{
		"not json":        `discord=true`,
		"unknown channel": `{"alert_channels": {"discord": true, "slack": false, "sms": true}}`,
		"missing channel": `{"alert_channels": {"discord": true}}`,
		"null value":      `{"alert_channels": {"discord": true, "slack": null}}`,
		"string value":    `{"alert_channels": {"discord": "yes", "slack": false}}`,
		"unknown section": `{"alert_channels": {"discord": true, "slack": false}, "beta": {}}`,
		"empty":           ``,
	} {
		_, err := Parse([]byte(data))
		assert.Error(t, err, name)
	}
}

func TestOnNilSet(t *testing.T) {
	var s Set
	assert.False(t, s.On(Discord))
	assert.Equal(t, []string{}, s.List())
}
