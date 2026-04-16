package handlers

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/markbates/goth/gothic"

	"watchemgo/auth"
	"watchemgo/db/sqlc"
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
	UnlinkProvider(ctx context.Context, arg sqlc.UnlinkProviderParams) (pgconn.CommandTag, error)
	GetUserByID(ctx context.Context, id uuid.UUID) (sqlc.User, error)
	UpdateUserProfile(ctx context.Context, arg sqlc.UpdateUserProfileParams) (sqlc.User, error)
	DeleteUser(ctx context.Context, id uuid.UUID) error
}

// ProviderHandler holds dependencies for account provider management endpoints.
type ProviderHandler struct {
	Queries ProviderQuerier
	Discord *DiscordHandler // nil-safe: if nil, no Discord cache to invalidate.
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

	result, err := h.Queries.UnlinkProvider(r.Context(), sqlc.UnlinkProviderParams{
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
