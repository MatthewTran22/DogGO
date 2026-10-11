package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"watchemgo/encrypt"
)

var slackAPIBase = "https://slack.com/api"

// slackChannelIDRe matches a valid Slack channel ID (alphanumeric uppercase, 9-15 chars).
var slackChannelIDRe = regexp.MustCompile(`^[A-Z0-9]{9,15}$`)

// ValidSlackChannelID checks that a Slack channel ID is well-formed.
func ValidSlackChannelID(id string) bool {
	return slackChannelIDRe.MatchString(id)
}

// SlackHTTP provides shared HTTP plumbing for Slack API calls.
// Unlike DiscordHTTP, it does not store a token — Slack bot tokens are
// per-workspace and passed per-call.
type SlackHTTP struct {
	client  *http.Client
	baseURL string // override for testing; defaults to slackAPIBase
}

// NewSlackHTTP creates shared Slack HTTP plumbing.
func NewSlackHTTP() *SlackHTTP {
	return &SlackHTTP{
		client: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

// SetBaseURL overrides the Slack API base URL. Intended for testing.
func (s *SlackHTTP) SetBaseURL(url string) {
	s.baseURL = url
}

// apiBase returns the base URL for Slack API calls.
func (s *SlackHTTP) apiBase() string {
	if s.baseURL != "" {
		return s.baseURL
	}
	return slackAPIBase
}

// slackResponse is the common envelope for Slack API responses.
// Slack always returns HTTP 200, even on errors — the actual status is in "ok".
type slackResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// slackError normalizes a Slack API error field into a formatted error.
func slackError(errField string) error {
	if errField == "" {
		errField = "unknown error"
	}
	return fmt.Errorf("slack API error: %s", errField)
}

// ── SlackAlerter ────────────────────────────────────────────────────────────

// SlackAlerter sends alert notifications via the Slack Bot API.
// Bot tokens are per-workspace and passed encrypted per-call.
type SlackAlerter struct {
	*SlackHTTP
}

// NewSlackAlerter creates a Slack alerter using the given shared HTTP plumbing.
func NewSlackAlerter(h *SlackHTTP) *SlackAlerter {
	return &SlackAlerter{SlackHTTP: h}
}

const (
	slackDownTemplate = "<!channel> :rotating_light: *dogGO Alert: %s is DOWN*\n\n" +
		"Monitor \"%s\" has stopped sending heartbeats and has been marked as *DOWN*.\n\n" +
		"Detected at: %s\n\n" +
		"Please check the status of your service."

	slackRecoveryTemplate = ":white_check_mark: *dogGO Recovery: %s is back online*\n\n" +
		"Monitor \"%s\" is back online and sending heartbeats again.\n\n" +
		"Recovered at: %s"
)

// slackEscaper neutralizes Slack's control characters in service-reported text
// (custom alerts only). Slack parses <!channel>, <@U123> and <url|label> out of
// message text, so escaping < and > (plus & as Slack requires) turns them into
// plain visible text. Down and recovery alerts keep their own <!channel>.
var slackEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func slackAlertMessage(template, monitorName string) string {
	return fmt.Sprintf(template,
		monitorName,
		monitorName,
		time.Now().UTC().Format("Mon, Jan 2 2006 at 3:04 PM UTC"),
	)
}

// SendDownAlert sends a down alert to the specified Slack channel.
// The encryptedBotToken is decrypted before use.
func (a *SlackAlerter) SendDownAlert(ctx context.Context, monitorName, channelID, encryptedBotToken string) error {
	return a.send(ctx, channelID, encryptedBotToken, slackAlertMessage(slackDownTemplate, monitorName))
}

// SendRecoveryAlert sends a recovery alert to the specified Slack channel.
func (a *SlackAlerter) SendRecoveryAlert(ctx context.Context, monitorName, channelID, encryptedBotToken string) error {
	return a.send(ctx, channelID, encryptedBotToken, slackAlertMessage(slackRecoveryTemplate, monitorName))
}

// SendCustomAlert sends a service-reported status/message to the specified
// Slack channel. Either status or message may be empty, but not both.
// Heartbeats are still arriving, so this is a warning, not an outage. The header
// (:warning: + italic markdown) is Slack-specific; the body underneath is
// shared with Discord/SMTP via customAlertBody.
func (a *SlackAlerter) SendCustomAlert(ctx context.Context, monitorName, channelID, encryptedBotToken, status, message string) error {
	monitorName, status, message = slackEscaper.Replace(monitorName), slackEscaper.Replace(status), slackEscaper.Replace(message)
	header := fmt.Sprintf(":warning: *dogGO Notice: %s reported an issue*\n\n", monitorName)
	text := header + customAlertBody(monitorName, status, message, "\n\n")
	return a.send(ctx, channelID, encryptedBotToken, text)
}

func (a *SlackAlerter) send(ctx context.Context, channelID, encryptedBotToken, text string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("context cancelled before sending slack alert: %w", err)
	}

	if !ValidSlackChannelID(channelID) {
		return fmt.Errorf("slack alert: invalid channel ID: %s", channelID)
	}
	if encryptedBotToken == "" {
		return fmt.Errorf("slack alert: no bot token provided")
	}

	tokenBytes, err := encrypt.DecryptNoTTL(encryptedBotToken)
	if err != nil {
		return fmt.Errorf("slack alert: failed to decrypt bot token: %w", err)
	}
	botToken := string(tokenBytes)

	body, err := json.Marshal(map[string]string{
		"channel": channelID,
		"text":    text,
	})
	if err != nil {
		return fmt.Errorf("slack alert: marshal message: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.apiBase()+"/chat.postMessage", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("slack alert: create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+botToken)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("slack send message failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var result slackResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return fmt.Errorf("failed to decode slack response: %w", err)
	}
	if !result.OK {
		return slackError(result.Error)
	}
	return nil
}

// ── SlackClient ─────────────────────────────────────────────────────────────

// SlackChannel represents a Slack channel.
type SlackChannel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// SlackClient provides read-only Slack API operations for listing channels.
type SlackClient struct {
	*SlackHTTP
}

// NewSlackClient creates a Slack client using the given shared HTTP plumbing.
func NewSlackClient(h *SlackHTTP) *SlackClient {
	return &SlackClient{SlackHTTP: h}
}

// slackChannelResponse is the Slack conversations.list API response.
type slackChannelResponse struct {
	OK               bool              `json:"ok"`
	Error            string            `json:"error,omitempty"`
	Channels         []slackAPIChannel `json:"channels"`
	ResponseMetadata struct {
		NextCursor string `json:"next_cursor"`
	} `json:"response_metadata"`
}

type slackAPIChannel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// slackAuthTestResponse is the Slack auth.test API response.
type slackAuthTestResponse struct {
	OK       bool   `json:"ok"`
	Error    string `json:"error,omitempty"`
	TeamID   string `json:"team_id"`
	TeamName string `json:"team"`
}

// GetTeamName calls auth.test to retrieve the workspace name for the given bot token.
func (c *SlackClient) GetTeamName(ctx context.Context, botToken string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiBase()+"/auth.test", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+botToken)

	resp, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("slack auth.test request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var result slackAuthTestResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return "", fmt.Errorf("failed to decode slack auth.test response: %w", err)
	}
	if !result.OK {
		return "", slackError(result.Error)
	}
	return result.TeamName, nil
}

// maxChannelPages is the maximum number of pagination requests to prevent
// runaway loops if the API keeps returning cursors.
const maxChannelPages = 10

// ListChannels fetches channels the bot has access to in the installed workspace.
// Uses cursor-based pagination to handle workspaces with more than 200 channels.
func (c *SlackClient) ListChannels(ctx context.Context, botToken string) ([]SlackChannel, error) {
	var channels []SlackChannel
	cursor := ""

	for page := 0; page < maxChannelPages; page++ {
		endpoint := c.apiBase() + "/conversations.list?types=public_channel,private_channel&exclude_archived=true&limit=200"
		if cursor != "" {
			endpoint += "&cursor=" + url.QueryEscape(cursor)
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+botToken)

		resp, err := c.client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("slack conversations.list request failed: %w", err)
		}
		defer func() { _ = resp.Body.Close() }()

		var result slackChannelResponse
		if err = json.NewDecoder(io.LimitReader(resp.Body, 5<<20)).Decode(&result); err != nil {
			return nil, fmt.Errorf("failed to decode slack channels response: %w", err)
		}
		if !result.OK {
			return nil, slackError(result.Error)
		}

		for _, ch := range result.Channels {
			channels = append(channels, SlackChannel(ch))
		}

		if result.ResponseMetadata.NextCursor == "" {
			break
		}
		cursor = result.ResponseMetadata.NextCursor
	}

	return channels, nil
}
