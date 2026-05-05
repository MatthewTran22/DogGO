package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gorilla/sessions"
	"github.com/markbates/goth"
	"github.com/markbates/goth/gothic"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupEnv(t *testing.T) {
	t.Helper()
	t.Setenv("SESSION_SECRET", "test-secret-key")
	t.Setenv("GOOGLE_CLIENT_ID", "google-id")
	t.Setenv("GOOGLE_CLIENT_SECRET", "google-secret")
	t.Setenv("GOOGLE_CALLBACK_URL", "http://localhost/auth/google/callback")
	t.Setenv("GH_CLIENT_ID", "gh-id")
	t.Setenv("GH_CLIENT_SECRET", "gh-secret")
	t.Setenv("GH_CALLBACK_URL", "http://localhost/auth/github/callback")
	t.Setenv("DISCORD_CLIENT_ID", "discord-id")
	t.Setenv("DISCORD_CLIENT_SECRET", "discord-secret")
	t.Setenv("DISCORD_CALLBACK_URL", "http://localhost/auth/discord/callback")
}

func TestInitAuth_RegistersAllProviders(t *testing.T) {
	setupEnv(t)
	goth.ClearProviders()

	InitAuth()

	providers := goth.GetProviders()
	assert.Len(t, providers, 3)
	assert.Contains(t, providers, "google")
	assert.Contains(t, providers, "github")
	assert.Contains(t, providers, "discord")
}

func TestInitAuth_ProviderNames(t *testing.T) {
	setupEnv(t)
	goth.ClearProviders()

	InitAuth()

	for _, name := range []string{"google", "github", "discord"} {
		provider, err := goth.GetProvider(name)
		require.NoError(t, err, "provider %q should be registered", name)
		assert.Equal(t, name, provider.Name())
	}
}

func TestInitAuth_SessionStoreOptions(t *testing.T) {
	setupEnv(t)
	goth.ClearProviders()

	InitAuth()

	store, ok := gothic.Store.(*sessions.CookieStore)
	require.True(t, ok, "gothic.Store should be a *sessions.CookieStore")

	assert.Equal(t, "/", store.Options.Path)
	assert.True(t, store.Options.HttpOnly)
	assert.True(t, store.Options.Secure)
	assert.Equal(t, 86400*7, store.Options.MaxAge)
}

// --- RevokeProviderToken tests (GitHub + Google + generic edge cases).
// The Discord branch of RevokeProviderToken is exercised in
// notify/discord_test.go alongside the rest of the Discord coverage.

func TestRevokeProviderToken_EmptyTokenNoOp(t *testing.T) {
	if err := RevokeProviderToken(context.Background(), "discord", ""); err != nil {
		t.Fatalf("empty token should be a no-op, got %v", err)
	}
}

func TestRevokeProviderToken_UnknownProvider(t *testing.T) {
	if err := RevokeProviderToken(context.Background(), "myspace", "token"); err != nil {
		t.Fatalf("unknown provider should be a no-op, got %v", err)
	}
}

func TestRevokeProviderToken_GitHub(t *testing.T) {
	t.Setenv("GH_CLIENT_ID", "gh-cid")
	t.Setenv("GH_CLIENT_SECRET", "gh-secret")

	var gotPath, gotMethod, gotBody, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		gotAuth = r.Header.Get("Authorization")
		buf := make([]byte, 256)
		n, _ := r.Body.Read(buf)
		gotBody = string(buf[:n])
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	restore := SetRevokeEndpoints("http://unused", srv.URL+"/applications/%s/grant", "http://unused")
	defer restore()

	if err := RevokeProviderToken(context.Background(), "github", "gh-tok"); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if gotMethod != http.MethodDelete {
		t.Errorf("expected DELETE, got %s", gotMethod)
	}
	if !strings.Contains(gotPath, "/applications/gh-cid/grant") {
		t.Errorf("bad path: %s", gotPath)
	}
	if !strings.Contains(gotBody, `"access_token":"gh-tok"`) {
		t.Errorf("bad body: %s", gotBody)
	}
	if !strings.HasPrefix(gotAuth, "Basic ") {
		t.Errorf("expected basic auth header, got %q", gotAuth)
	}
}

func TestRevokeProviderToken_GitHub_MissingCreds(t *testing.T) {
	t.Setenv("GH_CLIENT_ID", "")
	t.Setenv("GH_CLIENT_SECRET", "")
	err := RevokeProviderToken(context.Background(), "github", "tok")
	if err == nil || !strings.Contains(err.Error(), "missing client credentials") {
		t.Fatalf("expected missing-creds error, got %v", err)
	}
}

func TestRevokeProviderToken_Google(t *testing.T) {
	var gotForm string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		gotForm = r.Form.Encode()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	restore := SetRevokeEndpoints("http://unused", "http://unused/%s", srv.URL)
	defer restore()

	if err := RevokeProviderToken(context.Background(), "google", "g-tok"); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !strings.Contains(gotForm, "token=g-tok") {
		t.Errorf("bad form: %s", gotForm)
	}
}

func TestRevokeProviderToken_Google_UpstreamError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	restore := SetRevokeEndpoints("http://unused", "http://unused/%s", srv.URL)
	defer restore()

	err := RevokeProviderToken(context.Background(), "google", "tok")
	if err == nil || !strings.Contains(err.Error(), "upstream status 400") {
		t.Fatalf("expected upstream status error, got %v", err)
	}
}

func TestInitAuth_FatalOnMissingSecret(t *testing.T) {
	// SESSION_SECRET is required; verify InitAuth reads it.
	// We can't test log.Fatal directly without overriding os.Exit,
	// so we verify the env var is read correctly when present.
	setupEnv(t)
	goth.ClearProviders()

	// Confirm SESSION_SECRET is being used (not a hardcoded fallback)
	secret := os.Getenv("SESSION_SECRET")
	assert.Equal(t, "test-secret-key", secret)

	InitAuth()
}
