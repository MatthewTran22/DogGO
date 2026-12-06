package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"watchemgo/features"
	"watchemgo/handlers"
)

// A turned-off channel's routes are not registered, so they 404; a turned-on
// channel's routes reach the handler (here a stub that answers 204).
func TestRegisterChannelRoutes(t *testing.T) {
	stub := func(http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }
	}
	paths := map[string]string{
		"/api/discord/channels":      features.Discord,
		"/api/slack/install":         features.Slack,
		"/api/slack/channels":        features.Slack,
		"/api/slack/workspaces":      features.Slack,
		"/api/slack/workspaces/T123": features.Slack,
	}
	for _, feats := range []features.Set{{}, {features.Discord: true}, {features.Slack: true}, {features.Discord: true, features.Slack: true}} {
		mux := http.NewServeMux()
		registerChannelRoutes(mux, stub, feats, &handlers.DiscordHandler{}, &handlers.SlackHandler{})
		for path, feature := range paths {
			method := http.MethodGet
			if path == "/api/slack/workspaces/T123" {
				method = http.MethodDelete
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(method, path, nil))
			want := http.StatusNotFound
			if feats.On(feature) {
				want = http.StatusNoContent
			}
			assert.Equal(t, want, w.Code, "%s with %v", path, feats.List())
		}
	}
}
