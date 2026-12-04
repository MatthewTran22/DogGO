package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/sessions"
	"github.com/markbates/goth/gothic"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const appSessionName = "watchemgo_user"

// signedCookie returns a session cookie named `name` signed with `secret`.
func signedCookie(t *testing.T, secret, name string) *http.Cookie {
	t.Helper()
	store := sessions.NewCookieStore([]byte(secret))
	s := sessions.NewSession(store, name)
	s.Values["user_id"] = "00000000-0000-0000-0000-000000000001"
	rec := httptest.NewRecorder()
	require.NoError(t, store.Save(httptest.NewRequest(http.MethodGet, "/", nil), rec, s))
	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	return cookies[0]
}

func logout(t *testing.T, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/auth/github/logout", nil)
	req.SetPathValue("provider", "github")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	logoutHandler(rec, req)
	return rec.Result()
}

func expiredAppSession(resp *http.Response) bool {
	for _, c := range resp.Cookies() {
		if c.Name == appSessionName && c.MaxAge < 0 {
			return true
		}
	}
	return false
}

// useStore swaps gothic's session store for the test, as auth.InitAuth would.
func useStore(t *testing.T, secret string) {
	t.Helper()
	prev := gothic.Store
	gothic.Store = sessions.NewCookieStore([]byte(secret))
	t.Cleanup(func() { gothic.Store = prev })
}

func TestLogoutClearsTheAppSession(t *testing.T) {
	useStore(t, "current-secret")
	resp := logout(t, signedCookie(t, "current-secret", appSessionName))
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
	assert.Equal(t, "/", resp.Header.Get("Location"))
	assert.True(t, expiredAppSession(resp), "the app session cookie must be expired")
}

// After a SESSION_SECRET rotation the browser still holds cookies signed with
// the old secret. Logout used to fail with 500 on the OAuth cookie and never
// clear the app session, so the user could not sign out.
func TestLogoutStillSignsOutWithCookiesFromAnOldSecret(t *testing.T) {
	useStore(t, "current-secret")
	resp := logout(t,
		signedCookie(t, "old-secret", gothic.SessionName),
		signedCookie(t, "old-secret", appSessionName),
	)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
	assert.Equal(t, "/", resp.Header.Get("Location"))
	assert.True(t, expiredAppSession(resp), "the app session cookie must be expired even if it can't be decoded")
}

func TestLogoutWithAnOldOAuthCookieButValidAppSession(t *testing.T) {
	useStore(t, "current-secret")
	resp := logout(t,
		signedCookie(t, "old-secret", gothic.SessionName),
		signedCookie(t, "current-secret", appSessionName),
	)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
	assert.True(t, expiredAppSession(resp))
}
