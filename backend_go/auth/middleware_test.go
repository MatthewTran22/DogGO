package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorilla/sessions"
	"github.com/markbates/goth/gothic"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// initTestStore sets up an in-memory cookie store for testing.
func initTestStore(t *testing.T) {
	t.Helper()
	store := sessions.NewCookieStore([]byte("test-secret"))
	store.Options.Path = "/"
	gothic.Store = store
}

func TestRequireUser_ValidSession(t *testing.T) {
	initTestStore(t)

	userData := `{"user_id":"u123","email":"a@b.com","name":"Alice","avatar_url":"https://img.png","provider":"google"}`

	// Seed a session cookie by writing to a recorder first.
	seedReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	seedRec := httptest.NewRecorder()
	session, err := gothic.Store.New(seedReq, "watchemgo_user")
	require.NoError(t, err)
	session.Values["user_data"] = userData
	require.NoError(t, session.Save(seedReq, seedRec))

	// Build a real request with the session cookie.
	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	for _, c := range seedRec.Result().Cookies() {
		req.AddCookie(c)
	}

	var got SessionUser
	handler := RequireUser(func(w http.ResponseWriter, r *http.Request) {
		user, ok := UserFromContext(r.Context())
		assert.True(t, ok)
		got = user
		w.WriteHeader(http.StatusOK)
	})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "u123", got.UserID)
	assert.Equal(t, "a@b.com", got.Email)
	assert.Equal(t, "Alice", got.Name)
	assert.Equal(t, "https://img.png", got.AvatarURL)
	assert.Equal(t, "google", got.Provider)
}

func TestRequireUser_NoSession(t *testing.T) {
	initTestStore(t)

	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	rec := httptest.NewRecorder()

	called := false
	handler := RequireUser(func(w http.ResponseWriter, r *http.Request) {
		called = true
	})

	handler.ServeHTTP(rec, req)

	assert.False(t, called, "handler should not be called without a session")
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestOptionalUser_ValidSession(t *testing.T) {
	initTestStore(t)

	seedReq := httptest.NewRequest(http.MethodGet, "/api/monitors/id", nil)
	seedRec := httptest.NewRecorder()
	session, err := gothic.Store.New(seedReq, "watchemgo_user")
	require.NoError(t, err)
	session.Values["user_data"] = `{"user_id":"u123","email":"a@b.com","name":"Alice"}`
	require.NoError(t, session.Save(seedReq, seedRec))

	req := httptest.NewRequest(http.MethodGet, "/api/monitors/id", nil)
	for _, cookie := range seedRec.Result().Cookies() {
		req.AddCookie(cookie)
	}

	called := false
	recorder := httptest.NewRecorder()
	OptionalUser(func(w http.ResponseWriter, r *http.Request) {
		called = true
		user, ok := UserFromContext(r.Context())
		require.True(t, ok)
		assert.Equal(t, "u123", user.UserID)
		w.WriteHeader(http.StatusOK)
	})(recorder, req)

	assert.True(t, called)
	assert.Equal(t, http.StatusOK, recorder.Code)
}

func TestOptionalUser_NoSessionContinuesAnonymously(t *testing.T) {
	initTestStore(t)

	called := false
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/monitors/id", nil)
	OptionalUser(func(w http.ResponseWriter, r *http.Request) {
		called = true
		_, ok := UserFromContext(r.Context())
		assert.False(t, ok)
		w.WriteHeader(http.StatusOK)
	})(recorder, request)

	assert.True(t, called)
	assert.Equal(t, http.StatusOK, recorder.Code)
}

func TestRequireUser_EmptyUserData(t *testing.T) {
	initTestStore(t)

	seedReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	seedRec := httptest.NewRecorder()
	session, err := gothic.Store.New(seedReq, "watchemgo_user")
	require.NoError(t, err)
	session.Values["user_data"] = ""
	require.NoError(t, session.Save(seedReq, seedRec))

	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	for _, c := range seedRec.Result().Cookies() {
		req.AddCookie(c)
	}

	rec := httptest.NewRecorder()
	called := false
	handler := RequireUser(func(w http.ResponseWriter, r *http.Request) {
		called = true
	})

	handler.ServeHTTP(rec, req)

	assert.False(t, called)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestRequireUser_InvalidJSON(t *testing.T) {
	initTestStore(t)

	seedReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	seedRec := httptest.NewRecorder()
	session, err := gothic.Store.New(seedReq, "watchemgo_user")
	require.NoError(t, err)
	session.Values["user_data"] = "not-json"
	require.NoError(t, session.Save(seedReq, seedRec))

	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	for _, c := range seedRec.Result().Cookies() {
		req.AddCookie(c)
	}

	rec := httptest.NewRecorder()
	called := false
	handler := RequireUser(func(w http.ResponseWriter, r *http.Request) {
		called = true
	})

	handler.ServeHTTP(rec, req)

	assert.False(t, called)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestUserFromContext_Missing(t *testing.T) {
	ctx := context.Background()
	user, ok := UserFromContext(ctx)
	assert.False(t, ok)
	assert.Equal(t, SessionUser{}, user)
}

func TestRequireUser_ParsesAllFields(t *testing.T) {
	initTestStore(t)

	data, err := json.Marshal(map[string]string{
		"user_id":    "uid-456",
		"email":      "bob@example.com",
		"name":       "Bob",
		"avatar_url": "https://avatar.io/bob",
		"provider":   "github",
	})
	require.NoError(t, err)

	seedReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	seedRec := httptest.NewRecorder()
	session, err := gothic.Store.New(seedReq, "watchemgo_user")
	require.NoError(t, err)
	session.Values["user_data"] = string(data)
	require.NoError(t, session.Save(seedReq, seedRec))

	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	for _, c := range seedRec.Result().Cookies() {
		req.AddCookie(c)
	}

	rec := httptest.NewRecorder()
	handler := RequireUser(func(w http.ResponseWriter, r *http.Request) {
		user, ok := UserFromContext(r.Context())
		require.True(t, ok)

		// Verify round-trip: encode back to JSON and compare.
		out, err := json.Marshal(user)
		require.NoError(t, err)

		var original, roundTripped map[string]string
		require.NoError(t, json.Unmarshal(data, &original))
		require.NoError(t, json.Unmarshal(out, &roundTripped))
		assert.Equal(t, original, roundTripped)

		w.WriteHeader(http.StatusOK)
	})

	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestSaveSession_Success(t *testing.T) {
	initTestStore(t)

	user := SessionUser{
		UserID:    "uid-789",
		Email:     "carol@example.com",
		Name:      "Carol",
		AvatarURL: "https://avatar.io/carol",
		Provider:  "discord",
	}

	req := httptest.NewRequest(http.MethodGet, "/callback", nil)
	rec := httptest.NewRecorder()

	data, err := SaveSession(req, rec, user)
	require.NoError(t, err)
	require.NotEmpty(t, data)

	// Verify the returned bytes unmarshal to the same user.
	var got SessionUser
	require.NoError(t, json.Unmarshal(data, &got))
	assert.Equal(t, user, got)

	// Verify the session cookie was set.
	cookies := rec.Result().Cookies()
	require.NotEmpty(t, cookies, "expected session cookie to be set")
}

func TestSaveSession_RoundTrip(t *testing.T) {
	initTestStore(t)

	user := SessionUser{
		UserID:    "uid-rt",
		Email:     "rt@example.com",
		Name:      "RoundTrip",
		AvatarURL: "https://avatar.io/rt",
		Provider:  "github",
	}

	// Save the session.
	saveReq := httptest.NewRequest(http.MethodGet, "/callback", nil)
	saveRec := httptest.NewRecorder()
	_, err := SaveSession(saveReq, saveRec, user)
	require.NoError(t, err)

	// Read it back through RequireUser.
	readReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	for _, c := range saveRec.Result().Cookies() {
		readReq.AddCookie(c)
	}

	readRec := httptest.NewRecorder()
	var got SessionUser
	handler := RequireUser(func(w http.ResponseWriter, r *http.Request) {
		u, ok := UserFromContext(r.Context())
		require.True(t, ok)
		got = u
		w.WriteHeader(http.StatusOK)
	})

	handler.ServeHTTP(readRec, readReq)
	assert.Equal(t, http.StatusOK, readRec.Code)
	assert.Equal(t, user, got)
}

// Regression: a user whose existing watchemgo_user cookie can't be decoded
// (signed under an old SESSION_SECRET, or whose codec timestamp is older than
// the current MaxAge window) must still be able to log in. gorilla/sessions
// returns both a fresh session and a decode error from Store.New; SaveSession
// must overwrite the stale cookie rather than abort.
func TestSaveSession_OverwritesUndecodableCookie(t *testing.T) {
	// Encode a cookie under an old secret.
	oldStore := sessions.NewCookieStore([]byte("old-secret"))
	oldStore.Options.Path = "/"
	gothic.Store = oldStore

	seedReq := httptest.NewRequest(http.MethodGet, "/callback", nil)
	seedRec := httptest.NewRecorder()
	staleSession, err := oldStore.New(seedReq, "watchemgo_user")
	require.NoError(t, err)
	staleSession.Values["user_data"] = `{"user_id":"old"}`
	require.NoError(t, staleSession.Save(seedReq, seedRec))

	staleCookies := seedRec.Result().Cookies()
	require.NotEmpty(t, staleCookies)

	// Rotate to a new secret. The stale cookie can no longer HMAC-verify.
	newStore := sessions.NewCookieStore([]byte("new-secret"))
	newStore.Options.Path = "/"
	gothic.Store = newStore

	// Sanity check: the stale cookie really is undecodable under the new store.
	probeReq := httptest.NewRequest(http.MethodGet, "/callback", nil)
	for _, c := range staleCookies {
		probeReq.AddCookie(c)
	}
	_, decodeErr := newStore.New(probeReq, "watchemgo_user")
	require.Error(t, decodeErr, "test premise broken: stale cookie should not decode under new secret")

	// Now drive SaveSession with the stale cookie present. It must succeed
	// and emit a fresh, decodable cookie.
	user := SessionUser{
		UserID:   "uid-new",
		Email:    "new@example.com",
		Name:     "New",
		Provider: "google",
	}
	saveReq := httptest.NewRequest(http.MethodGet, "/callback", nil)
	for _, c := range staleCookies {
		saveReq.AddCookie(c)
	}
	saveRec := httptest.NewRecorder()

	_, err = SaveSession(saveReq, saveRec, user)
	require.NoError(t, err, "SaveSession must not abort when an undecodable cookie is present")

	// The new cookie should round-trip cleanly under the new store.
	readReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	for _, c := range saveRec.Result().Cookies() {
		readReq.AddCookie(c)
	}
	got, ok := ParseSession(readReq)
	require.True(t, ok, "newly written cookie must parse")
	assert.Equal(t, "uid-new", got.UserID)
}

func TestClearSession_ExpiresCookie(t *testing.T) {
	initTestStore(t)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()

	require.NoError(t, ClearSession(rec, req))

	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	assert.Equal(t, SessionName, cookies[0].Name)
	assert.Negative(t, cookies[0].MaxAge)
}

// A cookie signed under a previous SESSION_SECRET can't be decoded; it must
// still be expired rather than left in the browser (see gotchas.md).
func TestClearSession_UndecodableCookieStillExpired(t *testing.T) {
	initTestStore(t)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: SessionName, Value: "not-a-valid-signed-value"})
	rec := httptest.NewRecorder()

	require.NoError(t, ClearSession(rec, req))

	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	assert.Negative(t, cookies[0].MaxAge)
}

func TestWithProvider_ClonesWithoutMutatingOriginal(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/auth/github?keep=1", nil)

	got := WithProvider(req, "github")

	assert.Equal(t, "github", got.URL.Query().Get("provider"))
	assert.Equal(t, "1", got.URL.Query().Get("keep"))
	assert.Empty(t, req.URL.Query().Get("provider"), "original request must not be mutated")
}
