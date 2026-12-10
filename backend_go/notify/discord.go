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
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// ErrDiscordUnauthorized is returned when a Discord API call gets a 401,
// indicating the access token is expired or revoked.
var ErrDiscordUnauthorized = errors.New("discord: unauthorized (token expired or revoked)")

var discordAPIBase = "https://discord.com/api/v10"

// maxDiscordMessageRunes is Discord's hard limit on message content, counted in
// characters rather than bytes. Exceeding it is rejected with a 400.
const maxDiscordMessageRunes = 2000

// DiscordHTTP provides shared HTTP plumbing for Discord API calls.
// Both DiscordAlerter and DiscordClient embed this so they can share
// a single HTTP client and bot token.
type DiscordHTTP struct {
	token   string
	client  *http.Client
	baseURL string // override for testing; defaults to discordAPIBase
}

// NewDiscordHTTP creates shared Discord HTTP plumbing with the given bot token.
func NewDiscordHTTP(botToken string) *DiscordHTTP {
	return &DiscordHTTP{
		token: botToken,
		client: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

// SetBaseURL overrides the Discord API base URL. Intended for testing.
func (d *DiscordHTTP) SetBaseURL(url string) {
	d.baseURL = url
}

// apiBase returns the base URL for Discord API calls.
func (d *DiscordHTTP) apiBase() string {
	if d.baseURL != "" {
		return d.baseURL
	}
	return discordAPIBase
}

// botRequest builds a bot-authenticated request to the Discord API. A non-nil
// payload is sent as the JSON body.
func (d *DiscordHTTP) botRequest(ctx context.Context, method, path string, payload any) (*http.Request, error) {
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, d.apiBase()+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bot "+d.token)
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

// do sends req and, on 200, decodes up to limit bytes of JSON into out (nil
// discards the body). Any other status becomes a readError error; the status
// is also returned so callers can special-case it (ListUserGuilds maps 401).
func (d *DiscordHTTP) do(req *http.Request, what string, limit int64, out any) (int, error) {
	resp, err := d.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("discord %s request failed: %w", what, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, d.readError(resp)
	}
	if out != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, limit)).Decode(out); err != nil {
			return resp.StatusCode, fmt.Errorf("failed to decode discord %s response: %w", what, err)
		}
	}
	return resp.StatusCode, nil
}

// readError extracts an error message from a non-OK Discord API response.
func (d *DiscordHTTP) readError(resp *http.Response) error {
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if err != nil {
		return fmt.Errorf("discord API error (status %d, body unreadable: %v)", resp.StatusCode, err)
	}
	return fmt.Errorf("discord API error (status %d): %s", resp.StatusCode, string(body))
}

// ── DiscordAlerter ──────────────────────────────────────────────────────────

// DiscordAlerter is the Discord Adapter: it sends alerts via the Discord Bot API.
// It supports both DMs (via discord user ID) and channel messages.
type DiscordAlerter struct {
	*DiscordHTTP
}

// NewDiscordAlerter creates a Discord alerter using the given shared HTTP plumbing.
func NewDiscordAlerter(h *DiscordHTTP) *DiscordAlerter {
	return &DiscordAlerter{DiscordHTTP: h}
}

// herePrefix returns the @here mention used when alerting a channel. DMs get
// no prefix — there is nobody else in the conversation to notify.
func herePrefix(channelID string) string {
	if channelID != "" {
		return "@here\n"
	}
	return ""
}

// allowedMentions tells Discord which mentions in a message may ping. Down and
// recovery alerts to a channel keep their own @here, so "everyone" is parsed
// for those; a custom alert carries service-reported text and parses nothing,
// so @everyone, @here, <@user> and <@&role> in it render as plain text.
func allowedMentions(pingChannel bool) map[string]any {
	parse := []string{}
	if pingChannel {
		parse = append(parse, "everyone")
	}
	return map[string]any{"parse": parse}
}

// outageMessage builds a Discord down/recovery message with an optional @here
// prefix (added when sending to a channel rather than a DM).
func outageMessage(template string, ac AlertContext) string {
	return fmt.Sprintf(template,
		herePrefix(ac.DiscordChannelID),
		ac.MonitorName,
		ac.MonitorName,
		formatAlertTime(ac.OccurredAt),
	)
}

const (
	downTemplate = "%s**dogGO Alert: %s is DOWN**\n\n" +
		"Monitor \"%s\" has stopped sending heartbeats and has been marked as **DOWN**.\n\n" +
		"Detected at: %s\n\n" +
		"Please check the status of your service."

	recoveryTemplate = "%s**dogGO Recovery: %s is back online**\n\n" +
		"Monitor \"%s\" is back online and sending heartbeats again.\n\n" +
		"Recovered at: %s"
)

// discordMessage is one rendered Discord alert. ping lets the message's own
// @here notify the channel (see allowedMentions).
type discordMessage struct {
	content string
	ping    bool
}

// discordTemplates renders each alert kind for Discord. Only down and recovery
// alerts to a channel carry @here and may ping. A custom alert deliberately
// does not claim the monitor is down — heartbeats are still arriving — and its
// text is service-reported, so nothing in it may ping; its bold header is
// Discord-specific, the body underneath is shared via customAlertBody.
var discordTemplates = byKind[func(ac AlertContext) discordMessage]{
	func(ac AlertContext) discordMessage { // down
		return discordMessage{outageMessage(downTemplate, ac), ac.DiscordChannelID != ""}
	},
	func(ac AlertContext) discordMessage { // recovery
		return discordMessage{outageMessage(recoveryTemplate, ac), ac.DiscordChannelID != ""}
	},
	func(ac AlertContext) discordMessage { // custom
		header := fmt.Sprintf("**dogGO Notice: %s reported an issue**\n\n", ac.MonitorName)
		return discordMessage{header + customAlertBody(ac.MonitorName, ac.ServiceStatus, ac.ServiceMessage, ac.OccurredAt, "\n\n"), false}
	},
	func(ac AlertContext) discordMessage { // monitoring gap
		return discordMessage{gapMessage(ac.MonitorName), false}
	},
}

// Channel returns ChannelDiscord.
func (d *DiscordAlerter) Channel() string { return ChannelDiscord }

// Deliver sends a kind alert to ac.DiscordChannelID, or, when that is empty,
// as a DM to ac.DiscordUserID. Errors are classified (see Classify): neither
// target set is unavailable; Discord's reply status decides the rest.
func (d *DiscordAlerter) Deliver(ctx context.Context, kind string, ac AlertContext) error {
	render, err := discordTemplates.get(kind)
	if err != nil {
		return permanent(err)
	}
	m := render(ac)
	return d.send(ctx, ac.DiscordUserID, ac.DiscordChannelID, m.content, m.ping)
}

// send delivers a message to the given channel or DM. If channelID is empty,
// it opens a DM channel with discordUserID first.
func (d *DiscordAlerter) send(ctx context.Context, discordUserID, channelID, content string, pingChannel bool) error {
	if err := ctx.Err(); err != nil {
		return transient(fmt.Errorf("context cancelled before sending discord alert: %w", err))
	}

	targetChannelID := channelID

	// If no channel specified, open a DM channel with the user.
	if targetChannelID == "" {
		if discordUserID == "" {
			return unavailable(errors.New("discord alert: no channel ID set and user has not linked Discord (sign in with Discord to enable DM alerts)"))
		}
		dmChannelID, err := d.createDMChannel(ctx, discordUserID)
		if err != nil {
			return fmt.Errorf("discord alert: failed to create DM channel: %w", err)
		}
		targetChannelID = dmChannelID
	}

	return d.sendMessage(ctx, targetChannelID, content, pingChannel)
}

// createDMChannel opens a DM channel with the given user. The Discord API
// returns the existing DM channel if one already exists (idempotent).
func (d *DiscordAlerter) createDMChannel(ctx context.Context, userID string) (string, error) {
	req, err := d.botRequest(ctx, http.MethodPost, "/users/@me/channels", map[string]string{"recipient_id": userID})
	if err != nil {
		return "", err
	}
	var result struct {
		ID string `json:"id"`
	}
	if status, err := d.do(req, "DM create", 1<<20, &result); err != nil {
		return "", classifyDiscordStatus(status, err)
	}
	return result.ID, nil
}

// truncateRunes caps s at maxRunes characters, appending an ellipsis so a cut
// message is visibly incomplete. Slicing by byte would split a multi-byte
// character; Discord counts characters, so the budget is counted the same way.
func truncateRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	const ellipsis = "…"
	return string(runes[:maxRunes-len([]rune(ellipsis))]) + ellipsis
}

// sendMessage posts a message to a Discord channel.
func (d *DiscordAlerter) sendMessage(ctx context.Context, channelID, content string, pingChannel bool) error {
	if !validSnowflake(channelID) {
		return permanent(fmt.Errorf("discord: invalid channel ID %q", channelID))
	}

	// A service-reported message is capped at 2000 bytes on ingest, which the
	// surrounding template can push past Discord's 2000-character limit. Cut
	// here rather than let Discord reject the whole alert.
	content = truncateRunes(content, maxDiscordMessageRunes)

	req, err := d.botRequest(ctx, http.MethodPost, "/channels/"+channelID+"/messages",
		map[string]any{"content": content, "allowed_mentions": allowedMentions(pingChannel)})
	if err != nil {
		return err
	}
	if status, err := d.do(req, "send message", 0, nil); err != nil {
		return classifyDiscordStatus(status, err)
	}
	return nil
}

// ── DiscordClient ───────────────────────────────────────────────────────────

// Guild represents a Discord guild (server) the bot is a member of.
type Guild struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Icon string `json:"icon"`
}

// Channel represents a Discord channel within a guild.
type Channel struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Type     int    `json:"type"`
	Position int    `json:"position"`
}

// GuildChannels pairs a guild with its text channels.
type GuildChannels struct {
	Guild    Guild     `json:"guild"`
	Channels []Channel `json:"channels"`
}

const (
	channelTypeText         = 0
	channelTypeAnnouncement = 5
	maxConcurrentFetches    = 5
)

// DiscordClient provides read-only Discord API operations for listing
// guilds and channels the bot has access to.
type DiscordClient struct {
	*DiscordHTTP

	mu        sync.RWMutex
	cache     []GuildChannels
	cacheTime time.Time
	cacheTTL  time.Duration
	sfGroup   singleflight.Group // coalesces concurrent cache-miss fetches
}

// NewDiscordClient creates a Discord client using the given shared HTTP plumbing.
func NewDiscordClient(h *DiscordHTTP) *DiscordClient {
	return &DiscordClient{
		DiscordHTTP: h,
		cacheTTL:    60 * time.Second,
	}
}

// ListGuildChannels returns all guilds the bot is in with their text channels.
// Results are cached for the configured TTL. Concurrent cache-miss requests
// are coalesced via singleflight to prevent stampedes.
func (c *DiscordClient) ListGuildChannels(ctx context.Context) ([]GuildChannels, error) {
	c.mu.RLock()
	if c.cache != nil && time.Since(c.cacheTime) < c.cacheTTL {
		result := make([]GuildChannels, len(c.cache))
		copy(result, c.cache)
		c.mu.RUnlock()
		return result, nil
	}
	c.mu.RUnlock()

	// Coalesce concurrent fetches — only one goroutine hits the Discord API.
	v, err, _ := c.sfGroup.Do("list", func() (any, error) {
		// Double-check cache after winning the singleflight race.
		c.mu.RLock()
		if c.cache != nil && time.Since(c.cacheTime) < c.cacheTTL {
			result := make([]GuildChannels, len(c.cache))
			copy(result, c.cache)
			c.mu.RUnlock()
			return result, nil
		}
		c.mu.RUnlock()

		return c.fetchAllGuildChannels(ctx)
	})
	if err != nil {
		return nil, err
	}
	result, ok := v.([]GuildChannels)
	if !ok {
		return nil, fmt.Errorf("internal error: unexpected cache type %T", v)
	}
	return result, nil
}

// fetchAllGuildChannels fetches guilds and their channels from the Discord API.
// Note: GET /users/@me/guilds returns at most 200 guilds (Discord API limit).
// For a monitoring bot this is sufficient; pagination is not implemented.
func (c *DiscordClient) fetchAllGuildChannels(ctx context.Context) ([]GuildChannels, error) {
	guilds, err := c.fetchGuilds(ctx)
	if err != nil {
		return nil, fmt.Errorf("discord: failed to list guilds: %w", err)
	}

	result := make([]GuildChannels, len(guilds))
	errs := make([]error, len(guilds))
	sem := make(chan struct{}, maxConcurrentFetches)
	var wg sync.WaitGroup

	for i, guild := range guilds {
		wg.Add(1)
		go func(idx int, g Guild) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			channels, fetchErr := c.fetchGuildChannels(ctx, g.ID)
			if fetchErr != nil {
				errs[idx] = fmt.Errorf("discord: failed to list channels for guild %q: %w", g.Name, fetchErr)
				return
			}
			result[idx] = GuildChannels{Guild: g, Channels: filterTextChannels(channels)}
		}(i, guild)
	}
	wg.Wait()

	for _, e := range errs {
		if e != nil {
			return nil, e
		}
	}

	c.mu.Lock()
	c.cache = result
	c.cacheTime = time.Now()
	c.mu.Unlock()

	return result, nil
}

// fetchGuilds calls GET /users/@me/guilds.
func (c *DiscordClient) fetchGuilds(ctx context.Context) ([]Guild, error) {
	req, err := c.botRequest(ctx, http.MethodGet, "/users/@me/guilds", nil)
	if err != nil {
		return nil, err
	}
	var guilds []Guild
	if _, err := c.do(req, "guilds", 5<<20, &guilds); err != nil {
		return nil, err
	}
	return guilds, nil
}

// fetchGuildChannels calls GET /guilds/{id}/channels.
func (c *DiscordClient) fetchGuildChannels(ctx context.Context, guildID string) ([]Channel, error) {
	if !validSnowflake(guildID) {
		return nil, fmt.Errorf("discord: invalid guild ID %q", guildID)
	}

	req, err := c.botRequest(ctx, http.MethodGet, "/guilds/"+guildID+"/channels", nil)
	if err != nil {
		return nil, err
	}
	var channels []Channel
	if _, err := c.do(req, "guild channels", 5<<20, &channels); err != nil {
		return nil, err
	}
	return channels, nil
}

// filterTextChannels returns only text (type 0) and announcement (type 5) channels,
// sorted by position.
func filterTextChannels(channels []Channel) []Channel {
	var filtered []Channel
	for _, ch := range channels {
		if ch.Type == channelTypeText || ch.Type == channelTypeAnnouncement {
			filtered = append(filtered, ch)
		}
	}
	return filtered
}

// validSnowflake checks that a Discord snowflake ID contains only ASCII digits.
// Discord IDs are always numeric; rejecting non-numeric strings prevents path
// traversal when IDs are concatenated into API URL paths.
func validSnowflake(id string) bool {
	if id == "" {
		return false
	}
	for i := range len(id) {
		if id[i] < '0' || id[i] > '9' {
			return false
		}
	}
	return true
}

// ── User-token operations ───────────────────────────────────────────────────

// ListUserGuilds fetches guilds the user is a member of using their OAuth
// access token (Bearer auth, not Bot auth). Returns ErrDiscordUnauthorized
// on 401 so the caller can attempt a token refresh.
func (c *DiscordClient) ListUserGuilds(ctx context.Context, accessToken string) ([]Guild, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.apiBase()+"/users/@me/guilds", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)

	var guilds []Guild
	status, err := c.do(req, "user guilds", 5<<20, &guilds)
	if status == http.StatusUnauthorized {
		return nil, ErrDiscordUnauthorized
	}
	if err != nil {
		return nil, err
	}
	return guilds, nil
}

// TokenResponse holds the tokens returned by Discord's OAuth2 token endpoint.
type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	TokenType    string `json:"token_type"`
}

// RefreshToken exchanges a refresh token for a new access/refresh token pair
// via Discord's OAuth2 token endpoint.
func (d *DiscordHTTP) RefreshToken(ctx context.Context, refreshToken, clientID, clientSecret string) (*TokenResponse, error) {
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.apiBase()+"/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	var tokens TokenResponse
	if _, err := d.do(req, "token refresh", 1<<20, &tokens); err != nil {
		return nil, err
	}
	return &tokens, nil
}
