package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"

	"watchemgo/auth"
	"watchemgo/db/sqlc"
	"watchemgo/handlers"
	"watchemgo/mockmode"
)

func TestMonitorAnalyticsRoutesAreReadOnly(t *testing.T) {
	identity := func(next http.HandlerFunc) http.HandlerFunc { return next }
	mux := http.NewServeMux()
	registerMonitorRoutes(
		mux,
		identity,
		identity,
		&handlers.MonitorPageHandler{},
		&handlers.EventsHandler{},
	)

	id := uuid.New().String()
	for _, path := range []string{
		"/api/monitors/" + id,
		"/api/monitors/" + id + "/events",
	} {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
			t.Run(method+" "+path, func(t *testing.T) {
				recorder := httptest.NewRecorder()
				mux.ServeHTTP(recorder, httptest.NewRequest(method, path, nil))

				assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
				assert.True(t, strings.Contains(recorder.Header().Get("Allow"), http.MethodGet))
			})
		}
	}
}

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

func TestMockMode(t *testing.T) {
	if !mockmode.Enabled() {
		t.Skip("requires MOCK_MODE=true and -tags mock")
	}
	t.Run("BlocksExternalConnections", func(t *testing.T) {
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
	})
	t.Run("LoginUsesSessionAndCSRF", func(t *testing.T) {
		t.Setenv("SESSION_SECRET", "local-demo-test-secret")
		auth.InitAuth()
		user := sqlc.User{ID: uuid.New(), Email: "demo@example.test", Name: pgtype.Text{String: "Demo", Valid: true}}
		mux := http.NewServeMux()
		registerMockRoutes(mux, demoStore{user})
		h := auth.CSRFProtect(mux)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/api/mock/login", nil))
		if w.Code != 403 {
			t.Fatalf("login without CSRF accepted: %d", w.Code)
		}
		csrf := w.Result().Cookies()[0]
		if csrf.Secure || csrf.Name != "doggo_mock_csrf_token" {
			t.Fatalf("mock CSRF cookie cannot work over local HTTP: %+v", csrf)
		}
		r := httptest.NewRequest("POST", "/api/mock/login", nil)
		r.AddCookie(csrf)
		r.Header.Set("X-CSRF-Token", csrf.Value)
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 204 {
			t.Fatalf("login failed: %d %s", w.Code, w.Body.String())
		}
		probe := httptest.NewRequest("GET", "/api/me", nil)
		for _, cookie := range w.Result().Cookies() {
			if cookie.Name == "watchemgo_user" && (cookie.Secure || !cookie.HttpOnly) {
				t.Fatalf("invalid demo session cookie options: %+v", cookie)
			}
			probe.AddCookie(cookie)
		}
		session, ok := auth.ParseSession(probe)
		if !ok || session.UserID != user.ID.String() {
			t.Fatal("demo did not create a real signed app session")
		}
	})
}

type demoStore struct{ user sqlc.User }

func (s demoStore) FindUserByProvider(context.Context, sqlc.FindUserByProviderParams) (sqlc.User, error) {
	return s.user, nil
}
func (s demoStore) CreateUserTx(context.Context, sqlc.CreateUserParams, string, string) (sqlc.User, error) {
	panic("existing demo account should be reused")
}
func (s demoStore) CleanupOrphan(context.Context, uuid.UUID) {}
