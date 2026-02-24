package notify

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewSMTPAlerter(t *testing.T) {
	a := NewSMTPAlerter("smtp.example.com", "587", "user@example.com", "pass123", "alerts@example.com")

	require.NotNil(t, a)
	assert.Equal(t, "smtp.example.com", a.host)
	assert.Equal(t, "587", a.port)
	assert.Equal(t, "user@example.com", a.user)
	assert.Equal(t, "pass123", a.pass)
	assert.Equal(t, "alerts@example.com", a.from)
}

func TestSMTPAlerter_ImplementsAlerter(t *testing.T) {
	var _ Alerter = (*SMTPAlerter)(nil)
}

func TestSendRecoveryAlert_CancelledContext(t *testing.T) {
	a := NewSMTPAlerter("smtp.example.com", "587", "user", "pass", "from@example.com")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := a.SendRecoveryAlert(ctx, "test-monitor", "user@example.com")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "context cancelled")
}

func TestSendDownAlert_CancelledContext(t *testing.T) {
	a := NewSMTPAlerter("smtp.example.com", "587", "user", "pass", "from@example.com")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := a.SendDownAlert(ctx, "test-monitor", "user@example.com")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "context cancelled")
}

func TestSanitizeHeader(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"clean", "prod-api", "prod-api"},
		{"strips CR", "prod\r-api", "prod-api"},
		{"strips LF", "prod\n-api", "prod-api"},
		{"strips CRLF", "prod\r\n-api", "prod-api"},
		{"strips null", "prod\x00-api", "prod-api"},
		{"strips all", "a\r\n\x00b", "ab"},
		{"empty", "", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, sanitizeHeader(tt.input))
		})
	}
}

func TestSendDownAlert_InvalidHost(t *testing.T) {
	a := NewSMTPAlerter("localhost", "0", "user", "pass", "from@example.com")

	err := a.SendDownAlert(context.Background(), "test-monitor", "user@example.com")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "smtp send failed")
}
