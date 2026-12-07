package main

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"watchemgo/notify"
)

// testDeps is a router configuration for tests: no database, and explicit
// channel switches rather than production's.
func testDeps(on ...string) appDeps {
	feats := map[string]bool{}
	for _, ch := range notify.Channels {
		feats[ch] = slices.Contains(on, ch)
	}
	return appDeps{feats: feats, bgTasks: &sync.WaitGroup{}}
}

// pattern reports which registered route a request matches ("" for none).
func pattern(mux *http.ServeMux, method, path string) string {
	_, p := mux.Handler(httptest.NewRequest(method, path, nil))
	return p
}

// Every route is registered: the list below is the full route table, so a new
// route must be added here too.
func TestNewMuxRegistersEveryRoute(t *testing.T) {
	d := testDeps(notify.ChannelEmail, notify.ChannelDiscord, notify.ChannelSlack)
	d.mock = true
	mux := newMux(d)

	for _, want := range []string{
		"GET /health",
		"GET /health/ready",
		"GET /api/config",
		"GET /api/me",
		"POST /api/heartbeat",
		"POST /api/servers",
		"GET /api/servers",
		"GET /api/servers/{id}",
		"PUT /api/servers/{id}",
		"DELETE /api/servers/{id}",
		"POST /api/servers/{id}/rotate",
		"GET /api/monitors/{id}",
		"GET /api/monitors/{id}/events",
		"GET /api/monitors/{id}/uptime",
		"GET /api/monitors/{id}/public-access",
		"PUT /api/monitors/{id}/public-access",
		"GET /api/user",
		"PUT /api/user",
		"DELETE /api/user",
		"GET /api/user/providers",
		"DELETE /api/user/providers/{provider}",
		"GET /api/discord/channels",
		"GET /api/slack/install",
		"GET /api/slack/callback",
		"GET /api/slack/channels",
		"GET /api/slack/workspaces",
		"DELETE /api/slack/workspaces/{workspace_id}",
		"/auth/{provider}/callback",
		"/auth/{provider}/logout",
		"/auth/{provider}",
		"POST /api/mock/login",
	} {
		method, path, ok := strings.Cut(want, " ")
		if !ok {
			method, path = http.MethodGet, want
		}
		path = strings.NewReplacer("{id}", "x", "{provider}", "google", "{workspace_id}", "T1").Replace(path)
		assert.Equal(t, want, pattern(mux, method, path), "%s %s", method, path)
	}
}

// A turned-off channel, and the mock login outside mock mode, have no routes.
func TestNewMuxOmitsTurnedOffRoutes(t *testing.T) {
	mux := newMux(testDeps(notify.ChannelEmail))
	for _, path := range []string{"/api/discord/channels", "/api/slack/install", "/api/slack/channels"} {
		assert.Empty(t, pattern(mux, http.MethodGet, path), path)
	}
	assert.Empty(t, pattern(mux, http.MethodPost, "/api/mock/login"))
}

// The monitor page and its analytics are read-only: writes get 405.
func TestMonitorPageRoutesAreReadOnly(t *testing.T) {
	mux := newMux(testDeps(notify.ChannelEmail))
	id := uuid.New().String()
	for _, path := range []string{"/api/monitors/" + id, "/api/monitors/" + id + "/events", "/api/monitors/" + id + "/uptime"} {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(method, path, nil))
			assert.Equal(t, http.StatusMethodNotAllowed, w.Code, "%s %s", method, path)
			assert.Contains(t, w.Header().Get("Allow"), http.MethodGet)
		}
	}
	w := httptest.NewRecorder()
	d := testDeps(notify.ChannelEmail)
	d.mock = true
	newMux(d).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/mock/login", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code, "mock login is POST-only")
}

// Through the wrappers, without a session or database: public reads succeed,
// account reads need a session (401), and writes need a CSRF token (403).
func TestNewHandlerGuards(t *testing.T) {
	setupAuthEnv(t, false)
	h := newHandler(testDeps(notify.ChannelEmail, notify.ChannelDiscord))

	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/health", http.StatusOK},
		{http.MethodGet, "/api/config", http.StatusOK},
		{http.MethodGet, "/api/me", http.StatusUnauthorized},
		{http.MethodPost, "/api/heartbeat", http.StatusUnauthorized},
		{http.MethodGet, "/api/servers", http.StatusUnauthorized},
		{http.MethodPost, "/api/servers", http.StatusForbidden},
		{http.MethodDelete, "/api/servers/x", http.StatusForbidden},
		{http.MethodGet, "/api/monitors/x", http.StatusNotFound}, // malformed ID: the generic 404
		{http.MethodGet, "/api/monitors/x/public-access", http.StatusUnauthorized},
		{http.MethodPut, "/api/monitors/x/public-access", http.StatusForbidden},
		{http.MethodGet, "/api/user", http.StatusUnauthorized},
		{http.MethodDelete, "/api/user/providers/github", http.StatusForbidden},
		{http.MethodGet, "/api/discord/channels", http.StatusUnauthorized},
		{http.MethodGet, "/auth/google", http.StatusTemporaryRedirect},
		{http.MethodGet, "/auth/google/logout", http.StatusTemporaryRedirect},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		assert.Equal(t, tc.want, w.Code, "%s %s", tc.method, tc.path)
	}
}

// In mock mode newHandler blocks external sign-in.
func TestNewHandlerMockModeBlocksExternalSignIn(t *testing.T) {
	setupAuthEnv(t, true)
	d := testDeps(notify.ChannelEmail)
	d.mock = true

	w := httptest.NewRecorder()
	newHandler(d).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/auth/google", nil))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}
