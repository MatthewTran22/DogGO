package sqlc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelResultsValue(t *testing.T) {
	v, err := ChannelResults(nil).Value()
	require.NoError(t, err)
	assert.Equal(t, "{}", v, "nil is stored as an empty object, never null")

	v, err = ChannelResults{"email": "sent"}.Value()
	require.NoError(t, err)
	assert.Equal(t, `{"email":"sent"}`, v)
}

func TestChannelResultsScan(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  any
		want ChannelResults
	}{
		{"string", `{"email":"sent"}`, ChannelResults{"email": "sent"}},
		{"bytes", []byte(`{"slack":"permanent"}`), ChannelResults{"slack": "permanent"}},
		{"empty object", `{}`, ChannelResults{}},
		{"NULL", nil, ChannelResults{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c ChannelResults
			require.NoError(t, c.Scan(tc.src))
			assert.Equal(t, tc.want, c)
		})
	}

	var c ChannelResults
	assert.Error(t, c.Scan(42), "unsupported source type")
	assert.Error(t, c.Scan(`[1]`), "not an object")
}
