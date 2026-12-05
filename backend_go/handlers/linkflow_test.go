package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"watchemgo/db/sqlc"
	"watchemgo/encrypt"
)

// fakeTokenUpdater implements TokenUpdater and captures the call for assertions.
type fakeTokenUpdater struct {
	called bool
	got    sqlc.UpdateProviderTokensParams
	err    error
}

func (f *fakeTokenUpdater) UpdateProviderTokens(_ context.Context, arg sqlc.UpdateProviderTokensParams) error {
	f.called = true
	f.got = arg
	return f.err
}

func TestSetLinkReturnTo_AllowListed(t *testing.T) {
	w := httptest.NewRecorder()
	SetLinkReturnTo(w, "monitors")

	resp := w.Result()
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("want 1 cookie, got %d", len(cookies))
	}
	c := cookies[0]
	if c.Name != LinkReturnCookie {
		t.Errorf("name: want %q, got %q", LinkReturnCookie, c.Name)
	}
	if c.Value != "monitors" {
		t.Errorf("value: want %q, got %q", "monitors", c.Value)
	}
	if c.Path != "/" {
		t.Errorf("path: want %q, got %q", "/", c.Path)
	}
	if c.MaxAge != 600 {
		t.Errorf("max-age: want 600, got %d", c.MaxAge)
	}
	if !c.HttpOnly {
		t.Error("HttpOnly should be true")
	}
	if !c.Secure {
		t.Error("Secure should be true")
	}
	if c.SameSite != http.SameSiteLaxMode {
		t.Errorf("SameSite: want Lax, got %v", c.SameSite)
	}
}

func TestSetLinkReturnTo_Rejected(t *testing.T) {
	for _, v := range []string{"", "settings", "evil", "MONITORS"} {
		t.Run(v, func(t *testing.T) {
			w := httptest.NewRecorder()
			SetLinkReturnTo(w, v)
			if cookies := w.Result().Cookies(); len(cookies) != 0 {
				t.Errorf("want no cookie for %q, got %+v", v, cookies)
			}
		})
	}
}

func TestPopLinkReturnTo_Monitors(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: LinkReturnCookie, Value: "monitors"})

	got := PopLinkReturnTo(w, r)
	if got != "monitors" {
		t.Errorf("return: want %q, got %q", "monitors", got)
	}

	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("want 1 clearing cookie, got %d", len(cookies))
	}
	c := cookies[0]
	if c.Name != LinkReturnCookie {
		t.Errorf("clearing cookie name: want %q, got %q", LinkReturnCookie, c.Name)
	}
	if c.MaxAge != -1 {
		t.Errorf("clearing cookie MaxAge: want -1, got %d", c.MaxAge)
	}
	// Browsers only overwrite a cookie when the replacement matches the
	// original's Path/Secure/HttpOnly/SameSite — mismatches leave the
	// original in place.
	if c.Path != "/" || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode {
		t.Errorf("clearing cookie attrs mismatch: path=%q httpOnly=%v secure=%v sameSite=%v",
			c.Path, c.HttpOnly, c.Secure, c.SameSite)
	}
}

func TestPopLinkReturnTo_Disallowed(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: LinkReturnCookie, Value: "evil"})

	got := PopLinkReturnTo(w, r)
	if got != "" {
		t.Errorf("return: want empty, got %q", got)
	}
	if cookies := w.Result().Cookies(); len(cookies) != 1 || cookies[0].MaxAge != -1 {
		t.Errorf("want clearing cookie emitted even for disallowed value, got %+v", cookies)
	}
}

func TestPopLinkReturnTo_NoCookie(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)

	got := PopLinkReturnTo(w, r)
	if got != "" {
		t.Errorf("return: want empty, got %q", got)
	}
	if cookies := w.Result().Cookies(); len(cookies) != 0 {
		t.Errorf("want no Set-Cookie when source cookie absent, got %+v", cookies)
	}
}

func TestLinkRedirectURL_NoCookie(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)

	got := LinkRedirectURL(w, r, "/?linked=github")
	if got != "/?linked=github" {
		t.Errorf("want base unchanged, got %q", got)
	}
}

func TestLinkRedirectURL_AppendsQuery(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: LinkReturnCookie, Value: "monitors"})

	got := LinkRedirectURL(w, r, "/settings")
	if got != "/settings?return_to=monitors" {
		t.Errorf("want %q, got %q", "/settings?return_to=monitors", got)
	}
	// The side effect — clearing the return-to cookie — must fire so a
	// subsequent link flow doesn't reuse the old value.
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != LinkReturnCookie || cookies[0].MaxAge != -1 {
		t.Errorf("want clearing cookie emitted, got %+v", cookies)
	}
}

func TestLinkRedirectURL_AppendsAmp(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: LinkReturnCookie, Value: "monitors"})

	got := LinkRedirectURL(w, r, "/?linked=github")
	if got != "/?linked=github&return_to=monitors" {
		t.Errorf("want %q, got %q", "/?linked=github&return_to=monitors", got)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != LinkReturnCookie || cookies[0].MaxAge != -1 {
		t.Errorf("want clearing cookie emitted, got %+v", cookies)
	}
}

func TestLinkRedirectURL_DisallowedCookieStillClears(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: LinkReturnCookie, Value: "evil"})

	got := LinkRedirectURL(w, r, "/?linked=github")
	if got != "/?linked=github" {
		t.Errorf("want base unchanged on disallowed cookie, got %q", got)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].MaxAge != -1 {
		t.Errorf("want clearing cookie even on disallowed value, got %+v", cookies)
	}
}

func TestStoreProviderTokens_Encrypts(t *testing.T) {
	uid := uuid.New()
	upd := &fakeTokenUpdater{}

	err := StoreProviderTokens(context.Background(), upd, uid, "github", "plaintext-token", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !upd.called {
		t.Fatal("expected UpdateProviderTokens to be called")
	}
	if upd.got.UserID != uid {
		t.Errorf("UserID: want %s, got %s", uid, upd.got.UserID)
	}
	if upd.got.Provider != "github" {
		t.Errorf("Provider: want github, got %q", upd.got.Provider)
	}
	if upd.got.RefreshToken.Valid {
		t.Error("RefreshToken should be invalid (empty) for github")
	}
	if !upd.got.AccessToken.Valid {
		t.Fatal("AccessToken should be valid")
	}
	// Round-trip: the stored ciphertext must decrypt back to the original.
	plain, err := encrypt.Decrypt(upd.got.AccessToken.String, time.Hour)
	if err != nil {
		t.Fatalf("decrypt stored token: %v", err)
	}
	if string(plain) != "plaintext-token" {
		t.Errorf("decrypted: want %q, got %q", "plaintext-token", string(plain))
	}
}

func TestStoreProviderTokens_EncryptsRefreshToken(t *testing.T) {
	upd := &fakeTokenUpdater{}

	err := StoreProviderTokens(context.Background(), upd, uuid.New(), "discord", "access", "refresh")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !upd.got.RefreshToken.Valid {
		t.Fatal("RefreshToken should be stored when provided")
	}
	plain, err := encrypt.DecryptNoTTL(upd.got.RefreshToken.String)
	if err != nil {
		t.Fatalf("decrypt stored refresh token: %v", err)
	}
	if string(plain) != "refresh" {
		t.Errorf("decrypted refresh: want %q, got %q", "refresh", string(plain))
	}
}

func TestStoreProviderTokens_DBError(t *testing.T) {
	sentinel := errors.New("db down")
	upd := &fakeTokenUpdater{err: sentinel}

	err := StoreProviderTokens(context.Background(), upd, uuid.New(), "github", "tok", "")
	if !errors.Is(err, sentinel) {
		t.Errorf("want sentinel error, got %v", err)
	}
}

func TestConsentRewriter_RewritesPromptNone(t *testing.T) {
	rec := httptest.NewRecorder()
	cr := &ConsentRewriter{ResponseWriter: rec}
	cr.Header().Set("Location", "https://discord.com/oauth2/authorize?prompt=none&scope=identify")
	cr.WriteHeader(http.StatusTemporaryRedirect)

	if got := rec.Header().Get("Location"); !strings.Contains(got, "prompt=consent") || strings.Contains(got, "prompt=none") {
		t.Errorf("Location not rewritten: %q", got)
	}
	if rec.Code != http.StatusTemporaryRedirect {
		t.Errorf("status: want %d, got %d", http.StatusTemporaryRedirect, rec.Code)
	}
}

func TestConsentRewriter_NoLocationHeader(t *testing.T) {
	rec := httptest.NewRecorder()
	cr := &ConsentRewriter{ResponseWriter: rec}
	cr.WriteHeader(http.StatusOK)

	if loc := rec.Header().Get("Location"); loc != "" {
		t.Errorf("Location should be empty, got %q", loc)
	}
	if rec.Code != http.StatusOK {
		t.Errorf("status: want 200, got %d", rec.Code)
	}
}

func TestConsentRewriter_LocationWithoutPromptNone(t *testing.T) {
	rec := httptest.NewRecorder()
	cr := &ConsentRewriter{ResponseWriter: rec}
	cr.Header().Set("Location", "https://github.com/login/oauth/authorize?scope=user")
	cr.WriteHeader(http.StatusFound)

	if got := rec.Header().Get("Location"); got != "https://github.com/login/oauth/authorize?scope=user" {
		t.Errorf("Location changed unexpectedly: %q", got)
	}
	if rec.Code != http.StatusFound {
		t.Errorf("status: want 302, got %d", rec.Code)
	}
}
