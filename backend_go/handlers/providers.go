package handlers

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/markbates/goth/gothic"

	"watchemgo/auth"
	"watchemgo/db/sqlc"
	"watchemgo/encrypt"
)

const (
	maxNameLength  = 100
	maxEmailLength = 254 // RFC 5321
)

var emailRegex = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// ProviderQuerier defines the database methods used by ProviderHandler.
// *sqlc.Queries satisfies this interface.
type ProviderQuerier interface {
	GetProvidersByUserID(ctx context.Context, userID uuid.UUID) ([]sqlc.GetProvidersByUserIDRow, error)
	GetProviderTokens(ctx context.Context, arg sqlc.GetProviderTokensParams) (sqlc.GetProviderTokensRow, error)
	UnlinkProvider(ctx context.Context, arg sqlc.UnlinkProviderParams) (pgconn.CommandTag, error)
	LockUser(ctx context.Context, id uuid.UUID) error
	GetUserByID(ctx context.Context, id uuid.UUID) (sqlc.User, error)
	UpdateUserProfile(ctx context.Context, arg sqlc.UpdateUserProfileParams) (sqlc.User, error)
	DeleteUser(ctx context.Context, id uuid.UUID) error
}

// ProviderHandler holds dependencies for account provider management endpoints.
type ProviderHandler struct {
	Queries ProviderQuerier
	Pool    TxBeginner      // nil-safe: if nil, unlink runs without a transaction (tests).
	Discord *DiscordHandler // nil-safe: if nil, no Discord cache to invalidate.
	BgTasks *sync.WaitGroup // nil-safe: if nil, skip tracking (tests).
}

// validProviders is the set of OAuth providers the system supports.
var validProviders = map[string]bool{
	"google":  true,
	"github":  true,
	"discord": true,
}

// List returns the providers linked to the authenticated user.
// GET /api/user/providers
func (h *ProviderHandler) List(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "not authenticated", http.StatusUnauthorized)
		return
	}

	userID, err := uuid.Parse(user.UserID)
	if err != nil {
		http.Error(w, "invalid user id", http.StatusInternalServerError)
		return
	}

	providers, err := h.Queries.GetProvidersByUserID(r.Context(), userID)
	if err != nil {
		log.Printf("ProviderHandler.List: %v", err)
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(providers); err != nil {
		log.Printf("ProviderHandler.List: failed to write response: %v", err)
	}
}

// Unlink removes a provider from the authenticated user's account.
// Returns 204 on success, 404 if the provider isn't linked, 409 if it's the
// last provider (would lock the user out).
// DELETE /api/user/providers/{provider}
func (h *ProviderHandler) Unlink(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "not authenticated", http.StatusUnauthorized)
		return
	}

	provider := r.PathValue("provider")
	if !validProviders[provider] {
		http.Error(w, "invalid provider", http.StatusBadRequest)
		return
	}

	userID, err := uuid.Parse(user.UserID)
	if err != nil {
		http.Error(w, "invalid user id", http.StatusInternalServerError)
		return
	}

	// Fetch the stored OAuth token BEFORE deleting the row so we can revoke
	// the grant at the upstream provider afterwards. This forces a real
	// consent screen on the next re-link instead of a silent re-authorization
	// with the same cached token.
	tokens, tokErr := h.Queries.GetProviderTokens(r.Context(), sqlc.GetProviderTokensParams{
		UserID:   userID,
		Provider: provider,
	})
	if tokErr != nil {
		// Not fatal — if we can't read the token we still unlink locally.
		log.Printf("ProviderHandler.Unlink: fetch tokens: %v", tokErr)
	}

	result, err := h.unlink(r.Context(), sqlc.UnlinkProviderParams{
		UserID:   userID,
		Provider: provider,
	})
	if err != nil {
		log.Printf("ProviderHandler.Unlink: %v", err)
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}

	if result.RowsAffected() == 0 {
		// Disambiguate: is the provider not linked, or is it the last one?
		providers, err := h.Queries.GetProvidersByUserID(r.Context(), userID)
		if err != nil {
			log.Printf("ProviderHandler.Unlink: %v", err)
			http.Error(w, "database error", http.StatusInternalServerError)
			return
		}

		for _, p := range providers {
			if p.Provider == provider {
				http.Error(w, "cannot unlink last provider", http.StatusConflict)
				return
			}
		}

		http.Error(w, "provider not linked", http.StatusNotFound)
		return
	}

	// Best-effort upstream revocation: decrypt the stored access token and
	// call the provider's revoke endpoint. Failures are logged but do not
	// fail the unlink request — the DB row is already gone. Fire-and-forget
	// so the handler returns immediately; graceful shutdown drains BgTasks
	// before exiting so SIGTERM doesn't orphan the HTTP call mid-flight.
	if tokErr == nil && tokens.AccessToken.Valid && tokens.AccessToken.String != "" {
		if h.BgTasks != nil {
			h.BgTasks.Add(1)
		}
		go func(provider string, encryptedToken string) {
			if h.BgTasks != nil {
				defer h.BgTasks.Done()
			}
			plaintext, decErr := encrypt.DecryptNoTTL(encryptedToken)
			if decErr != nil {
				log.Printf("ProviderHandler.Unlink: decrypt token: %v", decErr)
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if revErr := auth.RevokeProviderToken(ctx, provider, string(plaintext)); revErr != nil {
				log.Printf("ProviderHandler.Unlink: upstream revoke: %v", revErr)
			}
		}(provider, tokens.AccessToken.String)
	}

	// Clear the gothic session cookie for this specific provider so the
	// browser no longer carries stale OAuth state that would let the next
	// re-link skip the consent screen.
	r2 := r.Clone(r.Context())
	q := r2.URL.Query()
	q.Set("provider", provider)
	r2.URL.RawQuery = q.Encode()
	if logoutErr := gothic.Logout(w, r2); logoutErr != nil {
		log.Printf("ProviderHandler.Unlink: gothic logout: %v", logoutErr)
	}

	// Invalidate backend caches for the unlinked provider.
	if provider == "discord" && h.Discord != nil {
		h.Discord.InvalidateUserCache(userID)
	}

	w.WriteHeader(http.StatusNoContent)
}

// GetProfile returns the authenticated user's profile (name, email).
// GET /api/user
func (h *ProviderHandler) GetProfile(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "not authenticated", http.StatusUnauthorized)
		return
	}

	userID, err := uuid.Parse(user.UserID)
	if err != nil {
		http.Error(w, "invalid user id", http.StatusInternalServerError)
		return
	}

	dbUser, err := h.Queries.GetUserByID(r.Context(), userID)
	if err != nil {
		log.Printf("ProviderHandler.GetProfile: %v", err)
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]string{
		"name":  dbUser.Name.String,
		"email": dbUser.Email,
	}); err != nil {
		log.Printf("ProviderHandler.GetProfile: failed to write response: %v", err)
	}
}

// UpdateProfile updates the authenticated user's name and email.
// PUT /api/user
func (h *ProviderHandler) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "not authenticated", http.StatusUnauthorized)
		return
	}

	userID, err := uuid.Parse(user.UserID)
	if err != nil {
		http.Error(w, "invalid user id", http.StatusInternalServerError)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBodySize)

	var body struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	body.Name = strings.TrimSpace(body.Name)
	body.Email = strings.TrimSpace(body.Email)

	if body.Email == "" {
		http.Error(w, "email is required", http.StatusBadRequest)
		return
	}

	if len(body.Name) > maxNameLength {
		http.Error(w, "name exceeds maximum length", http.StatusBadRequest)
		return
	}

	if len(body.Email) > maxEmailLength {
		http.Error(w, "email exceeds maximum length", http.StatusBadRequest)
		return
	}

	if !emailRegex.MatchString(body.Email) {
		http.Error(w, "invalid email format", http.StatusBadRequest)
		return
	}

	updated, err := h.Queries.UpdateUserProfile(r.Context(), sqlc.UpdateUserProfileParams{
		ID:    userID,
		Name:  pgtype.Text{String: body.Name, Valid: body.Name != ""},
		Email: body.Email,
	})
	if err != nil {
		log.Printf("ProviderHandler.UpdateProfile: %v", err)
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}

	// Update the session so the header reflects the new name immediately.
	if _, err := auth.SaveSession(r, w, auth.SessionUser{
		UserID:    user.UserID,
		Email:     updated.Email,
		Name:      updated.Name.String,
		AvatarURL: user.AvatarURL,
		Provider:  user.Provider,
	}); err != nil {
		log.Printf("ProviderHandler.UpdateProfile: save session: %v", err)
		http.Error(w, "failed to save session", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]string{
		"name":  updated.Name.String,
		"email": updated.Email,
	}); err != nil {
		log.Printf("ProviderHandler.UpdateProfile: failed to write response: %v", err)
	}
}

// DeleteAccount permanently deletes the authenticated user's account.
// All monitors, providers, and slack installations are cascade-deleted by the DB.
// DELETE /api/user
func (h *ProviderHandler) DeleteAccount(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "not authenticated", http.StatusUnauthorized)
		return
	}

	userID, err := uuid.Parse(user.UserID)
	if err != nil {
		http.Error(w, "invalid user id", http.StatusInternalServerError)
		return
	}

	if err := h.Queries.DeleteUser(r.Context(), userID); err != nil {
		log.Printf("ProviderHandler.DeleteAccount: %v", err)
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}

	// Clear the session cookie.
	if session, err := gothic.Store.Get(r, "watchemgo_user"); err == nil {
		session.Options.MaxAge = -1
		if err := session.Save(r, w); err != nil {
			log.Printf("ProviderHandler.DeleteAccount: clear session: %v", err)
		}
	}

	w.WriteHeader(http.StatusNoContent)
}

// unlink removes one provider while holding the user's row lock, in its own
// transaction, so two concurrent unlinks cannot both pass the last-provider
// guard and leave the user with no way to sign in.
func (h *ProviderHandler) unlink(ctx context.Context, arg sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
	if h.Pool == nil {
		return lockedUnlink(ctx, h.Queries, arg)
	}
	tx, err := h.Pool.Begin(ctx)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	result, err := lockedUnlink(ctx, sqlc.New(tx), arg)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return pgconn.CommandTag{}, err
	}
	return result, nil
}

// lockedUnlink locks the user row in one statement, then runs the guarded
// delete in the next, which therefore sees any concurrent unlink that
// committed while this one waited for the lock.
func lockedUnlink(ctx context.Context, q ProviderQuerier, arg sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
	if err := q.LockUser(ctx, arg.UserID); err != nil {
		return pgconn.CommandTag{}, err
	}
	return q.UnlinkProvider(ctx, arg)
}
