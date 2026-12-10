package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
// Method-specific response types embed it.
type slackResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func (r *slackResponse) apiError() error {
	if r.OK {
		return nil
	}
	return slackError(r.Error)
}

// slackResult is any response type embedding slackResponse.
type slackResult interface{ apiError() error }

// call sends a bot-authenticated request to a Slack API method, decodes up to
// limit bytes of the response into out, and returns the API error when
// "ok" is false. A non-nil payload is sent as the JSON body.
func (s *SlackHTTP) call(ctx context.Context, httpMethod, method, query, botToken string, payload any, limit int64, out slackResult) error {
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("slack %s: marshal request: %w", method, err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, httpMethod, s.apiBase()+"/"+method+query, body)
	if err != nil {
		return fmt.Errorf("slack %s: create request: %w", method, err)
	}
	req.Header.Set("Authorization", "Bearer "+botToken)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return transient(fmt.Errorf("slack %s request failed: %w", method, err))
	}
	defer func() { _ = resp.Body.Close() }()

	// Slack reports API errors in a 200 body; any other status (429 rate
	// limit, 5xx outage) means Slack itself is unavailable.
	if resp.StatusCode != http.StatusOK {
		return transient(fmt.Errorf("slack %s: HTTP status %d", method, resp.StatusCode))
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, limit)).Decode(out); err != nil {
		return transient(fmt.Errorf("failed to decode slack %s response: %w", method, err))
	}
	return out.apiError()
}

// slackPermanentErrors are the Slack API error codes for an alert that can
// never be delivered as configured: the channel is gone or the bot can't post
// to it, or the workspace token is no longer valid. Every other code,
// including "ratelimited", is treated as transient.
var slackPermanentErrors = map[string]bool{
	"channel_not_found": true,
	"not_in_channel":    true,
	"is_archived":       true,
	"invalid_auth":      true,
	"not_authed":        true,
	"account_inactive":  true,
	"token_revoked":     true,
	"token_expired":     true,
	"missing_scope":     true,
	"no_permission":     true,
}

// slackError normalizes a Slack API error field into a formatted error,
// classified by slackPermanentErrors.
func slackError(errField string) error {
	if errField == "" {
		errField = "unknown error"
	}
	err := fmt.Errorf("slack API error: %s", errField)
	if slackPermanentErrors[errField] {
		return permanent(err)
	}
	return transient(err)
}

// ── SlackAlerter ────────────────────────────────────────────────────────────

// SlackAlerter is the Slack Adapter: it sends alerts via the Slack Bot API.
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

func slackAlertMessage(template string, ac AlertContext) string {
	return fmt.Sprintf(template,
		ac.MonitorName,
		ac.MonitorName,
		formatAlertTime(ac.OccurredAt),
	)
}

// slackTemplates renders each alert kind for Slack. Only the down alert
// carries <!channel>. A custom alert is a warning, not an outage (heartbeats
// are still arriving); its monitor name, status and message pass through
// slackEscaper so they cannot ping or link, and its :warning: header is
// Slack-specific, the body underneath is shared via customAlertBody.
var slackTemplates = byKind[func(ac AlertContext) string]{
	func(ac AlertContext) string { return slackAlertMessage(slackDownTemplate, ac) },     // down
	func(ac AlertContext) string { return slackAlertMessage(slackRecoveryTemplate, ac) }, // recovery
	func(ac AlertContext) string { // custom
		name, status, message := slackEscaper.Replace(ac.MonitorName), slackEscaper.Replace(ac.ServiceStatus), slackEscaper.Replace(ac.ServiceMessage)
		header := fmt.Sprintf(":warning: *dogGO Notice: %s reported an issue*\n\n", name)
		return header + customAlertBody(name, status, message, ac.OccurredAt, "\n\n")
	},
	func(ac AlertContext) string { return gapMessage(ac.MonitorName) }, // monitoring gap
}

// Channel returns ChannelSlack.
func (a *SlackAlerter) Channel() string { return ChannelSlack }

// Deliver posts a kind alert to ac.SlackChannelID using the workspace's
// encrypted bot token (ac.SlackBotToken), which is decrypted before use.
func (a *SlackAlerter) Deliver(ctx context.Context, kind string, ac AlertContext) error {
	render, err := slackTemplates.get(kind)
	if err != nil {
		return permanent(err)
	}
	return a.send(ctx, ac.SlackChannelID, ac.SlackBotToken, render(ac))
}

func (a *SlackAlerter) send(ctx context.Context, channelID, encryptedBotToken, text string) error {
	if err := ctx.Err(); err != nil {
		return transient(fmt.Errorf("context cancelled before sending slack alert: %w", err))
	}

	if encryptedBotToken == "" {
		return unavailable(errors.New("slack alert: no bot token provided (Slack workspace not connected)"))
	}
	if !ValidSlackChannelID(channelID) {
		return permanent(fmt.Errorf("slack alert: invalid channel ID: %s", channelID))
	}

	// A token that no longer decrypts (encryption key rotated, corrupt row)
	// will not decrypt on a later attempt either.
	tokenBytes, err := encrypt.DecryptNoTTL(encryptedBotToken)
	if err != nil {
		return permanent(fmt.Errorf("slack alert: failed to decrypt bot token: %w", err))
	}

	return a.call(ctx, http.MethodPost, "chat.postMessage", "", string(tokenBytes),
		map[string]string{"channel": channelID, "text": text}, 1<<20, &slackResponse{})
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
	slackResponse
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
	slackResponse
	TeamID   string `json:"team_id"`
	TeamName string `json:"team"`
}

// GetTeamName calls auth.test to retrieve the workspace name for the given bot token.
func (c *SlackClient) GetTeamName(ctx context.Context, botToken string) (string, error) {
	var result slackAuthTestResponse
	if err := c.call(ctx, http.MethodPost, "auth.test", "", botToken, nil, 1<<20, &result); err != nil {
		return "", err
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
		query := "?types=public_channel,private_channel&exclude_archived=true&limit=200"
		if cursor != "" {
			query += "&cursor=" + url.QueryEscape(cursor)
		}

		var result slackChannelResponse
		if err := c.call(ctx, http.MethodGet, "conversations.list", query, botToken, nil, 5<<20, &result); err != nil {
			return nil, err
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
