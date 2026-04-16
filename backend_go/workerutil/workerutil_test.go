package workerutil

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestParsePollInterval exercises the POLL_INTERVAL env var parsing logic
// that lives inside workerutil.Run. Since Run() tightly couples the parsing
// with DB connect and signal handling, we replicate the parsing logic here
// to test it independently.
//
// The production code does:
//
//	pollInterval := cfg.DefaultPollInterval
//	if v := os.Getenv("POLL_INTERVAL"); v != "" {
//	    d, err := time.ParseDuration(v)
//	    if err != nil { log.Fatalf(...) }
//	    pollInterval = d
//	}
func TestParsePollInterval(t *testing.T) {
	tests := []struct {
		name           string
		envValue       string
		defaultVal     time.Duration
		expected       time.Duration
		expectParseErr bool
	}{
		{
			name:       "empty env uses default",
			envValue:   "",
			defaultVal: 10 * time.Second,
			expected:   10 * time.Second,
		},
		{
			name:       "valid seconds",
			envValue:   "5s",
			defaultVal: 10 * time.Second,
			expected:   5 * time.Second,
		},
		{
			name:       "valid milliseconds",
			envValue:   "500ms",
			defaultVal: 10 * time.Second,
			expected:   500 * time.Millisecond,
		},
		{
			name:       "valid minutes",
			envValue:   "2m",
			defaultVal: 10 * time.Second,
			expected:   2 * time.Minute,
		},
		{
			name:       "valid complex duration",
			envValue:   "1m30s",
			defaultVal: 10 * time.Second,
			expected:   90 * time.Second,
		},
		{
			name:           "invalid format",
			envValue:       "ten-seconds",
			defaultVal:     10 * time.Second,
			expectParseErr: true,
		},
		{
			name:           "bare number without unit",
			envValue:       "10",
			defaultVal:     10 * time.Second,
			expectParseErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pollInterval := tc.defaultVal
			if tc.envValue != "" {
				d, err := time.ParseDuration(tc.envValue)
				if tc.expectParseErr {
					require.Error(t, err, "should fail to parse %q", tc.envValue)
					return
				}
				require.NoError(t, err)
				pollInterval = d
			}
			assert.Equal(t, tc.expected, pollInterval)
		})
	}
}

func TestConfig_Defaults(t *testing.T) {
	cfg := Config{
		Name:                "test-worker",
		DefaultPollInterval: 15 * time.Second,
		DefaultMetricsPort:  "9999",
	}

	assert.Equal(t, "test-worker", cfg.Name)
	assert.Equal(t, 15*time.Second, cfg.DefaultPollInterval)
	assert.Equal(t, "9999", cfg.DefaultMetricsPort)
}
