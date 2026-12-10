package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/auth"
	"watchemgo/db/sqlc"
	"watchemgo/encrypt"
)

// --- mock ---

type mockProviderQuerier struct {
	getProvidersFn      func(ctx context.Context, userID uuid.UUID) ([]sqlc.GetProvidersByUserIDRow, error)
	getProviderTokensFn func(ctx context.Context, arg sqlc.GetProviderTokensParams) (sqlc.GetProviderTokensRow, error)
	unlinkProviderFn    func(ctx context.Context, arg sqlc.UnlinkProviderParams) (pgconn.CommandTag, error)
	getUserByIDFn       func(ctx context.Context, id uuid.UUID) (sqlc.User, error)
	updateUserProfileFn func(ctx context.Context, arg sqlc.UpdateUserProfileParams) (sqlc.User, error)
	deleteUserFn        func(ctx context.Context, id uuid.UUID) error
	lockUserFn          func(ctx context.Context, id uuid.UUID) error
}

func (m *mockProviderQuerier) LockUser(ctx context.Context, id uuid.UUID) error {
	if m.lockUserFn != nil {
		return m.lockUserFn(ctx, id)
	}
	return nil
}

func (m *mockProviderQuerier) GetProvidersByUserID(ctx context.Context, userID uuid.UUID) ([]sqlc.GetProvidersByUserIDRow, error) {
	if m.getProvidersFn != nil {
		return m.getProvidersFn(ctx, userID)
	}
	return []sqlc.GetProvidersByUserIDRow{}, nil
}

func (m *mockProviderQuerier) GetProviderTokens(ctx context.Context, arg sqlc.GetProviderTokensParams) (sqlc.GetProviderTokensRow, error) {
	if m.getProviderTokensFn != nil {
		return m.getProviderTokensFn(ctx, arg)
	}
	return sqlc.GetProviderTokensRow{}, nil
}

func (m *mockProviderQuerier) UnlinkProvider(ctx context.Context, arg sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
	if m.unlinkProviderFn != nil {
		return m.unlinkProviderFn(ctx, arg)
	}
	return pgconn.NewCommandTag("DELETE 0"), nil
}

func (m *mockProviderQuerier) GetUserByID(ctx context.Context, id uuid.UUID) (sqlc.User, error) {
	if m.getUserByIDFn != nil {
		return m.getUserByIDFn(ctx, id)
	}
	return sqlc.User{}, nil
}

func (m *mockProviderQuerier) UpdateUserProfile(ctx context.Context, arg sqlc.UpdateUserProfileParams) (sqlc.User, error) {
	if m.updateUserProfileFn != nil {
		return m.updateUserProfileFn(ctx, arg)
	}
	return sqlc.User{}, nil
}

func (m *mockProviderQuerier) DeleteUser(ctx context.Context, id uuid.UUID) error {
	if m.deleteUserFn != nil {
		return m.deleteUserFn(ctx, id)
	}
	return nil
}

// newProviderHandler wires q as the handler's querier and, through the test
// TxRunner, as the querier Unlink's transaction sees — as main.go does with
// the real pool.
func newProviderHandler(q ProviderQuerier) *ProviderHandler {
	return &ProviderHandler{Queries: q, Tx: txFor(q)}
}

// --- List tests ---

func TestProviderList_Success(t *testing.T) {
	providers := []sqlc.GetProvidersByUserIDRow{
		{Provider: "google", ProviderID: "g-123"},
		{Provider: "github", ProviderID: "gh-456"},
	}

	h := newProviderHandler(&mockProviderQuerier{
		getProvidersFn: func(_ context.Context, userID uuid.UUID) ([]sqlc.GetProvidersByUserIDRow, error) {
			assert.Equal(t, testUserID, userID)
			return providers, nil
		},
	})

	req := authReq(http.MethodGet, "/api/user/providers", nil)
	rec := serve(h.List, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got []sqlc.GetProvidersByUserIDRow
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Len(t, got, 2)
	assert.Equal(t, "google", got[0].Provider)
	assert.Equal(t, "github", got[1].Provider)
}

func TestProviderList_Empty(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{})

	req := authReq(http.MethodGet, "/api/user/providers", nil)
	rec := serve(h.List, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got []sqlc.GetProvidersByUserIDRow
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Empty(t, got)
}

func TestProviderList_Unauthenticated(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{})

	req := unauthReq(http.MethodGet, "/api/user/providers")
	rec := serve(h.List, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestProviderList_DBError(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{
		getProvidersFn: func(context.Context, uuid.UUID) ([]sqlc.GetProvidersByUserIDRow, error) {
			return nil, fmt.Errorf("connection refused")
		},
	})

	req := authReq(http.MethodGet, "/api/user/providers", nil)
	rec := serve(h.List, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

// --- Unlink tests ---

func TestProviderUnlink_Success(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{
		unlinkProviderFn: func(_ context.Context, arg sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
			assert.Equal(t, testUserID, arg.UserID)
			assert.Equal(t, "github", arg.Provider)
			return pgconn.NewCommandTag("DELETE 1"), nil
		},
	})

	req := authReq(http.MethodDelete, "/api/user/providers/github", nil)
	req.SetPathValue("provider", "github")
	rec := serve(h.Unlink, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)
}

// TestProviderUnlink_Transaction drives Unlink through the test TxRunner. The
// last-provider guard is only safe if the user row is locked, in its own
// statement, before the guarded delete runs, both inside one transaction; the
// token read before it and the 0-row disambiguation after it stay on
// h.Queries, outside the transaction.
func TestProviderUnlink_Transaction(t *testing.T) {
	boom := errors.New("boom")
	google := []sqlc.GetProvidersByUserIDRow{{Provider: "google", ProviderID: "g-123"}}
	tests := []struct {
		name       string
		provider   string
		lockErr    error
		unlinkTag  string
		unlinkErr  error
		commitErr  error
		wantStatus int
		wantBody   string
		wantCalls  []string
		wantCommit bool
	}{
		{
			name: "unlink commits", provider: "github", unlinkTag: "DELETE 1",
			wantStatus: http.StatusNoContent, wantCalls: []string{"lock", "unlink"}, wantCommit: true,
		},
		{
			name: "last-provider guard is a 409", provider: "google", unlinkTag: "DELETE 0",
			wantStatus: http.StatusConflict, wantBody: "cannot unlink last provider", wantCalls: []string{"lock", "unlink"}, wantCommit: true,
		},
		{
			name: "provider not linked is a 404", provider: "github", unlinkTag: "DELETE 0",
			wantStatus: http.StatusNotFound, wantBody: "provider not linked", wantCalls: []string{"lock", "unlink"}, wantCommit: true,
		},
		{
			name: "lock failure rolls back", provider: "github", lockErr: boom,
			wantStatus: http.StatusInternalServerError, wantBody: "database error", wantCalls: []string{"lock"},
		},
		{
			name: "delete failure rolls back", provider: "github", unlinkErr: boom,
			wantStatus: http.StatusInternalServerError, wantBody: "database error", wantCalls: []string{"lock", "unlink"},
		},
		{
			name: "commit failure is a 500", provider: "github", unlinkTag: "DELETE 1", commitErr: boom,
			wantStatus: http.StatusInternalServerError, wantBody: "database error", wantCalls: []string{"lock", "unlink"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls []string
			inTx := &mockProviderQuerier{
				lockUserFn: func(_ context.Context, id uuid.UUID) error {
					assert.Equal(t, testUserID, id)
					calls = append(calls, "lock")
					return tt.lockErr
				},
				unlinkProviderFn: func(_ context.Context, arg sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
					assert.Equal(t, sqlc.UnlinkProviderParams{UserID: testUserID, Provider: tt.provider}, arg)
					calls = append(calls, "unlink")
					return pgconn.NewCommandTag(tt.unlinkTag), tt.unlinkErr
				},
			}
			outside := &mockProviderQuerier{
				lockUserFn: func(context.Context, uuid.UUID) error {
					t.Error("LockUser must run inside the transaction")
					return nil
				},
				unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
					t.Error("UnlinkProvider must run inside the transaction")
					return pgconn.CommandTag{}, nil
				},
				getProvidersFn: func(context.Context, uuid.UUID) ([]sqlc.GetProvidersByUserIDRow, error) {
					return google, nil
				},
			}
			tx := txFor[ProviderQuerier](inTx)
			tx.commitErr = tt.commitErr
			h := &ProviderHandler{Queries: outside, Tx: tx}

			req := authReq(http.MethodDelete, "/api/user/providers/"+tt.provider, nil)
			req.SetPathValue("provider", tt.provider)
			rec := serve(h.Unlink, req)

			assert.Equal(t, tt.wantStatus, rec.Code)
			assert.Contains(t, rec.Body.String(), tt.wantBody)
			assert.Equal(t, tt.wantCalls, calls)
			if tt.wantCommit {
				tx.assertCommitted(t)
			} else {
				tx.assertRolledBack(t)
			}
		})
	}
}

func TestProviderUnlink_BeginFailureIs500(t *testing.T) {
	q := &mockProviderQuerier{lockUserFn: func(context.Context, uuid.UUID) error {
		t.Error("no statement may run when the transaction cannot begin")
		return nil
	}}
	tx := txFor[ProviderQuerier](q)
	tx.beginErr = errors.New("no connections")
	h := &ProviderHandler{Queries: q, Tx: tx}

	req := authReq(http.MethodDelete, "/api/user/providers/github", nil)
	req.SetPathValue("provider", "github")
	rec := serve(h.Unlink, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Zero(t, tx.runs)
}

func TestProviderUnlink_InvalidProvider(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{})

	req := authReq(http.MethodDelete, "/api/user/providers/twitter", nil)
	req.SetPathValue("provider", "twitter")
	rec := serve(h.Unlink, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "invalid provider")
}

func TestProviderUnlink_Unauthenticated(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{})

	req := unauthReq(http.MethodDelete, "/api/user/providers/google")
	req.SetPathValue("provider", "google")
	rec := serve(h.Unlink, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestProviderUnlink_DBError(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{
		unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
			return pgconn.CommandTag{}, fmt.Errorf("connection refused")
		},
	})

	req := authReq(http.MethodDelete, "/api/user/providers/google", nil)
	req.SetPathValue("provider", "google")
	rec := serve(h.Unlink, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestProviderUnlink_DisambiguateDBError(t *testing.T) {
	// UnlinkProvider returns 0 rows, then GetProvidersByUserID also fails.
	h := newProviderHandler(&mockProviderQuerier{
		unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("DELETE 0"), nil
		},
		getProvidersFn: func(context.Context, uuid.UUID) ([]sqlc.GetProvidersByUserIDRow, error) {
			return nil, fmt.Errorf("connection reset")
		},
	})

	req := authReq(http.MethodDelete, "/api/user/providers/google", nil)
	req.SetPathValue("provider", "google")
	rec := serve(h.Unlink, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

// --- Unlink: InvalidateUserCache ---

func TestProviderUnlink_InvalidatesDiscordCache(t *testing.T) {
	discord := &DiscordHandler{}
	// Seed the cache so we can verify it's cleared.
	discord.cacheUserGuilds(testUserID, nil)

	h := newProviderHandler(&mockProviderQuerier{
		unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("DELETE 1"), nil
		},
	})
	h.Discord = discord

	req := authReq(http.MethodDelete, "/api/user/providers/discord", nil)
	req.SetPathValue("provider", "discord")
	rec := serve(h.Unlink, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)

	// Verify the cache was invalidated.
	_, ok := discord.getCachedUserGuilds(testUserID)
	assert.False(t, ok, "expected discord user cache to be invalidated after unlink")
}

func TestProviderUnlink_NilDiscord_NoPanic(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{
		unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("DELETE 1"), nil
		},
	})
	h.Discord = nil

	req := authReq(http.MethodDelete, "/api/user/providers/discord", nil)
	req.SetPathValue("provider", "discord")
	rec := serve(h.Unlink, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)
}

// --- Unlink: upstream revocation path ---

func TestProviderUnlink_RevokesUpstreamToken(t *testing.T) {
	// Stand up a fake Discord revoke endpoint and point auth.revokeEndpoints
	// at it so the Unlink handler's best-effort RevokeProviderToken call
	// actually round-trips through our fake instead of discord.com.
	t.Setenv("DISCORD_CLIENT_ID", "cid")
	t.Setenv("DISCORD_CLIENT_SECRET", "csecret")

	done := make(chan string, 1) // receives the token posted to the fake revoke endpoint
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		done <- r.Form.Get("token")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	restore := auth.SetRevokeEndpoints(srv.URL, "http://unused/%s", "http://unused")
	defer restore()

	// Encrypt a known plaintext so the handler can DecryptNoTTL it.
	ciphertext, err := encrypt.Encrypt([]byte("real-access-token"))
	require.NoError(t, err)

	h := newProviderHandler(&mockProviderQuerier{
		getProviderTokensFn: func(_ context.Context, arg sqlc.GetProviderTokensParams) (sqlc.GetProviderTokensRow, error) {
			assert.Equal(t, "discord", arg.Provider)
			return sqlc.GetProviderTokensRow{
				AccessToken: pgtype.Text{String: ciphertext, Valid: true},
			}, nil
		},
		unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("DELETE 1"), nil
		},
	})

	req := authReq(http.MethodDelete, "/api/user/providers/discord", nil)
	req.SetPathValue("provider", "discord")
	rec := serve(h.Unlink, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)

	// The revocation now runs in a background goroutine — wait for it.
	select {
	case gotToken := <-done:
		assert.Equal(t, "real-access-token", gotToken, "expected the decrypted plaintext token at the upstream")
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for upstream revoke endpoint to be called")
	}
}

func TestProviderUnlink_NoStoredToken_SkipsRevoke(t *testing.T) {
	// No AccessToken in the GetProviderTokens row → revoke must not be called.
	var revokeHit bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		revokeHit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	restore := auth.SetRevokeEndpoints(srv.URL, "http://unused/%s", "http://unused")
	defer restore()

	h := newProviderHandler(&mockProviderQuerier{
		getProviderTokensFn: func(context.Context, sqlc.GetProviderTokensParams) (sqlc.GetProviderTokensRow, error) {
			return sqlc.GetProviderTokensRow{}, nil // AccessToken.Valid == false
		},
		unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("DELETE 1"), nil
		},
	})

	req := authReq(http.MethodDelete, "/api/user/providers/discord", nil)
	req.SetPathValue("provider", "discord")
	rec := serve(h.Unlink, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)
	assert.False(t, revokeHit, "no stored token — revoke endpoint should not have been called")
}

func TestProviderUnlink_RevokeFailure_StillSucceeds(t *testing.T) {
	// Upstream revoke returns 500; the unlink must still return 204 because
	// revocation is best-effort (the DB row is already gone).
	t.Setenv("DISCORD_CLIENT_ID", "cid")
	t.Setenv("DISCORD_CLIENT_SECRET", "csecret")
	done := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		defer func() { done <- struct{}{} }()
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	restore := auth.SetRevokeEndpoints(srv.URL, "http://unused/%s", "http://unused")
	defer restore()

	ciphertext, err := encrypt.Encrypt([]byte("tok"))
	require.NoError(t, err)

	h := newProviderHandler(&mockProviderQuerier{
		getProviderTokensFn: func(context.Context, sqlc.GetProviderTokensParams) (sqlc.GetProviderTokensRow, error) {
			return sqlc.GetProviderTokensRow{
				AccessToken: pgtype.Text{String: ciphertext, Valid: true},
			}, nil
		},
		unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("DELETE 1"), nil
		},
	})

	req := authReq(http.MethodDelete, "/api/user/providers/discord", nil)
	req.SetPathValue("provider", "discord")
	rec := serve(h.Unlink, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)

	// Wait for the background goroutine to hit the fake server before
	// defer-restore() tears down the revoke endpoints.
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for background revoke goroutine")
	}
}

// --- GetProfile tests ---

func TestGetProfile_Success(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{
		getUserByIDFn: func(_ context.Context, id uuid.UUID) (sqlc.User, error) {
			assert.Equal(t, testUserID, id)
			return sqlc.User{
				ID:    testUserID,
				Email: "alice@example.com",
				Name:  pgtype.Text{String: "Alice", Valid: true},
			}, nil
		},
	})

	req := authReq(http.MethodGet, "/api/user", nil)
	rec := serve(h.GetProfile, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got map[string]string
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, "Alice", got["name"])
	assert.Equal(t, "alice@example.com", got["email"])
}

func TestGetProfile_Unauthenticated(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{})

	req := unauthReq(http.MethodGet, "/api/user")
	rec := serve(h.GetProfile, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestGetProfile_DBError(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{
		getUserByIDFn: func(context.Context, uuid.UUID) (sqlc.User, error) {
			return sqlc.User{}, fmt.Errorf("connection refused")
		},
	})

	req := authReq(http.MethodGet, "/api/user", nil)
	rec := serve(h.GetProfile, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

// --- UpdateProfile tests ---

func TestUpdateProfile_Success(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{
		updateUserProfileFn: func(_ context.Context, arg sqlc.UpdateUserProfileParams) (sqlc.User, error) {
			assert.Equal(t, testUserID, arg.ID)
			assert.Equal(t, "Bob", arg.Name.String)
			assert.Equal(t, "bob@example.com", arg.Email)
			return sqlc.User{
				ID:    testUserID,
				Email: arg.Email,
				Name:  arg.Name,
			}, nil
		},
	})

	req := authReq(http.MethodPut, "/api/user", map[string]string{
		"name":  "Bob",
		"email": "bob@example.com",
	})
	rec := serve(h.UpdateProfile, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got map[string]string
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, "Bob", got["name"])
	assert.Equal(t, "bob@example.com", got["email"])
}

func TestUpdateProfile_ValidationErrors(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{})

	for _, tc := range []struct {
		name, nameField, email, wantMsg string
	}{
		{"empty email", "Bob", "", "email is required"},
		{"email without at sign", "Bob", "bobexample.com", "invalid email format"},
		{"email without domain", "Bob", "bob@", "invalid email format"},
		{"email without local part", "Bob", "@example.com", "invalid email format"},
		{"email with spaces", "Bob", "bob @example.com", "invalid email format"},
		{"name too long", strings.Repeat("a", 101), "bob@example.com", "name exceeds maximum length"},
		{"email too long", "Bob", strings.Repeat("a", 245) + "@example.com", "email exceeds maximum length"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := authReq(http.MethodPut, "/api/user", map[string]string{"name": tc.nameField, "email": tc.email})
			rec := serve(h.UpdateProfile, req)

			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Contains(t, rec.Body.String(), tc.wantMsg)
		})
	}
}

func TestUpdateProfile_Unauthenticated(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{})

	req := unauthReq(http.MethodPut, "/api/user")
	rec := serve(h.UpdateProfile, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestUpdateProfile_InvalidBody(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{})

	req := authReq(http.MethodPut, "/api/user", nil)
	req.Body = http.NoBody
	rec := serve(h.UpdateProfile, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestUpdateProfile_DBError(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{
		updateUserProfileFn: func(context.Context, sqlc.UpdateUserProfileParams) (sqlc.User, error) {
			return sqlc.User{}, fmt.Errorf("connection refused")
		},
	})

	req := authReq(http.MethodPut, "/api/user", map[string]string{
		"name":  "Bob",
		"email": "bob@example.com",
	})
	rec := serve(h.UpdateProfile, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

// --- DeleteAccount tests ---

func TestDeleteAccount_Success(t *testing.T) {
	deleted := false
	h := newProviderHandler(&mockProviderQuerier{
		deleteUserFn: func(_ context.Context, id uuid.UUID) error {
			assert.Equal(t, testUserID, id)
			deleted = true
			return nil
		},
	})

	req := authReq(http.MethodDelete, "/api/user", nil)
	rec := serve(h.DeleteAccount, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)
	assert.True(t, deleted)
}

func TestDeleteAccount_Unauthenticated(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{})

	req := unauthReq(http.MethodDelete, "/api/user")
	rec := serve(h.DeleteAccount, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestDeleteAccount_DBError(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{
		deleteUserFn: func(context.Context, uuid.UUID) error {
			return fmt.Errorf("connection refused")
		},
	})

	req := authReq(http.MethodDelete, "/api/user", nil)
	rec := serve(h.DeleteAccount, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

// Every provider endpoint shares the userID helper, so a session whose user_id
// isn't a UUID is rejected the same way as on every other authenticated route.
func TestProviderHandlers_MalformedSessionUserID(t *testing.T) {
	h := newProviderHandler(&mockProviderQuerier{})
	endpoints := []struct {
		name   string
		method string
		path   string
		call   http.HandlerFunc
	}{
		{"List", http.MethodGet, "/api/user/providers", h.List},
		{"Unlink", http.MethodDelete, "/api/user/providers/github", h.Unlink},
		{"GetProfile", http.MethodGet, "/api/user", h.GetProfile},
		{"UpdateProfile", http.MethodPut, "/api/user", h.UpdateProfile},
		{"DeleteAccount", http.MethodDelete, "/api/user", h.DeleteAccount},
	}
	for _, ep := range endpoints {
		t.Run(ep.name, func(t *testing.T) {
			req := httptest.NewRequest(ep.method, ep.path, nil)
			req.SetPathValue("provider", "github")
			req = req.WithContext(auth.ContextWithUser(req.Context(), auth.SessionUser{UserID: "not-a-uuid"}))

			rec := serve(ep.call, req)

			assert.Equal(t, http.StatusUnauthorized, rec.Code)
			assert.Contains(t, rec.Body.String(), "invalid session")
		})
	}
}
