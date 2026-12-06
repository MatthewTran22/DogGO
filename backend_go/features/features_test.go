package features

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  []string
	}{
		{"discord", []string{"discord"}},
		{"slack,discord", []string{"discord", "slack"}},
		{" discord , slack ", []string{"discord", "slack"}},
		{"none", []string{}},
	} {
		set, err := Parse(tc.value)
		require.NoError(t, err, tc.value)
		assert.Equal(t, tc.want, set.List(), tc.value)
	}
}

func TestParseRejects(t *testing.T) {
	for _, value := range []string{"", "   ", "sms", "discord,", "discord,none", "Discord"} {
		_, err := Parse(value)
		assert.Error(t, err, "%q", value)
	}
}

func TestLoadRequiresFEATURES(t *testing.T) {
	t.Setenv("FEATURES", "")
	_, err := Load()
	require.ErrorContains(t, err, "empty")

	t.Setenv("FEATURES", "slack")
	set, err := Load()
	require.NoError(t, err)
	assert.True(t, set.On(Slack))
	assert.False(t, set.On(Discord))
}

func TestOnNilSet(t *testing.T) {
	var s Set
	assert.False(t, s.On(Discord))
	assert.Equal(t, []string{}, s.List())
}
