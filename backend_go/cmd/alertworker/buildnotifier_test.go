package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
	"watchemgo/notify"
)

// allChannels turns every channel on, so these tests see every configured sender.
var allChannels = map[string]bool{notify.ChannelEmail: true, notify.ChannelDiscord: true, notify.ChannelSlack: true}

var notifierEnvVars = []string{
	"MOCK_MODE",
	"SMTP_HOST", "SMTP_PORT", "SMTP_USER", "SMTP_PASS", "SMTP_FROM",
	"DISCORD_BOT_TOKEN",
	"SLACK_CLIENT_ID",
}

// clearNotifierEnv blanks every env var buildNotifier reads.
func clearNotifierEnv(t *testing.T) {
	t.Helper()
	for _, k := range notifierEnvVars {
		t.Setenv(k, "")
	}
}

func setFullSMTP(t *testing.T) {
	t.Helper()
	t.Setenv("SMTP_HOST", "smtp.example.test")
	t.Setenv("SMTP_PORT", "587")
	t.Setenv("SMTP_USER", "user")
	t.Setenv("SMTP_PASS", "pass")
	t.Setenv("SMTP_FROM", "alerts@example.test")
}

func captureLogOutput(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })
	return &buf
}

var skippedChannelRE = regexp.MustCompile(`notify: (\w+) down alert already final`)

// configuredChannels reports which channel alerters svc holds, in order,
// without any network I/O: every channel is marked final, so dispatch
// logs a "skipping" line per configured alerter and sends nothing.
func configuredChannels(t *testing.T, svc *notify.NotificationService) []string {
	t.Helper()
	require.NotNil(t, svc)
	buf := captureLogOutput(t)
	all := map[string]bool{"email": true, "discord": true, "slack": true}
	ac := notify.AlertContext{MonitorName: "m", NotifyEmail: true, NotifyDiscord: true, NotifySlack: true}
	results, err := svc.Send(context.Background(), sqlc.AlertTypeDown, ac, all)
	require.NoError(t, err)
	require.Empty(t, results)

	channels := []string{}
	for _, m := range skippedChannelRE.FindAllStringSubmatch(buf.String(), -1) {
		channels = append(channels, m[1])
	}
	return channels
}

func TestBuildNotifier_Channels(t *testing.T) {
	cases := []struct {
		name    string
		env     func(t *testing.T)
		want    []string
		wantLog []string
	}{
		{
			name: "nothing configured",
			env:  func(*testing.T) {},
			want: []string{},
		},
		{
			name:    "smtp only",
			env:     setFullSMTP,
			want:    []string{"email"},
			wantLog: []string{"SMTP alerter configured"},
		},
		{
			name:    "discord only",
			env:     func(t *testing.T) { t.Setenv("DISCORD_BOT_TOKEN", "bot-token") },
			want:    []string{"discord"},
			wantLog: []string{"Discord alerter configured"},
		},
		{
			name:    "slack only",
			env:     func(t *testing.T) { t.Setenv("SLACK_CLIENT_ID", "client-id") },
			want:    []string{"slack"},
			wantLog: []string{"Slack alerter configured"},
		},
		{
			name: "all channels",
			env: func(t *testing.T) {
				setFullSMTP(t)
				t.Setenv("DISCORD_BOT_TOKEN", "bot-token")
				t.Setenv("SLACK_CLIENT_ID", "client-id")
			},
			want:    []string{"email", "discord", "slack"},
			wantLog: []string{"SMTP alerter configured", "Discord alerter configured", "Slack alerter configured"},
		},
		{
			name: "smtp vars without SMTP_HOST are ignored",
			env: func(t *testing.T) {
				setFullSMTP(t)
				t.Setenv("SMTP_HOST", "")
			},
			want: []string{},
		},
		{
			name: "MOCK_MODE=false still configures real channels",
			env: func(t *testing.T) {
				t.Setenv("MOCK_MODE", "false")
				t.Setenv("DISCORD_BOT_TOKEN", "bot-token")
			},
			want:    []string{"discord"},
			wantLog: []string{"Discord alerter configured"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearNotifierEnv(t)
			tc.env(t)
			buf := captureLogOutput(t)
			svc := buildNotifier(allChannels)
			built := buf.String()
			for _, s := range tc.wantLog {
				assert.Contains(t, built, s)
			}
			assert.NotContains(t, built, "MOCK MODE")
			assert.Equal(t, tc.want, configuredChannels(t, svc))
		})
	}
}

func TestBuildNotifier_MockModeInstallsLogAdapters(t *testing.T) {
	clearNotifierEnv(t)
	setFullSMTP(t)
	t.Setenv("DISCORD_BOT_TOKEN", "bot-token")
	t.Setenv("SLACK_CLIENT_ID", "client-id")
	t.Setenv("MOCK_MODE", "true")

	buf := captureLogOutput(t)
	svc := buildNotifier(allChannels)
	built := buf.String()
	assert.Contains(t, built, "MOCK MODE: alerts are logged locally")
	assert.NotContains(t, built, "alerter configured")

	// Every channel has an adapter, and dispatch logs and reports each enabled
	// channel as sent.
	assert.Equal(t, []string{"email", "discord", "slack"}, configuredChannels(t, svc))
	buf = captureLogOutput(t)
	results, err := svc.Send(context.Background(), sqlc.AlertTypeDown, notify.AlertContext{
		MonitorName: "m", NotifyEmail: true, NotifySlack: true,
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"email", "slack"}, sentNames(results))
	assert.Contains(t, buf.String(), `MOCK ALERT channel=email type=down monitor="m" status="" message="" (no external delivery)`)
	assert.Contains(t, buf.String(), `MOCK ALERT channel=slack type=down monitor="m" status="" message="" (no external delivery)`)

	// They are log adapters, not the configured providers: an alert with no
	// address, Discord target or Slack token would fail every real adapter.
	results, err = svc.Send(context.Background(), sqlc.AlertTypeCustom, notify.AlertContext{
		MonitorName: "m", NotifyEmail: true, NotifyDiscord: true, NotifySlack: true,
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"email", "discord", "slack"}, sentNames(results))
}

const buildNotifierSubprocessEnv = "ALERTWORKER_BUILD_NOTIFIER_SUBPROCESS"

// TestBuildNotifierSubprocess is re-executed by the fatal-path test below so
// buildNotifier's log.Fatalf can exit a child process instead of the runner.
func TestBuildNotifierSubprocess(t *testing.T) {
	if os.Getenv(buildNotifierSubprocessEnv) != "1" {
		t.Skip("helper process only")
	}
	buildNotifier(allChannels)
	t.Fatal("buildNotifier returned; expected log.Fatalf")
}

func TestBuildNotifier_PartialSMTPConfigIsFatal(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		missing string
	}{
		{
			name:    "host only",
			env:     map[string]string{"SMTP_HOST": "smtp.example.test"},
			missing: "[SMTP_PORT SMTP_USER SMTP_PASS SMTP_FROM]",
		},
		{
			name: "missing pass",
			env: map[string]string{
				"SMTP_HOST": "smtp.example.test", "SMTP_PORT": "587",
				"SMTP_USER": "user", "SMTP_FROM": "a@example.test",
			},
			missing: "[SMTP_PASS]",
		},
		{
			name: "missing port and from",
			env: map[string]string{
				"SMTP_HOST": "smtp.example.test", "SMTP_USER": "user", "SMTP_PASS": "pass",
			},
			missing: "[SMTP_PORT SMTP_FROM]",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestBuildNotifierSubprocess$", "-test.count=1")
			cmd.Env = append(os.Environ(), buildNotifierSubprocessEnv+"=1")
			for _, k := range notifierEnvVars {
				cmd.Env = append(cmd.Env, k+"=")
			}
			for k, v := range tc.env {
				cmd.Env = append(cmd.Env, k+"="+v)
			}
			out, err := cmd.CombinedOutput()
			var exitErr *exec.ExitError
			require.True(t, errors.As(err, &exitErr), "expected non-zero exit, got err=%v output=%s", err, out)
			assert.Equal(t, 1, exitErr.ExitCode())
			assert.Contains(t, string(out), "SMTP_HOST is set but missing required SMTP vars: "+tc.missing)
		})
	}
}

func TestBuildNotifier_MockModeSkipsSMTPValidation(t *testing.T) {
	clearNotifierEnv(t)
	t.Setenv("MOCK_MODE", "true")
	t.Setenv("SMTP_HOST", "smtp.example.test") // incomplete, but mock mode returns first
	buf := captureLogOutput(t)
	require.NotNil(t, buildNotifier(allChannels))
	assert.NotContains(t, buf.String(), "SMTP")
}
