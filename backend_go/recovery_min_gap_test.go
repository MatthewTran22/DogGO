package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecoveryMinGap(t *testing.T) {
	d, err := recoveryMinGap("60s")
	require.NoError(t, err)
	assert.Equal(t, time.Minute, d)

	d, err = recoveryMinGap("0s")
	require.NoError(t, err, "0 records every gap")
	assert.Zero(t, d)

	for _, bad := range []string{"", "60", "a minute", "-5s"} {
		_, err := recoveryMinGap(bad)
		assert.Error(t, err, "%q must be rejected: the variable is required and has no default", bad)
	}
}
