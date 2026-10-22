package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMockLoginNotRegisteredByDefault(t *testing.T) {
	t.Setenv("MOCK_MODE", "false")
	mux := http.NewServeMux()
	registerMockRoutes(mux, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/mock/login", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("mock login exposed without flag: %d", w.Code)
	}
}

func TestMockBlocksExternalConnections(t *testing.T) {
	h := mockExternalAuthDisabled(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	for _, path := range []string{"/auth/google", "/auth/google/callback", "/api/slack/install", "/api/slack/channels", "/api/discord/channels", "/api/user/providers/google"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("DELETE", path, nil))
		if w.Code != 503 {
			t.Errorf("external path %s was not blocked: %d", path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/auth/google/logout", nil))
	if w.Code != 204 {
		t.Fatalf("local logout blocked: %d", w.Code)
	}
}
