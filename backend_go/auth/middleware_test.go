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
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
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
