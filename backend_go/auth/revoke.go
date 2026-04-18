// Package auth — provider token revocation.
//
// RevokeProviderToken revokes an OAuth access token at the upstream provider
// (Discord, GitHub, or Google) so that a subsequent re-link forces a fresh
// consent screen instead of silently re-authorizing the user with the same
// grant. All revocation calls are best-effort: callers are expected to log
// failures and continue.
package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// revokeHTTPClient is the shared client used for all revocation calls.
// Package-level so the call site stays a single line and there is no
// per-provider plumbing scattered across the notify package.
var revokeHTTPClient = &http.Client{Timeout: 10 * time.Second}

// revokeEndpoints is overridden in tests via SetRevokeEndpoints to point at
// httptest servers. Production values are the real provider URLs.
// GitHub uses DELETE /applications/{client_id}/grant with the access token in the JSON body.
var revokeEndpoints = struct {
	Discord string
	GitHub  string // expects %s for the client_id
	Google  string
}{
	Discord: "https://discord.com/api/oauth2/token/revoke",
	GitHub:  "https://api.github.com/applications/%s/grant",
	Google:  "https://oauth2.googleapis.com/revoke",
}

// SetRevokeEndpoints overrides the upstream URLs. Tests only.
func SetRevokeEndpoints(discord, github, google string) (restore func()) {
	prev := revokeEndpoints
	revokeEndpoints.Discord = discord
	revokeEndpoints.GitHub = github
	revokeEndpoints.Google = google
	return func() { revokeEndpoints = prev }
}

// RevokeProviderToken revokes accessToken at the upstream OAuth provider.
// Returns nil for unknown providers (no-op) and on success. Returns an error
// only when the HTTP call fails or the upstream returns a non-2xx status —
// callers may log and discard.
func RevokeProviderToken(ctx context.Context, provider, accessToken string) error {
	if accessToken == "" {
		return nil
	}

	switch provider {
	case "discord":
		return revokeDiscord(ctx, accessToken)
	case "github":
		return revokeGitHub(ctx, accessToken)
	case "google":
		return revokeGoogle(ctx, accessToken)
	default:
		return nil
	}
}

func revokeDiscord(ctx context.Context, token string) error {
	clientID := os.Getenv("DISCORD_CLIENT_ID")
	clientSecret := os.Getenv("DISCORD_CLIENT_SECRET")
	if clientID == "" || clientSecret == "" {
		return fmt.Errorf("revoke discord: missing client credentials")
	}
	form := url.Values{}
	form.Set("token", token)
	form.Set("token_type_hint", "access_token")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, revokeEndpoints.Discord, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("revoke discord: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(clientID, clientSecret)
	return doRevoke(req, "discord")
}

func revokeGitHub(ctx context.Context, token string) error {
	clientID := os.Getenv("GH_CLIENT_ID")
	clientSecret := os.Getenv("GH_CLIENT_SECRET")
	if clientID == "" || clientSecret == "" {
		return fmt.Errorf("revoke github: missing client credentials")
	}
	body, _ := json.Marshal(map[string]string{"access_token": token})
	endpoint := fmt.Sprintf(revokeEndpoints.GitHub, url.PathEscape(clientID))
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return fmt.Errorf("revoke github: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(clientID, clientSecret)
	return doRevoke(req, "github")
}

func revokeGoogle(ctx context.Context, token string) error {
	form := url.Values{}
	form.Set("token", token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, revokeEndpoints.Google, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("revoke google: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return doRevoke(req, "google")
}

func doRevoke(req *http.Request, provider string) error {
	resp, err := revokeHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("revoke %s: %w", provider, err)
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); _ = resp.Body.Close() }()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return fmt.Errorf("revoke %s: upstream status %d", provider, resp.StatusCode)
}
