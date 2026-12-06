package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/markbates/goth/gothic"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/auth"
	"watchemgo/features"
	"watchemgo/handlers"
	"watchemgo/recovery"
)

func decodeJSON(t *testing.T, w *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))
	var out map[string]string
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out), w.Body.String())
	return out
}

func TestLogoutClearsSessionAndRedirects(t *testing.T) {
	setupAuthEnv(t, false)
	user := auth.SessionUser{UserID: uuid.NewString(), Email: "me@example.test", Provider: "github"}
	cookies := sessionCookies(t, user)

	w := httptest.NewRecorder()
	authMux(nil, nil, nil).ServeHTTP(w, newRequest(http.MethodGet, "/auth/github/logout", cookies...))

	require.Equal(t, http.StatusTemporaryRedirect, w.Code, w.Body.String())
	assert.Equal(t, "/", w.Header().Get("Location"))
	appCookie := findCookie(w, "watchemgo_user")
	require.NotNil(t, appCookie, "app session cookie must be expired")
	assert.Negative(t, appCookie.MaxAge)
	gothCookie := findCookie(w, gothic.SessionName)
	require.NotNil(t, gothCookie, "gothic OAuth session must be expired")
	assert.Negative(t, gothCookie.MaxAge)

	// A browser applying the logout response drops both cookies. (The cookie
	// store cannot revoke a replayed copy of the old value server-side.)
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	site, _ := url.Parse("https://doggo.ink/")
	jar.SetCookies(site, cookies)
	jar.SetCookies(site, w.Result().Cookies())
	_, ok := auth.ParseSession(newRequest(http.MethodGet, "/api/me", jar.Cookies(site)...))
	assert.False(t, ok, "browser must hold no app session after logout")
}

func TestLogoutWithoutSessionStillRedirects(t *testing.T) {
	setupAuthEnv(t, false)
	w := httptest.NewRecorder()
	authMux(nil, nil, nil).ServeHTTP(w, newRequest(http.MethodGet, "/auth/google/logout"))
	assert.Equal(t, http.StatusTemporaryRedirect, w.Code)
	assert.Equal(t, "/", w.Header().Get("Location"))
}

func TestBeginAuthRedirectsToProvider(t *testing.T) {
	setupAuthEnv(t, false)
	mux := authMux(nil, nil, nil)

	t.Run("github", func(t *testing.T) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, newRequest(http.MethodGet, "/auth/github"))
		require.Equal(t, http.StatusTemporaryRedirect, w.Code, w.Body.String())
		loc, err := url.Parse(w.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, "github.com", loc.Host)
		assert.Equal(t, "gh-id", loc.Query().Get("client_id"))
		assert.NotEmpty(t, loc.Query().Get("state"))
		assert.NotNil(t, findCookie(w, gothic.SessionName), "OAuth state must be kept in the gothic session")
		assert.Nil(t, findCookie(w, handlers.LinkReturnCookie))
	})

	t.Run("discord forces consent", func(t *testing.T) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, newRequest(http.MethodGet, "/auth/discord"))
		require.Equal(t, http.StatusTemporaryRedirect, w.Code, w.Body.String())
		loc, err := url.Parse(w.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, "consent", loc.Query().Get("prompt"))
	})

	t.Run("return_to=monitors is remembered", func(t *testing.T) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, newRequest(http.MethodGet, "/auth/google?return_to=monitors"))
		require.Equal(t, http.StatusTemporaryRedirect, w.Code, w.Body.String())
		c := findCookie(w, handlers.LinkReturnCookie)
		require.NotNil(t, c)
		assert.Equal(t, "monitors", c.Value)
	})

	t.Run("unlisted return_to is ignored", func(t *testing.T) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, newRequest(http.MethodGet, "/auth/google?return_to=https://evil.example"))
		require.Equal(t, http.StatusTemporaryRedirect, w.Code)
		assert.Nil(t, findCookie(w, handlers.LinkReturnCookie))
	})

	t.Run("unknown provider", func(t *testing.T) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, newRequest(http.MethodGet, "/auth/myspace"))
		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Empty(t, w.Header().Get("Location"))
	})
}

func TestMeHandler(t *testing.T) {
	setupAuthEnv(t, false)
	me := auth.RequireUser(meHandler)
	user := auth.SessionUser{UserID: uuid.NewString(), Email: "me@example.test", Name: "Me", Provider: "google"}

	w := httptest.NewRecorder()
	me(w, newRequest(http.MethodGet, "/api/me", sessionCookies(t, user)...))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/json", w.Header().Get("Content-Type"))
	var got auth.SessionUser
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, user, got)

	w = httptest.NewRecorder()
	me(w, newRequest(http.MethodGet, "/api/me"))
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	// Called without the middleware (no user in context) it still refuses.
	w = httptest.NewRecorder()
	meHandler(w, newRequest(http.MethodGet, "/api/me"))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestConfigHandler(t *testing.T) {
	discordOnly := features.Set{features.Discord: true}
	both := features.Set{features.Discord: true, features.Slack: true}
	for _, tc := range []struct {
		name                     string
		feats                    features.Set
		mock, discordID, slackID string
		want                     map[string]any
	}{
		{"empty", features.Set{}, "false", "", "", map[string]any{"features": []any{}}},
		{"mock mode", features.Set{}, "true", "", "", map[string]any{"features": []any{}, "mock_mode": "true"}},
		{"client ids", both, "false", "d-123", "s-456", map[string]any{"features": []any{"discord", "slack"}, "discord_client_id": "d-123", "slack_client_id": "s-456"}},
		{"slack off hides its client id", discordOnly, "false", "d-123", "s-456", map[string]any{"features": []any{"discord"}, "discord_client_id": "d-123"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MOCK_MODE", tc.mock)
			t.Setenv("DISCORD_CLIENT_ID", tc.discordID)
			t.Setenv("SLACK_CLIENT_ID", tc.slackID)
			w := httptest.NewRecorder()
			configHandler(tc.feats)(w, newRequest(http.MethodGet, "/api/config"))
			assert.Equal(t, http.StatusOK, w.Code)
			var got map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&got))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestHealthHandler(t *testing.T) {
	w := httptest.NewRecorder()
	healthHandler(w, newRequest(http.MethodGet, "/health"))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, map[string]string{"status": "ok"}, decodeJSON(t, w))
}

func TestReadinessHandler(t *testing.T) {
	pool := testPool(t)
	ready := readinessHandler(pool)

	// Migrations applied but recovery not yet committed: not ready.
	w := httptest.NewRecorder()
	ready(w, newRequest(http.MethodGet, "/health/ready"))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Equal(t, map[string]string{"status": "unavailable"}, decodeJSON(t, w))

	m, err := recovery.Start(context.Background(), pool, 0)
	require.NoError(t, err)
	w = httptest.NewRecorder()
	ready(w, newRequest(http.MethodGet, "/health/ready"))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, map[string]string{"status": "ok"}, decodeJSON(t, w))

	// Losing the owner's advisory-lock session drops readiness well before the
	// 15-second lease would. PostgreSQL releases the lock asynchronously after
	// the session closes, so wait briefly instead of checking the same instant
	// (checking immediately was flaky on CI).
	m.Close()
	require.Eventually(t, func() bool {
		w := httptest.NewRecorder()
		ready(w, newRequest(http.MethodGet, "/health/ready"))
		return w.Code == http.StatusServiceUnavailable
	}, 2*time.Second, 10*time.Millisecond, "closing the owner must invalidate readiness before its 15-second lease expires")

	// Database unreachable.
	w = httptest.NewRecorder()
	readinessHandler(closedPool(t))(w, newRequest(http.MethodGet, "/health/ready"))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Equal(t, map[string]string{"status": "unavailable"}, decodeJSON(t, w))
}

func TestMockLoginRegisteredOnlyWhenEnabled(t *testing.T) {
	called := 0
	login := func(w http.ResponseWriter, _ *http.Request) { called++; w.WriteHeader(http.StatusNoContent) }

	t.Setenv("MOCK_MODE", "true")
	mux := http.NewServeMux()
	registerMockRoutes(mux, login)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, newRequest(http.MethodPost, "/api/mock/login"))
	assert.Equal(t, http.StatusNoContent, w.Code)
	assert.Equal(t, 1, called)

	w = httptest.NewRecorder()
	mux.ServeHTTP(w, newRequest(http.MethodGet, "/api/mock/login"))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code, "mock login is POST-only")
	assert.Equal(t, 1, called)
}

func TestMockExternalAuthDisabled(t *testing.T) {
	h := mockExternalAuthDisabled(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/auth/google", http.StatusServiceUnavailable},
		{http.MethodGet, "/auth/github/callback", http.StatusServiceUnavailable},
		{http.MethodGet, "/api/slack/install", http.StatusServiceUnavailable},
		{http.MethodGet, "/api/slack/channels", http.StatusServiceUnavailable},
		{http.MethodGet, "/api/discord/channels", http.StatusServiceUnavailable},
		{http.MethodDelete, "/api/user/providers/google", http.StatusServiceUnavailable},
		{http.MethodGet, "/auth/google/logout", http.StatusNoContent},
		{http.MethodGet, "/api/user/providers", http.StatusNoContent},
		{http.MethodPost, "/api/mock/login", http.StatusNoContent},
		{http.MethodGet, "/api/servers", http.StatusNoContent},
		{http.MethodPost, "/api/heartbeat", http.StatusNoContent},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, newRequest(tc.method, tc.path))
			assert.Equal(t, tc.want, w.Code)
			if tc.want == http.StatusServiceUnavailable {
				assert.Contains(t, w.Body.String(), "disabled in mock mode")
			}
		})
	}
}
