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
	"github.com/jackc/pgx/v5"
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

// --- List tests ---

func TestProviderList_Success(t *testing.T) {
	providers := []sqlc.GetProvidersByUserIDRow{
		{Provider: "google", ProviderID: "g-123"},
		{Provider: "github", ProviderID: "gh-456"},
	}

	h := &ProviderHandler{Queries: &mockProviderQuerier{
		getProvidersFn: func(_ context.Context, userID uuid.UUID) ([]sqlc.GetProvidersByUserIDRow, error) {
			assert.Equal(t, testUserID, userID)
			return providers, nil
		},
	}}

	req := authReq(http.MethodGet, "/api/user/providers", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got []sqlc.GetProvidersByUserIDRow
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Len(t, got, 2)
	assert.Equal(t, "google", got[0].Provider)
	assert.Equal(t, "github", got[1].Provider)
}

func TestProviderList_Empty(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{}}

	req := authReq(http.MethodGet, "/api/user/providers", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got []sqlc.GetProvidersByUserIDRow
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Empty(t, got)
}

func TestProviderList_Unauthenticated(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{}}

	req := unauthReq(http.MethodGet, "/api/user/providers")
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestProviderList_DBError(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{
		getProvidersFn: func(context.Context, uuid.UUID) ([]sqlc.GetProvidersByUserIDRow, error) {
			return nil, fmt.Errorf("connection refused")
		},
	}}

	req := authReq(http.MethodGet, "/api/user/providers", nil)
	rec := httptest.NewRecorder()
	h.List(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

// --- Unlink tests ---

func TestProviderUnlink_Success(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{
		unlinkProviderFn: func(_ context.Context, arg sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
			assert.Equal(t, testUserID, arg.UserID)
			assert.Equal(t, "github", arg.Provider)
			return pgconn.NewCommandTag("DELETE 1"), nil
		},
	}}

	req := authReq(http.MethodDelete, "/api/user/providers/github", nil)
	req.SetPathValue("provider", "github")
	rec := httptest.NewRecorder()
	h.Unlink(rec, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)
}

// The last-provider guard is only safe if the user row is locked, in its own
// statement, before the guarded delete runs.
func TestProviderUnlink_LocksUserBeforeDeleting(t *testing.T) {
	var order []string
	h := &ProviderHandler{Queries: &mockProviderQuerier{
		lockUserFn: func(_ context.Context, id uuid.UUID) error {
			assert.Equal(t, testUserID, id)
			order = append(order, "lock")
			return nil
		},
		unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
			order = append(order, "unlink")
			return pgconn.NewCommandTag("DELETE 1"), nil
		},
	}}

	req := authReq(http.MethodDelete, "/api/user/providers/github", nil)
	req.SetPathValue("provider", "github")
	rec := httptest.NewRecorder()
	h.Unlink(rec, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)
	assert.Equal(t, []string{"lock", "unlink"}, order)
}

func TestProviderUnlink_TxPath_LocksThenDeletesThenCommits(t *testing.T) {
	var sqls []string
	committed := false
	tx := &mockTx{
		execFn:   func(sql string) error { sqls = append(sqls, sql); return nil },
		commitFn: func() error { committed = true; return nil },
	}
	h := &ProviderHandler{
		Queries: &mockProviderQuerier{getProvidersFn: func(context.Context, uuid.UUID) ([]sqlc.GetProvidersByUserIDRow, error) {
			return nil, nil
		}},
		Pool: &mockTxBeginner{beginFn: func(context.Context) (pgx.Tx, error) { return tx, nil }},
	}

	req := authReq(http.MethodDelete, "/api/user/providers/github", nil)
	req.SetPathValue("provider", "github")
	h.Unlink(httptest.NewRecorder(), req)

	require.Len(t, sqls, 2)
	assert.Contains(t, sqls[0], "FOR UPDATE", "first statement must lock the user row")
	assert.Contains(t, sqls[1], "DELETE FROM user_providers", "the guarded delete must run after the lock")
	assert.True(t, committed)
}

func TestProviderUnlink_TxPath_BeginFails(t *testing.T) {
	h := &ProviderHandler{
		Queries: &mockProviderQuerier{},
		Pool:    &mockTxBeginner{beginFn: func(context.Context) (pgx.Tx, error) { return nil, errors.New("no connections") }},
	}
	req := authReq(http.MethodDelete, "/api/user/providers/github", nil)
	req.SetPathValue("provider", "github")
	rec := httptest.NewRecorder()
	h.Unlink(rec, req)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestProviderUnlink_LastProvider(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{
		unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
			// Atomic query returns 0 rows because it's the last provider.
			return pgconn.NewCommandTag("DELETE 0"), nil
		},
		getProvidersFn: func(context.Context, uuid.UUID) ([]sqlc.GetProvidersByUserIDRow, error) {
			// The provider IS in the list — so it must be the last-provider guard.
			return []sqlc.GetProvidersByUserIDRow{
				{Provider: "google", ProviderID: "g-123"},
			}, nil
		},
	}}

	req := authReq(http.MethodDelete, "/api/user/providers/google", nil)
	req.SetPathValue("provider", "google")
	rec := httptest.NewRecorder()
	h.Unlink(rec, req)

	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "cannot unlink last provider")
}

func TestProviderUnlink_NotLinked(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{
		unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("DELETE 0"), nil
		},
		getProvidersFn: func(context.Context, uuid.UUID) ([]sqlc.GetProvidersByUserIDRow, error) {
			// The user has google, but they tried to unlink github.
			return []sqlc.GetProvidersByUserIDRow{
				{Provider: "google", ProviderID: "g-123"},
			}, nil
		},
	}}

	req := authReq(http.MethodDelete, "/api/user/providers/github", nil)
	req.SetPathValue("provider", "github")
	rec := httptest.NewRecorder()
	h.Unlink(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "provider not linked")
}

func TestProviderUnlink_InvalidProvider(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{}}

	req := authReq(http.MethodDelete, "/api/user/providers/twitter", nil)
	req.SetPathValue("provider", "twitter")
	rec := httptest.NewRecorder()
	h.Unlink(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "invalid provider")
}

func TestProviderUnlink_Unauthenticated(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{}}

	req := unauthReq(http.MethodDelete, "/api/user/providers/google")
	req.SetPathValue("provider", "google")
	rec := httptest.NewRecorder()
	h.Unlink(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestProviderUnlink_DBError(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{
		unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
			return pgconn.CommandTag{}, fmt.Errorf("connection refused")
		},
	}}

	req := authReq(http.MethodDelete, "/api/user/providers/google", nil)
	req.SetPathValue("provider", "google")
	rec := httptest.NewRecorder()
	h.Unlink(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestProviderUnlink_DisambiguateDBError(t *testing.T) {
	// UnlinkProvider returns 0 rows, then GetProvidersByUserID also fails.
	h := &ProviderHandler{Queries: &mockProviderQuerier{
		unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("DELETE 0"), nil
		},
		getProvidersFn: func(context.Context, uuid.UUID) ([]sqlc.GetProvidersByUserIDRow, error) {
			return nil, fmt.Errorf("connection reset")
		},
	}}

	req := authReq(http.MethodDelete, "/api/user/providers/google", nil)
	req.SetPathValue("provider", "google")
	rec := httptest.NewRecorder()
	h.Unlink(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

// --- Unlink: InvalidateUserCache ---

func TestProviderUnlink_InvalidatesDiscordCache(t *testing.T) {
	discord := &DiscordHandler{}
	// Seed the cache so we can verify it's cleared.
	discord.cacheUserGuilds(testUserID, nil)

	h := &ProviderHandler{
		Queries: &mockProviderQuerier{
			unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
				return pgconn.NewCommandTag("DELETE 1"), nil
			},
		},
		Discord: discord,
	}

	req := authReq(http.MethodDelete, "/api/user/providers/discord", nil)
	req.SetPathValue("provider", "discord")
	rec := httptest.NewRecorder()
	h.Unlink(rec, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)

	// Verify the cache was invalidated.
	_, ok := discord.getCachedUserGuilds(testUserID)
	assert.False(t, ok, "expected discord user cache to be invalidated after unlink")
}

func TestProviderUnlink_NilDiscord_NoPanic(t *testing.T) {
	h := &ProviderHandler{
		Queries: &mockProviderQuerier{
			unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
				return pgconn.NewCommandTag("DELETE 1"), nil
			},
		},
		Discord: nil,
	}

	req := authReq(http.MethodDelete, "/api/user/providers/discord", nil)
	req.SetPathValue("provider", "discord")
	rec := httptest.NewRecorder()
	h.Unlink(rec, req)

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

	h := &ProviderHandler{Queries: &mockProviderQuerier{
		getProviderTokensFn: func(_ context.Context, arg sqlc.GetProviderTokensParams) (sqlc.GetProviderTokensRow, error) {
			assert.Equal(t, "discord", arg.Provider)
			return sqlc.GetProviderTokensRow{
				AccessToken: pgtype.Text{String: ciphertext, Valid: true},
			}, nil
		},
		unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("DELETE 1"), nil
		},
	}}

	req := authReq(http.MethodDelete, "/api/user/providers/discord", nil)
	req.SetPathValue("provider", "discord")
	rec := httptest.NewRecorder()
	h.Unlink(rec, req)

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

	h := &ProviderHandler{Queries: &mockProviderQuerier{
		getProviderTokensFn: func(context.Context, sqlc.GetProviderTokensParams) (sqlc.GetProviderTokensRow, error) {
			return sqlc.GetProviderTokensRow{}, nil // AccessToken.Valid == false
		},
		unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("DELETE 1"), nil
		},
	}}

	req := authReq(http.MethodDelete, "/api/user/providers/discord", nil)
	req.SetPathValue("provider", "discord")
	rec := httptest.NewRecorder()
	h.Unlink(rec, req)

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

	h := &ProviderHandler{Queries: &mockProviderQuerier{
		getProviderTokensFn: func(context.Context, sqlc.GetProviderTokensParams) (sqlc.GetProviderTokensRow, error) {
			return sqlc.GetProviderTokensRow{
				AccessToken: pgtype.Text{String: ciphertext, Valid: true},
			}, nil
		},
		unlinkProviderFn: func(context.Context, sqlc.UnlinkProviderParams) (pgconn.CommandTag, error) {
			return pgconn.NewCommandTag("DELETE 1"), nil
		},
	}}

	req := authReq(http.MethodDelete, "/api/user/providers/discord", nil)
	req.SetPathValue("provider", "discord")
	rec := httptest.NewRecorder()
	h.Unlink(rec, req)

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
	h := &ProviderHandler{Queries: &mockProviderQuerier{
		getUserByIDFn: func(_ context.Context, id uuid.UUID) (sqlc.User, error) {
			assert.Equal(t, testUserID, id)
			return sqlc.User{
				ID:    testUserID,
				Email: "alice@example.com",
				Name:  pgtype.Text{String: "Alice", Valid: true},
			}, nil
		},
	}}

	req := authReq(http.MethodGet, "/api/user", nil)
	rec := httptest.NewRecorder()
	h.GetProfile(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got map[string]string
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, "Alice", got["name"])
	assert.Equal(t, "alice@example.com", got["email"])
}

func TestGetProfile_Unauthenticated(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{}}

	req := unauthReq(http.MethodGet, "/api/user")
	rec := httptest.NewRecorder()
	h.GetProfile(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestGetProfile_DBError(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{
		getUserByIDFn: func(context.Context, uuid.UUID) (sqlc.User, error) {
			return sqlc.User{}, fmt.Errorf("connection refused")
		},
	}}

	req := authReq(http.MethodGet, "/api/user", nil)
	rec := httptest.NewRecorder()
	h.GetProfile(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

// --- UpdateProfile tests ---

func TestUpdateProfile_Success(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{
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
	}}

	req := authReq(http.MethodPut, "/api/user", map[string]string{
		"name":  "Bob",
		"email": "bob@example.com",
	})
	rec := httptest.NewRecorder()
	h.UpdateProfile(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var got map[string]string
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, "Bob", got["name"])
	assert.Equal(t, "bob@example.com", got["email"])
}

func TestUpdateProfile_EmptyEmail(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{}}

	req := authReq(http.MethodPut, "/api/user", map[string]string{
		"name":  "Bob",
		"email": "",
	})
	rec := httptest.NewRecorder()
	h.UpdateProfile(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "email is required")
}

func TestUpdateProfile_InvalidEmailFormat(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{}}

	cases := []struct {
		name  string
		email string
	}{
		{"no at sign", "bobexample.com"},
		{"no domain", "bob@"},
		{"no local part", "@example.com"},
		{"spaces", "bob @example.com"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := authReq(http.MethodPut, "/api/user", map[string]string{
				"name":  "Bob",
				"email": tc.email,
			})
			rec := httptest.NewRecorder()
			h.UpdateProfile(rec, req)

			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Contains(t, rec.Body.String(), "invalid email format")
		})
	}
}

func TestUpdateProfile_NameTooLong(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{}}

	req := authReq(http.MethodPut, "/api/user", map[string]string{
		"name":  strings.Repeat("a", 101),
		"email": "bob@example.com",
	})
	rec := httptest.NewRecorder()
	h.UpdateProfile(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "name exceeds maximum length")
}

func TestUpdateProfile_EmailTooLong(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{}}

	req := authReq(http.MethodPut, "/api/user", map[string]string{
		"name":  "Bob",
		"email": strings.Repeat("a", 245) + "@example.com",
	})
	rec := httptest.NewRecorder()
	h.UpdateProfile(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "email exceeds maximum length")
}

func TestUpdateProfile_Unauthenticated(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{}}

	req := unauthReq(http.MethodPut, "/api/user")
	rec := httptest.NewRecorder()
	h.UpdateProfile(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestUpdateProfile_InvalidBody(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{}}

	req := authReq(http.MethodPut, "/api/user", nil)
	req.Body = http.NoBody
	rec := httptest.NewRecorder()
	h.UpdateProfile(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestUpdateProfile_DBError(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{
		updateUserProfileFn: func(context.Context, sqlc.UpdateUserProfileParams) (sqlc.User, error) {
			return sqlc.User{}, fmt.Errorf("connection refused")
		},
	}}

	req := authReq(http.MethodPut, "/api/user", map[string]string{
		"name":  "Bob",
		"email": "bob@example.com",
	})
	rec := httptest.NewRecorder()
	h.UpdateProfile(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

// --- DeleteAccount tests ---

func TestDeleteAccount_Success(t *testing.T) {
	deleted := false
	h := &ProviderHandler{Queries: &mockProviderQuerier{
		deleteUserFn: func(_ context.Context, id uuid.UUID) error {
			assert.Equal(t, testUserID, id)
			deleted = true
			return nil
		},
	}}

	req := authReq(http.MethodDelete, "/api/user", nil)
	rec := httptest.NewRecorder()
	h.DeleteAccount(rec, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)
	assert.True(t, deleted)
}

func TestDeleteAccount_Unauthenticated(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{}}

	req := unauthReq(http.MethodDelete, "/api/user")
	rec := httptest.NewRecorder()
	h.DeleteAccount(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestDeleteAccount_DBError(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{
		deleteUserFn: func(context.Context, uuid.UUID) error {
			return fmt.Errorf("connection refused")
		},
	}}

	req := authReq(http.MethodDelete, "/api/user", nil)
	rec := httptest.NewRecorder()
	h.DeleteAccount(rec, req)

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

// Every provider endpoint shares the userID helper, so a session whose user_id
// isn't a UUID is rejected the same way as on every other authenticated route.
func TestProviderHandlers_MalformedSessionUserID(t *testing.T) {
	h := &ProviderHandler{Queries: &mockProviderQuerier{}}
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
			rec := httptest.NewRecorder()

			ep.call(rec, req)

			assert.Equal(t, http.StatusUnauthorized, rec.Code)
			assert.Contains(t, rec.Body.String(), "invalid session")
		})
	}
}
