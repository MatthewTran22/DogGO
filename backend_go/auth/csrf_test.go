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

func TestCSRFProtect_BlocksPOSTWithoutToken(t *testing.T) {
	handler := CSRFProtect(http.HandlerFunc(okHandler))
	req := httptest.NewRequest(http.MethodPost, "/api/servers", nil)
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "validtoken"})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Errorf("POST without CSRF header: got %d, want %d", rr.Code, http.StatusForbidden)
	}
}

func TestCSRFProtect_BlocksPOSTWithMismatchedToken(t *testing.T) {
	handler := CSRFProtect(http.HandlerFunc(okHandler))
	req := httptest.NewRequest(http.MethodPost, "/api/servers", nil)
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "validtoken"})
	req.Header.Set(csrfHeaderName, "wrongtoken")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Errorf("POST with mismatched CSRF: got %d, want %d", rr.Code, http.StatusForbidden)
	}
}

func TestCSRFProtect_AllowsPOSTWithMatchingToken(t *testing.T) {
	handler := CSRFProtect(http.HandlerFunc(okHandler))
	token := "a]valid_token_value_here"
	req := httptest.NewRequest(http.MethodPost, "/api/servers", nil)
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: token})
	req.Header.Set(csrfHeaderName, token)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("POST with matching CSRF: got %d, want %d", rr.Code, http.StatusOK)
	}
}

func TestCSRFProtect_SkipsExemptPaths(t *testing.T) {
	handler := CSRFProtect(http.HandlerFunc(okHandler), "/api/heartbeat")
	req := httptest.NewRequest(http.MethodPost, "/api/heartbeat", nil)
	// No CSRF cookie or header — should still pass.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("POST to exempt path: got %d, want %d", rr.Code, http.StatusOK)
	}
}

func TestCSRFProtect_AllowsGETWithoutToken(t *testing.T) {
	handler := CSRFProtect(http.HandlerFunc(okHandler))
	req := httptest.NewRequest(http.MethodGet, "/api/servers", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("GET without CSRF: got %d, want %d", rr.Code, http.StatusOK)
	}
}

func TestCSRFProtect_DELETE(t *testing.T) {
	handler := CSRFProtect(http.HandlerFunc(okHandler))
	token := "delete_token"
	req := httptest.NewRequest(http.MethodDelete, "/api/servers/123", nil)
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: token})
	req.Header.Set(csrfHeaderName, token)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("DELETE with matching CSRF: got %d, want %d", rr.Code, http.StatusOK)
	}
}

func TestCSRFProtect_PUT(t *testing.T) {
	handler := CSRFProtect(http.HandlerFunc(okHandler))
	req := httptest.NewRequest(http.MethodPut, "/api/servers/123", nil)
	// No CSRF header — should be blocked.
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "sometoken"})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Errorf("PUT without CSRF header: got %d, want %d", rr.Code, http.StatusForbidden)
	}
}

func TestCSRFProtect_PATCH_BlocksWithoutToken(t *testing.T) {
	handler := CSRFProtect(http.HandlerFunc(okHandler))
	req := httptest.NewRequest(http.MethodPatch, "/api/servers/123", nil)
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: "sometoken"})
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Errorf("PATCH without CSRF header: got %d, want %d", rr.Code, http.StatusForbidden)
	}
}

func TestCSRFProtect_PATCH_AllowsWithMatchingToken(t *testing.T) {
	handler := CSRFProtect(http.HandlerFunc(okHandler))
	token := "patch_token"
	req := httptest.NewRequest(http.MethodPatch, "/api/servers/123", nil)
	req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: token})
	req.Header.Set(csrfHeaderName, token)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("PATCH with matching CSRF: got %d, want %d", rr.Code, http.StatusOK)
	}
}
