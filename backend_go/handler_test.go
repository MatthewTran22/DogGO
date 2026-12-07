package main

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"

	"watchemgo/features"
)

// muxNotFound is what http.ServeMux answers for a path no route matches.
const muxNotFound = "404 page not found\n"

// Every route newHandler registers answers as expected without a session or
// database: public reads succeed, account reads need a session (401), and
// writes need a CSRF token (403). None of these requests reaches Postgres.
func TestNewHandlerRoutes(t *testing.T) {
	setupAuthEnv(t, false)
	h := newHandler(appDeps{feats: features.AlertChannels, bgTasks: &sync.WaitGroup{}})

	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/health", http.StatusOK},
		{http.MethodGet, "/api/config", http.StatusOK},
		{http.MethodGet, "/api/me", http.StatusUnauthorized},
		{http.MethodPost, "/api/heartbeat", http.StatusUnauthorized},
		{http.MethodGet, "/api/servers", http.StatusUnauthorized},
		{http.MethodGet, "/api/servers/x", http.StatusUnauthorized},
		{http.MethodPost, "/api/servers", http.StatusForbidden},
		{http.MethodPut, "/api/servers/x", http.StatusForbidden},
		{http.MethodDelete, "/api/servers/x", http.StatusForbidden},
		{http.MethodPost, "/api/servers/x/rotate", http.StatusForbidden},
		// Monitor pages allow anonymous viewers; a malformed ID is the generic 404.
		{http.MethodGet, "/api/monitors/x", http.StatusNotFound},
		{http.MethodGet, "/api/monitors/x/events", http.StatusNotFound},
		{http.MethodGet, "/api/monitors/x/uptime", http.StatusNotFound},
		{http.MethodGet, "/api/monitors/x/public-access", http.StatusUnauthorized},
		{http.MethodPut, "/api/monitors/x/public-access", http.StatusForbidden},
		{http.MethodGet, "/api/user", http.StatusUnauthorized},
		{http.MethodPut, "/api/user", http.StatusForbidden},
		{http.MethodDelete, "/api/user", http.StatusForbidden},
		{http.MethodGet, "/api/user/providers", http.StatusUnauthorized},
		{http.MethodDelete, "/api/user/providers/github", http.StatusForbidden},
		{http.MethodGet, "/api/discord/channels", http.StatusUnauthorized},
		{http.MethodGet, "/auth/google", http.StatusTemporaryRedirect},
		{http.MethodGet, "/auth/google/logout", http.StatusTemporaryRedirect},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		assert.Equal(t, tc.want, w.Code, "%s %s", tc.method, tc.path)
		assert.NotEqual(t, muxNotFound, w.Body.String(), "%s %s is registered", tc.method, tc.path)
	}

	// Unknown paths, and Slack's routes while Slack is off, are not registered.
	for _, path := range []string{"/nope", "/api/slack/install"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, muxNotFound, w.Body.String(), path)
	}
}

// In mock mode newHandler blocks external sign-in.
func TestNewHandlerMockModeBlocksExternalSignIn(t *testing.T) {
	setupAuthEnv(t, true)
	h := newHandler(appDeps{feats: features.AlertChannels, bgTasks: &sync.WaitGroup{}})

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/auth/google", nil))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}
