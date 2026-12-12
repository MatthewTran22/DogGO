package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func okHandler(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

func TestCSRFProtect_SetsTokenCookie(t *testing.T) {
	handler := CSRFProtect(http.HandlerFunc(okHandler))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	cookies := rr.Result().Cookies()
	var found bool
	for _, c := range cookies {
		if c.Name == csrfCookieName {
			found = true
			if c.HttpOnly {
				t.Error("csrf cookie should not be HttpOnly")
			}
			if len(c.Value) != csrfTokenBytes*2 {
				t.Errorf("csrf token length = %d, want %d hex chars", len(c.Value), csrfTokenBytes*2)
			}
		}
	}
	if !found {
		t.Fatal("CSRF cookie not set on GET response")
	}
}

func TestCSRFProtect(t *testing.T) {
	for _, tc := range []struct {
		name   string
		method string
		path   string
		exempt []string
		cookie string // "" = no CSRF cookie
		header string // "" = no CSRF header
		want   int
	}{
		{"GET without token is allowed", http.MethodGet, "/api/servers", nil, "", "", http.StatusOK},
		{"POST without header is blocked", http.MethodPost, "/api/servers", nil, "validtoken", "", http.StatusForbidden},
		{"POST with mismatched token is blocked", http.MethodPost, "/api/servers", nil, "validtoken", "wrongtoken", http.StatusForbidden},
		{"POST with matching token is allowed", http.MethodPost, "/api/servers", nil, "a]valid_token_value_here", "a]valid_token_value_here", http.StatusOK},
		{"POST to exempt path needs no token", http.MethodPost, "/api/heartbeat", []string{"/api/heartbeat"}, "", "", http.StatusOK},
		{"PUT without header is blocked", http.MethodPut, "/api/servers/123", nil, "sometoken", "", http.StatusForbidden},
		{"PATCH without header is blocked", http.MethodPatch, "/api/servers/123", nil, "sometoken", "", http.StatusForbidden},
		{"PATCH with matching token is allowed", http.MethodPatch, "/api/servers/123", nil, "patch_token", "patch_token", http.StatusOK},
		{"DELETE with matching token is allowed", http.MethodDelete, "/api/servers/123", nil, "delete_token", "delete_token", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: tc.cookie})
			}
			if tc.header != "" {
				req.Header.Set(csrfHeaderName, tc.header)
			}
			rr := httptest.NewRecorder()
			CSRFProtect(http.HandlerFunc(okHandler), tc.exempt...).ServeHTTP(rr, req)

			if rr.Code != tc.want {
				t.Errorf("got %d, want %d", rr.Code, tc.want)
			}
		})
	}
}
