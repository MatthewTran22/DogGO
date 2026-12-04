package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/markbates/goth"
	"github.com/markbates/goth/gothic"
	"github.com/stretchr/testify/require"

	"watchemgo/auth"
	"watchemgo/db"
	"watchemgo/db/sqlc"
	"watchemgo/encrypt"
	"watchemgo/handlers"
)

// testPool connects to the isolated test database named by DATABASE_URL,
// applies migrations and truncates fixture tables after the test. An unset
// DATABASE_URL skips; a configured but unreachable database fails so a
// misconfigured run can never pass silently.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; skipping Postgres-backed test")
	}
	ctx := context.Background()
	pool, err := db.Connect(ctx, dbURL)
	if err != nil {
		t.Fatalf("configured test database unavailable: %v", err)
	}
	require.NoError(t, db.RunMigrations(dbURL))
	_, err = pool.Exec(ctx, "TRUNCATE monitoring_runtime, monitoring_gaps")
	require.NoError(t, err)
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, "TRUNCATE alert_history, monitors, user_providers, users CASCADE"); err != nil {
			t.Logf("cleanup truncate failed: %v", err)
		}
		pool.Close()
	})
	return pool
}

// closedPool returns a pool that has already been closed, so every query on
// it fails with a non-ErrNoRows error.
func closedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; skipping Postgres-backed test")
	}
	pool, err := db.Connect(context.Background(), dbURL)
	if err != nil {
		t.Fatalf("configured test database unavailable: %v", err)
	}
	pool.Close()
	return pool
}

// setupAuthEnv configures the real session store, OAuth providers and
// encryption exactly as main() does, with mock mode set as requested.
func setupAuthEnv(t *testing.T, mock bool) {
	t.Helper()
	if mock {
		t.Setenv("MOCK_MODE", "true")
	} else {
		t.Setenv("MOCK_MODE", "false")
	}
	t.Setenv("SESSION_SECRET", "main-auth-test-secret")
	t.Setenv("ENCRYPT_KEY", "")
	t.Setenv("GOOGLE_CLIENT_ID", "google-id")
	t.Setenv("GOOGLE_CLIENT_SECRET", "google-secret")
	t.Setenv("GOOGLE_CALLBACK_URL", "http://localhost/auth/google/callback")
	t.Setenv("GH_CLIENT_ID", "gh-id")
	t.Setenv("GH_CLIENT_SECRET", "gh-secret")
	t.Setenv("GH_CALLBACK_URL", "http://localhost/auth/github/callback")
	t.Setenv("DISCORD_CLIENT_ID", "discord-id")
	t.Setenv("DISCORD_CLIENT_SECRET", "discord-secret")
	t.Setenv("DISCORD_CALLBACK_URL", "http://localhost/auth/discord/callback")
	goth.ClearProviders()
	t.Cleanup(goth.ClearProviders)
	auth.InitAuth()
	require.NoError(t, encrypt.Init())
}

// fakeOAuth replaces gothic.CompleteUserAuth so the callback receives the
// given identity (or error) without contacting a provider.
func fakeOAuth(t *testing.T, user goth.User, err error) {
	t.Helper()
	original := gothic.CompleteUserAuth
	t.Cleanup(func() { gothic.CompleteUserAuth = original })
	gothic.CompleteUserAuth = func(_ http.ResponseWriter, r *http.Request) (goth.User, error) {
		if got := r.URL.Query().Get("provider"); got != user.Provider && err == nil {
			t.Errorf("gothic saw provider %q, want %q", got, user.Provider)
		}
		return user, err
	}
}

// sessionCookies returns the cookies a browser would hold after the app
// saved the given session user.
func sessionCookies(t *testing.T, user auth.SessionUser) []*http.Cookie {
	t.Helper()
	w := httptest.NewRecorder()
	_, err := auth.SaveSession(httptest.NewRequest(http.MethodGet, "/", nil), w, user)
	require.NoError(t, err)
	return w.Result().Cookies()
}

func newRequest(method, target string, cookies ...*http.Cookie) *http.Request {
	r := httptest.NewRequest(method, target, nil)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	return r
}

// parseSessionFrom parses the watchemgo_user session from a response's cookies.
func parseSessionFrom(w *httptest.ResponseRecorder) (auth.SessionUser, bool) {
	return auth.ParseSession(newRequest(http.MethodGet, "/api/me", w.Result().Cookies()...))
}

func findCookie(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// authMux registers the auth routes with the same patterns main() uses.
func authMux(pool *pgxpool.Pool, discord *handlers.DiscordHandler, store auth.UserStore) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/auth/{provider}/callback", callbackHandler(pool, discord, store))
	mux.HandleFunc("/auth/{provider}/logout", logoutHandler)
	mux.HandleFunc("/auth/{provider}", beginAuthHandler)
	return mux
}

func createUser(t *testing.T, pool *pgxpool.Pool, email, name string) sqlc.User {
	t.Helper()
	u, err := sqlc.New(pool).CreateUser(context.Background(), sqlc.CreateUserParams{
		Email: email,
		Name:  pgtype.Text{String: name, Valid: name != ""},
	})
	require.NoError(t, err)
	return u
}

func linkProvider(t *testing.T, pool *pgxpool.Pool, uid uuid.UUID, provider, providerID string) {
	t.Helper()
	require.NoError(t, sqlc.New(pool).LinkProvider(context.Background(), sqlc.LinkProviderParams{
		UserID: uid, Provider: provider, ProviderID: providerID,
	}))
}

func countUsers(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), "SELECT COUNT(*) FROM users").Scan(&n))
	return n
}

func providersOf(t *testing.T, pool *pgxpool.Pool, uid uuid.UUID) map[string]string {
	t.Helper()
	rows, err := sqlc.New(pool).GetProvidersByUserID(context.Background(), uid)
	require.NoError(t, err)
	out := map[string]string{}
	for _, r := range rows {
		out[r.Provider] = r.ProviderID
	}
	return out
}

// storedToken returns the decrypted access and refresh tokens for a provider
// row; empty strings mean NULL.
func storedToken(t *testing.T, pool *pgxpool.Pool, uid uuid.UUID, provider string) (access, refresh string) {
	t.Helper()
	row, err := sqlc.New(pool).GetProviderTokens(context.Background(), sqlc.GetProviderTokensParams{UserID: uid, Provider: provider})
	require.NoError(t, err)
	dec := func(v pgtype.Text) string {
		if !v.Valid {
			return ""
		}
		plain, err := encrypt.DecryptNoTTL(v.String)
		require.NoError(t, err)
		require.NotEqual(t, string(plain), v.String, "token must be stored encrypted")
		return string(plain)
	}
	return dec(row.AccessToken), dec(row.RefreshToken)
}
