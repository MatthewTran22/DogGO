//go:build mock

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"watchemgo/auth"
	"watchemgo/db/sqlc"
)

type demoStore struct{ user sqlc.User }

func (s demoStore) FindUserByProvider(context.Context, sqlc.FindUserByProviderParams) (sqlc.User, error) {
	return s.user, nil
}
func (s demoStore) CreateUserTx(context.Context, sqlc.CreateUserParams, string, string) (sqlc.User, error) {
	panic("existing demo account should be reused")
}
func (s demoStore) CleanupOrphan(context.Context, uuid.UUID) {}

func TestMockLoginUsesSessionAndCSRF(t *testing.T) {
	t.Setenv("MOCK_MODE", "true")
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
}
