package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/sessions"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/markbates/goth"
	"github.com/markbates/goth/gothic"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/auth"
	"watchemgo/db/sqlc"
	"watchemgo/handlers"
	"watchemgo/notify"
)

func serveCallback(mux *http.ServeMux, provider string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, newRequest(http.MethodGet, "/auth/"+provider+"/callback", cookies...))
	return w
}

func TestCallbackLogin_ExistingUserUsesDatabaseProfile(t *testing.T) {
	pool := testPool(t)
	setupAuthEnv(t, false)
	existing := createUser(t, pool, "edited@example.test", "Edited Name")
	linkProvider(t, pool, existing.ID, "github", "gh-123")
	fakeOAuth(t, goth.User{Provider: "github", UserID: "gh-123", Email: "oauth@example.test", Name: "OAuth Name"}, nil)

	w := serveCallback(authMux(pool, nil, &pgUserStore{pool: pool}), "github")

	require.Equal(t, http.StatusTemporaryRedirect, w.Code, w.Body.String())
	assert.Equal(t, "/", w.Header().Get("Location"))
	sess, ok := parseSessionFrom(w)
	require.True(t, ok)
	assert.Equal(t, existing.ID.String(), sess.UserID, "session stores DB UUID, not provider ID")
	assert.Equal(t, "edited@example.test", sess.Email, "DB email wins over OAuth email")
	assert.Equal(t, "Edited Name", sess.Name)
	assert.Equal(t, "github", sess.Provider)
	assert.Equal(t, 1, countUsers(t, pool), "login must not create a user")
}

func TestCallbackSignup_CreatesUserProviderAndTokens(t *testing.T) {
	pool := testPool(t)
	setupAuthEnv(t, false)
	fakeOAuth(t, goth.User{
		Provider: "google", UserID: "g-777", Email: "new@example.test",
		Name: "New Person", AvatarURL: "https://example.test/a.png", AccessToken: "g-access-tok",
	}, nil)

	w := serveCallback(authMux(pool, nil, &pgUserStore{pool: pool}), "google")

	require.Equal(t, http.StatusTemporaryRedirect, w.Code, w.Body.String())
	assert.Equal(t, "/", w.Header().Get("Location"))
	sess, ok := parseSessionFrom(w)
	require.True(t, ok)
	uid, err := uuid.Parse(sess.UserID)
	require.NoError(t, err)

	user, err := sqlc.New(pool).GetUserByID(context.Background(), uid)
	require.NoError(t, err)
	assert.Equal(t, "new@example.test", user.Email)
	assert.Equal(t, "New Person", user.Name.String)
	assert.Equal(t, "https://example.test/a.png", user.AvatarUrl.String)
	assert.Equal(t, "https://example.test/a.png", sess.AvatarURL)
	assert.Equal(t, map[string]string{"google": "g-777"}, providersOf(t, pool, uid))
	access, refresh := storedToken(t, pool, uid, "google")
	assert.Equal(t, "g-access-tok", access)
	assert.Empty(t, refresh)
}

// racingStore simulates a concurrent callback for the same provider identity
// that wins the race between FindUserByProvider and CreateUserTx.
type racingStore struct {
	*pgUserStore
	winner uuid.UUID
}

func (s *racingStore) CreateUserTx(ctx context.Context, params sqlc.CreateUserParams, provider, providerID string) (sqlc.User, error) {
	q := sqlc.New(s.pool)
	winner, err := q.CreateUser(ctx, sqlc.CreateUserParams{Email: "winner@example.test"})
	if err != nil {
		return sqlc.User{}, err
	}
	if err := q.LinkProvider(ctx, sqlc.LinkProviderParams{UserID: winner.ID, Provider: provider, ProviderID: providerID}); err != nil {
		return sqlc.User{}, err
	}
	s.winner = winner.ID
	return s.pgUserStore.CreateUserTx(ctx, params, provider, providerID)
}

func TestCallbackSignup_RaceCleansUpOrphanUser(t *testing.T) {
	pool := testPool(t)
	setupAuthEnv(t, false)
	fakeOAuth(t, goth.User{Provider: "github", UserID: "gh-race", Email: "loser@example.test"}, nil)
	store := &racingStore{pgUserStore: &pgUserStore{pool: pool}}

	w := serveCallback(authMux(pool, nil, store), "github")

	require.Equal(t, http.StatusTemporaryRedirect, w.Code, w.Body.String())
	sess, ok := parseSessionFrom(w)
	require.True(t, ok)
	assert.Equal(t, store.winner.String(), sess.UserID, "session must belong to the user owning the provider link")
	assert.Equal(t, 1, countUsers(t, pool), "the losing user row must be deleted as an orphan")
}

func TestCallback_UndecodableSessionCookieDoesNotBlockLogin(t *testing.T) {
	pool := testPool(t)
	setupAuthEnv(t, false)
	existing := createUser(t, pool, "user@example.test", "User")
	linkProvider(t, pool, existing.ID, "github", "gh-1")
	fakeOAuth(t, goth.User{Provider: "github", UserID: "gh-1"}, nil)

	// A cookie signed under a rotated SESSION_SECRET.
	stale := httptest.NewRecorder()
	other := sessions.NewCookieStore([]byte("previous-secret"))
	s, _ := other.New(httptest.NewRequest(http.MethodGet, "/", nil), "watchemgo_user")
	s.Values["user_data"] = `{"user_id":"` + uuid.NewString() + `"}`
	require.NoError(t, s.Save(httptest.NewRequest(http.MethodGet, "/", nil), stale))
	staleCookie := findCookie(stale, "watchemgo_user")
	require.NotNil(t, staleCookie)

	w := serveCallback(authMux(pool, nil, &pgUserStore{pool: pool}), "github", staleCookie)

	require.Equal(t, http.StatusTemporaryRedirect, w.Code, w.Body.String())
	assert.Equal(t, "/", w.Header().Get("Location"), "must take the login path, not linking")
	sess, ok := parseSessionFrom(w)
	require.True(t, ok, "stale cookie must be overwritten with a valid session")
	assert.Equal(t, existing.ID.String(), sess.UserID)
}

func TestCallback_OAuthErrorReturns500WithoutSession(t *testing.T) {
	pool := testPool(t)
	setupAuthEnv(t, false)
	fakeOAuth(t, goth.User{}, errors.New("state token mismatch"))

	w := serveCallback(authMux(pool, nil, &pgUserStore{pool: pool}), "github")

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "authentication failed")
	assert.Nil(t, findCookie(w, "watchemgo_user"))
	assert.Equal(t, 0, countUsers(t, pool))
}

func TestCallback_DatabaseErrorReturns500(t *testing.T) {
	setupAuthEnv(t, false)
	pool := closedPool(t)
	fakeOAuth(t, goth.User{Provider: "github", UserID: "gh-1"}, nil)

	w := serveCallback(authMux(pool, nil, &pgUserStore{pool: pool}), "github")

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Contains(t, w.Body.String(), "database error")
	assert.Nil(t, findCookie(w, "watchemgo_user"))
}

func TestCallback_MockModeCreatesThenReusesDemoUser(t *testing.T) {
	pool := testPool(t)
	setupAuthEnv(t, true)
	original := gothic.CompleteUserAuth
	t.Cleanup(func() { gothic.CompleteUserAuth = original })
	gothic.CompleteUserAuth = func(http.ResponseWriter, *http.Request) (goth.User, error) {
		t.Error("mock mode must not contact an OAuth provider")
		return goth.User{}, errors.New("unexpected")
	}
	d := testDeps(notify.ChannelEmail)
	d.pool, d.users, d.mock = pool, &pgUserStore{pool: pool}, true
	mux := newMux(d)

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, newRequest(http.MethodPost, "/api/mock/login"))
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	first, ok := parseSessionFrom(w)
	require.True(t, ok)
	assert.Equal(t, "demo@example.test", first.Email)
	assert.Equal(t, "Local demo", first.Name)
	uid, err := uuid.Parse(first.UserID)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"google": "doggo-local-demo"}, providersOf(t, pool, uid))

	// Repeat sign-in with the existing session reuses the same account.
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, newRequest(http.MethodPost, "/api/mock/login", w.Result().Cookies()...))
	require.Equal(t, http.StatusNoContent, w2.Code, w2.Body.String())
	second, ok := parseSessionFrom(w2)
	require.True(t, ok)
	assert.Equal(t, first.UserID, second.UserID)
	assert.Equal(t, 1, countUsers(t, pool))
}

// --- account linking (callback with an existing session) ---

func TestCallbackLink(t *testing.T) {
	type fixture struct {
		pool    *pgxpool.Pool
		current sqlc.User
		cookies []*http.Cookie
	}
	setup := func(t *testing.T) (fixture, *http.ServeMux) {
		pool := testPool(t)
		setupAuthEnv(t, false)
		current := createUser(t, pool, "me@example.test", "Me")
		linkProvider(t, pool, current.ID, "google", "g-me")
		cookies := sessionCookies(t, auth.SessionUser{UserID: current.ID.String(), Email: current.Email, Provider: "google"})
		discord := &handlers.DiscordHandler{Queries: sqlc.New(pool)}
		return fixture{pool: pool, current: current, cookies: cookies}, authMux(pool, discord, &pgUserStore{pool: pool})
	}

	t.Run("links new provider and stores tokens", func(t *testing.T) {
		f, mux := setup(t)
		fakeOAuth(t, goth.User{Provider: "discord", UserID: "d-1", AccessToken: "d-access-tok", RefreshToken: "d-refresh-tok"}, nil)

		w := serveCallback(mux, "discord", f.cookies...)

		require.Equal(t, http.StatusTemporaryRedirect, w.Code, w.Body.String())
		assert.Equal(t, "/?linked=discord", w.Header().Get("Location"))
		assert.Equal(t, map[string]string{"google": "g-me", "discord": "d-1"}, providersOf(t, f.pool, f.current.ID))
		access, refresh := storedToken(t, f.pool, f.current.ID, "discord")
		assert.Equal(t, "d-access-tok", access)
		assert.Equal(t, "d-refresh-tok", refresh)
		assert.Equal(t, 1, countUsers(t, f.pool), "linking must not create a user")
		assert.Nil(t, findCookie(w, "watchemgo_user"), "linking keeps the existing session")
	})

	t.Run("return_to cookie is appended and cleared", func(t *testing.T) {
		f, mux := setup(t)
		fakeOAuth(t, goth.User{Provider: "github", UserID: "gh-me"}, nil)
		f.cookies = append(f.cookies, &http.Cookie{Name: handlers.LinkReturnCookie, Value: "monitors"})

		w := serveCallback(mux, "github", f.cookies...)

		require.Equal(t, http.StatusTemporaryRedirect, w.Code, w.Body.String())
		assert.Equal(t, "/?linked=github&return_to=monitors", w.Header().Get("Location"))
		cleared := findCookie(w, handlers.LinkReturnCookie)
		require.NotNil(t, cleared)
		assert.Negative(t, cleared.MaxAge)
	})

	t.Run("reconnecting an identity the user owns stores its fresh token", func(t *testing.T) {
		f, mux := setup(t)
		require.NoError(t, handlers.StoreProviderTokens(context.Background(), sqlc.New(f.pool), f.current.ID, "google", "expired-tok", ""))
		fakeOAuth(t, goth.User{Provider: "google", UserID: "g-me", AccessToken: "fresh-tok"}, nil)

		w := serveCallback(mux, "google", f.cookies...)

		require.Equal(t, http.StatusTemporaryRedirect, w.Code)
		assert.Equal(t, "/?linked=google", w.Header().Get("Location"))
		assert.Equal(t, map[string]string{"google": "g-me"}, providersOf(t, f.pool, f.current.ID))
		access, _ := storedToken(t, f.pool, f.current.ID, "google")
		assert.Equal(t, "fresh-tok", access, "reconnecting must replace the expired token")
	})

	t.Run("provider owned by another user is refused", func(t *testing.T) {
		f, mux := setup(t)
		other := createUser(t, f.pool, "other@example.test", "Other")
		linkProvider(t, f.pool, other.ID, "github", "gh-other")
		fakeOAuth(t, goth.User{Provider: "github", UserID: "gh-other", AccessToken: "stolen-tok"}, nil)
		f.cookies = append(f.cookies, &http.Cookie{Name: handlers.LinkReturnCookie, Value: "monitors"})

		w := serveCallback(mux, "github", f.cookies...)

		require.Equal(t, http.StatusTemporaryRedirect, w.Code)
		assert.Equal(t, "/?link_error=provider_taken&return_to=monitors", w.Header().Get("Location"))
		assert.Equal(t, map[string]string{"google": "g-me"}, providersOf(t, f.pool, f.current.ID))
		assert.Equal(t, map[string]string{"github": "gh-other"}, providersOf(t, f.pool, other.ID))
		access, _ := storedToken(t, f.pool, other.ID, "github")
		assert.Empty(t, access, "tokens must not be written to another user's link")
	})

	t.Run("second account of a linked provider is refused and keeps the first", func(t *testing.T) {
		f, mux := setup(t)
		linkProvider(t, f.pool, f.current.ID, "github", "gh-a")
		require.NoError(t, handlers.StoreProviderTokens(context.Background(), sqlc.New(f.pool), f.current.ID, "github", "a-tok", ""))
		fakeOAuth(t, goth.User{Provider: "github", UserID: "gh-b", AccessToken: "b-tok"}, nil)
		f.cookies = append(f.cookies, &http.Cookie{Name: handlers.LinkReturnCookie, Value: "monitors"})

		w := serveCallback(mux, "github", f.cookies...)

		require.Equal(t, http.StatusTemporaryRedirect, w.Code, w.Body.String())
		assert.Equal(t, "/?link_error=already_linked&return_to=monitors", w.Header().Get("Location"))
		assert.Equal(t, map[string]string{"google": "g-me", "github": "gh-a"}, providersOf(t, f.pool, f.current.ID))
		access, _ := storedToken(t, f.pool, f.current.ID, "github")
		assert.Equal(t, "a-tok", access, "the first account's token must not be overwritten")
	})

	t.Run("identity claimed by two accounts at once links exactly one", func(t *testing.T) {
		f, mux := setup(t)
		other := createUser(t, f.pool, "other@example.test", "Other")
		linkProvider(t, f.pool, other.ID, "google", "g-other")
		otherCookies := sessionCookies(t, auth.SessionUser{UserID: other.ID.String(), Email: other.Email, Provider: "google"})

		for i := range 20 {
			id := fmt.Sprintf("gh-race-%d", i)
			fakeOAuth(t, goth.User{Provider: "github", UserID: id, AccessToken: "tok"}, nil)
			var wg sync.WaitGroup
			locations := make([]string, 2)
			for j, cookies := range [][]*http.Cookie{f.cookies, otherCookies} {
				wg.Add(1)
				go func() {
					defer wg.Done()
					locations[j] = serveCallback(mux, "github", cookies...).Header().Get("Location")
				}()
			}
			wg.Wait()

			assert.ElementsMatch(t, []string{"/?linked=github", "/?link_error=provider_taken"}, locations, "round %d", i)
			for _, u := range []uuid.UUID{f.current.ID, other.ID} {
				_, err := sqlc.New(f.pool).UnlinkProvider(context.Background(), sqlc.UnlinkProviderParams{UserID: u, Provider: "github"})
				require.NoError(t, err)
			}
		}
	})

	t.Run("session for deleted user fails without linking", func(t *testing.T) {
		f, mux := setup(t)
		ghost := sessionCookies(t, auth.SessionUser{UserID: uuid.NewString()})
		fakeOAuth(t, goth.User{Provider: "github", UserID: "gh-ghost"}, nil)

		w := serveCallback(mux, "github", ghost...)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "database error")
		_, err := sqlc.New(f.pool).FindUserByProvider(context.Background(), sqlc.FindUserByProviderParams{Provider: "github", ProviderID: "gh-ghost"})
		assert.Error(t, err)
	})

	t.Run("malformed session user id", func(t *testing.T) {
		_, mux := setup(t)
		bad := sessionCookies(t, auth.SessionUser{UserID: "not-a-uuid"})
		fakeOAuth(t, goth.User{Provider: "github", UserID: "gh-x"}, nil)

		w := serveCallback(mux, "github", bad...)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "invalid session")
	})

	t.Run("database error", func(t *testing.T) {
		setupAuthEnv(t, false)
		pool := closedPool(t)
		cookies := sessionCookies(t, auth.SessionUser{UserID: uuid.NewString()})
		fakeOAuth(t, goth.User{Provider: "github", UserID: "gh-x"}, nil)

		w := serveCallback(authMux(pool, nil, &pgUserStore{pool: pool}), "github", cookies...)

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		assert.Contains(t, w.Body.String(), "database error")
	})
}

// --- storeOAuthTokens ---

func TestStoreOAuthTokens(t *testing.T) {
	pool := testPool(t)
	setupAuthEnv(t, false)
	ctx := context.Background()
	user := createUser(t, pool, "tokens@example.test", "")
	for _, p := range []string{"github", "google", "discord", "slack"} {
		linkProvider(t, pool, user.ID, p, p+"-id")
	}
	discord := &handlers.DiscordHandler{Queries: sqlc.New(pool)}

	storeOAuthTokens(ctx, pool, discord, user.ID, goth.User{Provider: "github", AccessToken: "gh-tok"})
	storeOAuthTokens(ctx, pool, discord, user.ID, goth.User{Provider: "google", AccessToken: "g-tok"})
	storeOAuthTokens(ctx, pool, discord, user.ID, goth.User{Provider: "discord", AccessToken: "d-tok", RefreshToken: "d-ref"})
	storeOAuthTokens(ctx, pool, discord, user.ID, goth.User{Provider: "slack", AccessToken: "s-tok"})

	for provider, want := range map[string][2]string{
		"github":  {"gh-tok", ""},
		"google":  {"g-tok", ""},
		"discord": {"d-tok", "d-ref"},
		"slack":   {"", ""}, // providers without a token use are ignored
	} {
		access, refresh := storedToken(t, pool, user.ID, provider)
		assert.Equal(t, want[0], access, provider)
		assert.Equal(t, want[1], refresh, provider)
	}

	t.Run("empty access token leaves stored tokens intact", func(t *testing.T) {
		storeOAuthTokens(ctx, pool, discord, user.ID, goth.User{Provider: "github"})
		access, _ := storedToken(t, pool, user.ID, "github")
		assert.Equal(t, "gh-tok", access)
	})

	t.Run("discord without handler is skipped", func(t *testing.T) {
		storeOAuthTokens(ctx, pool, nil, user.ID, goth.User{Provider: "discord", AccessToken: "new-d-tok"})
		access, _ := storedToken(t, pool, user.ID, "discord")
		assert.Equal(t, "d-tok", access)
	})

	t.Run("persistence failures are logged, not fatal", func(t *testing.T) {
		dead := closedPool(t)
		assert.NotPanics(t, func() {
			storeOAuthTokens(ctx, dead, nil, user.ID, goth.User{Provider: "github", AccessToken: "x"})
			storeOAuthTokens(ctx, dead, nil, user.ID, goth.User{Provider: "google", AccessToken: "x"})
			storeOAuthTokens(ctx, dead, &handlers.DiscordHandler{}, user.ID, goth.User{Provider: "discord", AccessToken: "x"})
		})
		access, _ := storedToken(t, pool, user.ID, "github")
		assert.Equal(t, "gh-tok", access)
	})
}

// --- pgUserStore ---

func TestPgUserStore_CreateUserTxIsAtomic(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	store := &pgUserStore{pool: pool}

	user, err := store.CreateUserTx(ctx, sqlc.CreateUserParams{Email: "tx@example.test"}, "github", "gh-tx")
	require.NoError(t, err)
	found, err := store.FindUserByProvider(ctx, sqlc.FindUserByProviderParams{Provider: "github", ProviderID: "gh-tx"})
	require.NoError(t, err)
	assert.Equal(t, user.ID, found.ID)

	// Invalid UTF-8 makes CreateUser fail inside the transaction.
	_, err = store.CreateUserTx(ctx, sqlc.CreateUserParams{Email: "\xff"}, "github", "gh-bad-email")
	require.Error(t, err)

	// Invalid UTF-8 in provider_id fails LinkProvider after CreateUser
	// succeeded; the user insert must be rolled back.
	_, err = store.CreateUserTx(ctx, sqlc.CreateUserParams{Email: "rollback@example.test"}, "github", "\xff")
	require.Error(t, err)
	assert.Equal(t, 1, countUsers(t, pool), "failed signups must leave no user rows")

	store.CleanupOrphan(ctx, user.ID)
	assert.Equal(t, 0, countUsers(t, pool))
}

func TestPgUserStore_DatabaseUnavailable(t *testing.T) {
	store := &pgUserStore{pool: closedPool(t)}
	ctx := context.Background()
	_, err := store.CreateUserTx(ctx, sqlc.CreateUserParams{Email: "x@example.test"}, "github", "gh")
	assert.Error(t, err)
	_, err = store.FindUserByProvider(ctx, sqlc.FindUserByProviderParams{Provider: "github", ProviderID: "gh"})
	assert.Error(t, err)
	assert.NotPanics(t, func() { store.CleanupOrphan(ctx, uuid.New()) })
}
