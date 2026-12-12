package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"

	"github.com/markbates/goth/gothic"
)

type contextKey string

const userContextKey contextKey = "auth_user"

// SessionName is the cookie-backed session that stores the logged-in user.
const SessionName = "watchemgo_user"

// SessionUser holds the user data stored in the session after OAuth login.
type SessionUser struct {
	UserID    string `json:"user_id"`
	Email     string `json:"email"`
	Name      string `json:"name"`
	AvatarURL string `json:"avatar_url"`
	Provider  string `json:"provider"`
}

// ParseSession reads the watchemgo_user session cookie and returns the
// SessionUser if present and valid. Returns zero value and false otherwise.
func ParseSession(r *http.Request) (SessionUser, bool) {
	session, err := gothic.Store.Get(r, SessionName)
	if err != nil || session.IsNew {
		return SessionUser{}, false
	}

	raw, ok := session.Values["user_data"].(string)
	if !ok || raw == "" {
		return SessionUser{}, false
	}

	var user SessionUser
	if err := json.Unmarshal([]byte(raw), &user); err != nil {
		return SessionUser{}, false
	}

	return user, true
}

// RequireUser is middleware that checks the watchemgo_user session for a valid
// user. If present, it parses the user data and injects it into the request
// context. If absent or invalid, it returns 401.
func RequireUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := ParseSession(r)
		if !ok {
			http.Error(w, "not authenticated", http.StatusUnauthorized)
			return
		}

		next(w, r.WithContext(ContextWithUser(r.Context(), user)))
	}
}

// OptionalUser injects the session user when a valid session is present and
// otherwise continues anonymously. It is intended only for endpoints whose
// handlers perform their own owner-or-public authorization.
func OptionalUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := ParseSession(r)
		if !ok {
			next(w, r)
			return
		}

		next(w, r.WithContext(ContextWithUser(r.Context(), user)))
	}
}

// UserFromContext retrieves the SessionUser injected by RequireUser.
// Returns the user and true if present, or a zero value and false if not.
func UserFromContext(ctx context.Context) (SessionUser, bool) {
	user, ok := ctx.Value(userContextKey).(SessionUser)
	return user, ok
}

// ContextWithUser returns a context with the given SessionUser attached.
func ContextWithUser(ctx context.Context, user SessionUser) context.Context {
	return context.WithValue(ctx, userContextKey, user)
}

// SaveSession marshals the given SessionUser and stores it in the
// watchemgo_user session cookie. Returns the marshaled JSON bytes so the
// caller can reuse them (e.g. for token encryption) without re-marshaling.
func SaveSession(r *http.Request, w http.ResponseWriter, user SessionUser) ([]byte, error) {
	data, err := json.Marshal(user)
	if err != nil {
		return nil, fmt.Errorf("marshal session user: %w", err)
	}

	// Store.New always returns a usable (fresh) session. A non-nil error means
	// the existing watchemgo_user cookie couldn't be decoded — typically an
	// expired codec timestamp or a cookie signed under a previous
	// SESSION_SECRET. We're about to overwrite session.Values anyway, so log
	// and continue rather than blocking the user from logging in.
	session, decodeErr := gothic.Store.New(r, SessionName)
	if decodeErr != nil {
		log.Printf("watchemgo_user cookie decode failed (overwriting with fresh session): %v", decodeErr)
	}
	session.Values["user_data"] = string(data)
	if err := session.Save(r, w); err != nil {
		return nil, fmt.Errorf("save session: %w", err)
	}

	return data, nil
}

// ClearSession expires the user session cookie. Store.Get returns a usable
// fresh session even when it reports a decode error (see gotchas.md), so the
// cookie is expired regardless; only a failure to write it is returned.
func ClearSession(w http.ResponseWriter, r *http.Request) error {
	session, err := gothic.Store.Get(r, SessionName)
	if err != nil {
		log.Printf("clear session: reading app session: %v", err)
	}
	session.Options.MaxAge = -1
	return session.Save(r, w)
}

// WithProvider returns a shallow clone of the request with the provider query
// param set. Gothic reads the provider name from r.URL.Query().Get("provider"),
// so never mutate r.URL directly.
func WithProvider(r *http.Request, provider string) *http.Request {
	r2 := r.Clone(r.Context())
	q := r2.URL.Query()
	q.Set("provider", provider)
	r2.URL.RawQuery = q.Encode()
	return r2
}
