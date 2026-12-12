package handlers

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"watchemgo/db/sqlc"
	"watchemgo/encrypt"
)

// LinkReturnCookie is the short-lived cookie that records where to redirect
// the user after an OAuth link flow completes. Allow-listed values:
// "monitors" (the only non-default destination today). Anything else falls
// back to the home/settings page.
const LinkReturnCookie = "watchemgo_link_return"

// TokenUpdater is the minimal sqlc surface StoreProviderTokens needs.
// Defining it as an interface lets tests inject a mock instead of a real
// *pgxpool.Pool.
type TokenUpdater interface {
	UpdateProviderTokens(ctx context.Context, arg sqlc.UpdateProviderTokensParams) error
}

// SetLinkReturnTo writes the return-to cookie if value is in the allow-list.
// Called when the user initiates an OAuth link flow.
func SetLinkReturnTo(w http.ResponseWriter, value string) {
	if value != "monitors" {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     LinkReturnCookie,
		Value:    value,
		Path:     "/",
		MaxAge:   600,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

// PopLinkReturnTo reads the return-to cookie (if any) and clears it.
// Returns the value when present and allow-listed, "" otherwise.
func PopLinkReturnTo(w http.ResponseWriter, r *http.Request) string {
	c, err := r.Cookie(LinkReturnCookie)
	if err != nil {
		return ""
	}
	http.SetCookie(w, &http.Cookie{
		Name:     LinkReturnCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
	if c.Value != "monitors" {
		return ""
	}
	return c.Value
}

// LinkRedirectURL builds the post-link redirect path, appending return_to
// when the user came from the monitors page so the frontend can re-open the
// add/edit-service modal instead of the settings modal.
func LinkRedirectURL(w http.ResponseWriter, r *http.Request, base string) string {
	rt := PopLinkReturnTo(w, r)
	if rt == "" {
		return base
	}
	if strings.Contains(base, "?") {
		return base + "&return_to=" + url.QueryEscape(rt)
	}
	return base + "?return_to=" + url.QueryEscape(rt)
}

// StoreProviderTokens encrypts and persists a provider's OAuth tokens. An
// empty refreshToken is stored as NULL. Discord tokens enable channel-picker
// guild filtering; GitHub/Google tokens let unlink revoke the upstream grant
// (forcing a fresh consent screen on re-link).
func StoreProviderTokens(ctx context.Context, q TokenUpdater, uid uuid.UUID, provider, accessToken, refreshToken string) error {
	encAccess, err := encrypt.Encrypt([]byte(accessToken))
	if err != nil {
		return err
	}
	var encRefresh pgtype.Text
	if refreshToken != "" {
		enc, err := encrypt.Encrypt([]byte(refreshToken))
		if err != nil {
			return err
		}
		encRefresh = pgtype.Text{String: enc, Valid: true}
	}
	return q.UpdateProviderTokens(ctx, sqlc.UpdateProviderTokensParams{
		UserID:       uid,
		Provider:     provider,
		AccessToken:  pgtype.Text{String: encAccess, Valid: true},
		RefreshToken: encRefresh,
	})
}

// ConsentRewriter is a ResponseWriter shim that rewrites the Location header
// before the status is written, replacing Discord's hard-coded "prompt=none"
// (see goth/providers/discord/discord.go) with "prompt=consent" so that an
// unlink → re-link flow always forces a real consent screen. Google's prompt
// is set via provider.SetPrompt in auth.InitAuth; GitHub does not honor a
// prompt parameter at all.
type ConsentRewriter struct {
	http.ResponseWriter
}

func (c *ConsentRewriter) WriteHeader(status int) {
	if loc := c.Header().Get("Location"); loc != "" {
		c.Header().Set("Location", strings.Replace(loc, "prompt=none", "prompt=consent", 1))
	}
	c.ResponseWriter.WriteHeader(status)
}
