package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strings"

	"watchemgo/mockmode"
)

const csrfCookieName = "__Host-csrf_token"
const csrfHeaderName = "X-CSRF-Token"
const csrfTokenBytes = 32

// CSRFProtect wraps an http.Handler with double-submit cookie CSRF protection.
// On every response it sets a csrf_token cookie (readable by JS). On
// POST/PUT/DELETE requests it verifies the X-CSRF-Token header matches the
// cookie value. Paths in skipPrefixes are exempt (e.g., unauthenticated
// endpoints that use Bearer tokens instead of session cookies).
func CSRFProtect(next http.Handler, skipPrefixes ...string) http.Handler {
	cookieName, secure := csrfCookieName, true
	if mockmode.Enabled() {
		// __Host- cookies require HTTPS. The isolated demo uses plain localhost
		// HTTP, but still enforces the same double-submit CSRF check.
		cookieName, secure = "doggo_mock_csrf_token", false
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Ensure CSRF cookie exists on every response.
		cookie, err := r.Cookie(cookieName)
		if err != nil || cookie.Value == "" {
			token, genErr := generateCSRFToken()
			if genErr != nil {
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
			http.SetCookie(w, &http.Cookie{
				Name:     cookieName,
				Value:    token,
				Path:     "/",
				HttpOnly: false, // JS must read this cookie
				Secure:   secure,
				SameSite: http.SameSiteStrictMode,
			})
			cookie = &http.Cookie{Value: token}
		}

		// Only enforce on state-changing methods.
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete || r.Method == http.MethodPatch {
			// Skip exempt paths (e.g., heartbeat uses Bearer auth).
			skip := false
			for _, prefix := range skipPrefixes {
				if strings.HasPrefix(r.URL.Path, prefix) {
					skip = true
					break
				}
			}

			if !skip {
				headerVal := r.Header.Get(csrfHeaderName)
				if headerVal == "" || subtle.ConstantTimeCompare([]byte(headerVal), []byte(cookie.Value)) != 1 {
					http.Error(w, "CSRF token mismatch", http.StatusForbidden)
					return
				}
			}
		}

		next.ServeHTTP(w, r)
	})
}

func generateCSRFToken() (string, error) {
	b := make([]byte, csrfTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
