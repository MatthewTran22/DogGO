package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"watchemgo/db/sqlc"
	"watchemgo/encrypt"
	"watchemgo/notify"
)

// slackWorkspaceIDRe matches a valid Slack team/workspace ID (alphanumeric uppercase, 1-20 chars).
var slackWorkspaceIDRe = regexp.MustCompile(`^[A-Z0-9]{1,20}$`)

// SlackQuerier defines the database methods used by SlackHandler.
type SlackQuerier interface {
	ListSlackInstallations(ctx context.Context, userID uuid.UUID) ([]sqlc.ListSlackInstallationsRow, error)
	GetSlackInstallationToken(ctx context.Context, arg sqlc.GetSlackInstallationTokenParams) (string, error)
	UpsertSlackInstallation(ctx context.Context, arg sqlc.UpsertSlackInstallationParams) error
	DeleteSlackInstallation(ctx context.Context, arg sqlc.DeleteSlackInstallationParams) (pgconn.CommandTag, error)
}

// slackOAuthURL is the Slack OAuth v2 authorization endpoint.
var slackOAuthURL = "https://slack.com/oauth/v2/authorize"

// slackTokenURL is the Slack OAuth v2 token endpoint.
var slackTokenURL = "https://slack.com/api/oauth.v2.access"

// SlackHandler handles Slack workspace installation and channel listing.
type SlackHandler struct {
	Client       *notify.SlackClient
	Queries      SlackQuerier
	HTTPClient   *http.Client // used for OAuth token exchange; defaults to a 10s-timeout client
	ClientID     string
	ClientSecret string
	CallbackURL  string
}

// slackHTTPClient returns the configured HTTP client, or a default with a 10s timeout.
func (h *SlackHandler) slackHTTPClient() *http.Client {
	if h.HTTPClient != nil {
		return h.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// slackOAuthStateTTL is the maximum age for a Slack OAuth state token.
const slackOAuthStateTTL = 10 * time.Minute

// Install redirects the user to Slack's OAuth v2 authorization page to install
// the bot in their workspace. A CSRF state token (encrypted user ID with TTL)
// is included and validated in Callback.
func (h *SlackHandler) Install(w http.ResponseWriter, r *http.Request) {
	if h.ClientID == "" {
		http.Error(w, "Slack integration not configured", http.StatusServiceUnavailable)
		return
	}

	uid, ok := userID(w, r)
	if !ok {
		return
	}

	// Encrypt the user ID as a short-lived state token for CSRF protection.
	state, err := encrypt.Encrypt([]byte(uid.String()))
	if err != nil {
		log.Printf("slack: failed to generate state token: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	params := url.Values{
		"client_id":    {h.ClientID},
		"scope":        {"chat:write,channels:read,groups:read"},
		"redirect_uri": {h.CallbackURL},
		"state":        {state},
	}
	// Allow callers to target a specific workspace via ?team=TEAM_ID.
	if team := r.URL.Query().Get("team"); team != "" && slackWorkspaceIDRe.MatchString(team) {
		params.Set("team", team)
	}
	// Stash a return-to cookie if the install was initiated from the
	// add/edit-monitor modal so Callback can redirect back to /monitors
	// instead of the default landing page. Mirrors beginAuthHandler in main.go.
	SetLinkReturnTo(w, r.URL.Query().Get("return_to"))
	http.Redirect(w, r, slackOAuthURL+"?"+params.Encode(), http.StatusTemporaryRedirect)
}

// slackOAuthResponse is the response from Slack's oauth.v2.access endpoint.
type slackOAuthResponse struct {
	OK          bool   `json:"ok"`
	Error       string `json:"error,omitempty"`
	AccessToken string `json:"access_token"`
	Team        struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"team"`
}

// Callback handles the OAuth v2 callback from Slack. It exchanges the
// authorization code for a bot token and stores it (encrypted).
// The state parameter is validated to prevent CSRF attacks.
func (h *SlackHandler) Callback(w http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	if code == "" {
		http.Error(w, "missing code parameter", http.StatusBadRequest)
		return
	}

	uid, ok := userID(w, r)
	if !ok {
		return
	}

	// Validate CSRF state token.
	state := r.URL.Query().Get("state")
	if state == "" {
		http.Error(w, "missing state parameter", http.StatusBadRequest)
		return
	}
	stateUID, err := encrypt.Decrypt(state, slackOAuthStateTTL)
	if err != nil {
		log.Printf("slack: invalid or expired state token: %v", err)
		http.Error(w, "invalid or expired state", http.StatusForbidden)
		return
	}
	if string(stateUID) != uid.String() {
		log.Printf("slack: state user mismatch: got %s, want %s", string(stateUID), uid)
		http.Error(w, "state mismatch", http.StatusForbidden)
		return
	}

	// Exchange code for bot token.
	tokenResp, err := h.exchangeCode(r.Context(), code)
	if err != nil {
		log.Printf("slack: oauth exchange failed: %v", err)
		http.Error(w, "failed to complete Slack installation", http.StatusInternalServerError)
		return
	}

	// Encrypt and store the bot token.
	encToken, err := encrypt.Encrypt([]byte(tokenResp.AccessToken))
	if err != nil {
		log.Printf("slack: failed to encrypt bot token: %v", err)
		http.Error(w, "encryption error", http.StatusInternalServerError)
		return
	}

	if err := h.Queries.UpsertSlackInstallation(r.Context(), sqlc.UpsertSlackInstallationParams{
		UserID:   uid,
		TeamID:   tokenResp.Team.ID,
		TeamName: tokenResp.Team.Name,
		BotToken: encToken,
	}); err != nil {
		log.Printf("slack: failed to store installation for user %s: %v", uid, err)
		http.Error(w, "failed to save Slack installation", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, LinkRedirectURL(w, r, "/?linked=slack"), http.StatusTemporaryRedirect)
}

// exchangeCode exchanges an OAuth code for a bot token at Slack's token endpoint.
func (h *SlackHandler) exchangeCode(ctx context.Context, code string) (*slackOAuthResponse, error) {
	form := url.Values{
		"code":          {code},
		"client_id":     {h.ClientID},
		"client_secret": {h.ClientSecret},
		"redirect_uri":  {h.CallbackURL},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, slackTokenURL,
		strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := h.slackHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("slack token request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var result slackOAuthResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode slack token response: %w", err)
	}
	if !result.OK {
		return nil, fmt.Errorf("slack oauth error: %s", result.Error)
	}
	return &result, nil
}

// slackChannelsResponse is the JSON response for the ListChannels endpoint.
type slackChannelsResponse struct {
	Installed bool                  `json:"installed"`
	Channels  []notify.SlackChannel `json:"channels"`
}

// ListChannels returns the Slack channels available to the installed bot for
// a specific workspace. Requires ?workspace_id=TXXXXX query param.
func (h *SlackHandler) ListChannels(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}

	workspaceID := r.URL.Query().Get("workspace_id")
	if workspaceID == "" {
		http.Error(w, "missing workspace_id parameter", http.StatusBadRequest)
		return
	}
	if !slackWorkspaceIDRe.MatchString(workspaceID) {
		http.Error(w, "invalid workspace_id format", http.StatusBadRequest)
		return
	}

	// Short-circuit if Slack client isn't configured (avoids unnecessary decrypt).
	if h.Client == nil {
		writeJSON(w, http.StatusOK, slackChannelsResponse{
			Installed: true,
			Channels:  []notify.SlackChannel{},
		})
		return
	}

	// Load encrypted bot token from slack_installations.
	encToken, err := h.Queries.GetSlackInstallationToken(r.Context(), sqlc.GetSlackInstallationTokenParams{
		UserID: uid,
		TeamID: workspaceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "workspace not found", http.StatusNotFound)
		return
	}
	if err != nil {
		log.Printf("slack: failed to load token for user %s workspace %s: %v", uid, workspaceID, err)
		http.Error(w, "failed to load Slack token", http.StatusInternalServerError)
		return
	}

	// Decrypt the bot token.
	tokenBytes, err := encrypt.DecryptNoTTL(encToken)
	if err != nil {
		log.Printf("slack: failed to decrypt token for user %s: %v", uid, err)
		http.Error(w, "failed to decrypt Slack token", http.StatusInternalServerError)
		return
	}

	channels, err := h.Client.ListChannels(r.Context(), string(tokenBytes))
	if err != nil {
		log.Printf("slack: failed to list channels: %v", err)
		http.Error(w, "failed to fetch Slack channels", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, slackChannelsResponse{
		Installed: true,
		Channels:  channels,
	})
}

// slackWorkspaceResponse is a single workspace entry in ListWorkspaces.
type slackWorkspaceResponse struct {
	ID        string `json:"id"`
	TeamID    string `json:"team_id"`
	TeamName  string `json:"team_name"`
	CreatedAt string `json:"created_at"`
}

// ListWorkspaces returns the user's installed Slack workspaces.
// For installations with empty team_name (e.g., migrated data), it backfills
// the name from Slack's auth.test API and persists it for future calls.
func (h *SlackHandler) ListWorkspaces(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}

	installations, err := h.Queries.ListSlackInstallations(r.Context(), uid)
	if err != nil {
		log.Printf("slack: failed to list installations for user %s: %v", uid, err)
		http.Error(w, "failed to list workspaces", http.StatusInternalServerError)
		return
	}

	resp := make([]slackWorkspaceResponse, len(installations))
	for i, inst := range installations {
		name := inst.TeamName

		// Backfill empty team_name from Slack API (migrated data).
		if name == "" && h.Client != nil {
			name = h.backfillTeamName(r.Context(), uid, inst.TeamID)
		}

		resp[i] = slackWorkspaceResponse{
			ID:        inst.ID.String(),
			TeamID:    inst.TeamID,
			TeamName:  name,
			CreatedAt: inst.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

// backfillTeamName fetches the workspace name via Slack API, persists it, and
// returns it. Returns the team ID as fallback on any error.
func (h *SlackHandler) backfillTeamName(ctx context.Context, userID uuid.UUID, teamID string) string {
	encToken, err := h.Queries.GetSlackInstallationToken(ctx, sqlc.GetSlackInstallationTokenParams{
		UserID: userID,
		TeamID: teamID,
	})
	if err != nil {
		log.Printf("slack: backfill: failed to load token for team %s: %v", teamID, err)
		return teamID
	}

	tokenBytes, err := encrypt.DecryptNoTTL(encToken)
	if err != nil {
		log.Printf("slack: backfill: failed to decrypt token for team %s: %v", teamID, err)
		return teamID
	}

	name, err := h.Client.GetTeamName(ctx, string(tokenBytes))
	if err != nil {
		log.Printf("slack: backfill: failed to get team name for %s: %v", teamID, err)
		return teamID
	}

	// Re-encrypt token to update the installation with team_name.
	if err := h.Queries.UpsertSlackInstallation(ctx, sqlc.UpsertSlackInstallationParams{
		UserID:   userID,
		TeamID:   teamID,
		TeamName: name,
		BotToken: encToken, // keep existing encrypted token
	}); err != nil {
		log.Printf("slack: backfill: failed to persist team name for %s: %v", teamID, err)
		// Still return the name even if persist fails.
	}

	return name
}

// Uninstall removes a Slack workspace installation for the user.
func (h *SlackHandler) Uninstall(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}

	workspaceID := r.PathValue("workspace_id")
	if workspaceID == "" {
		http.Error(w, "missing workspace_id", http.StatusBadRequest)
		return
	}
	if !slackWorkspaceIDRe.MatchString(workspaceID) {
		http.Error(w, "invalid workspace_id format", http.StatusBadRequest)
		return
	}

	result, err := h.Queries.DeleteSlackInstallation(r.Context(), sqlc.DeleteSlackInstallationParams{
		UserID: uid,
		TeamID: workspaceID,
	})
	if err != nil {
		log.Printf("slack: failed to delete installation for user %s workspace %s: %v", uid, workspaceID, err)
		http.Error(w, "failed to remove workspace", http.StatusInternalServerError)
		return
	}
	if result.RowsAffected() == 0 {
		http.Error(w, "workspace not found", http.StatusNotFound)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
