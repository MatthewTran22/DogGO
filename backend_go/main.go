package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"github.com/markbates/goth"
	"github.com/markbates/goth/gothic"

	"watchemgo/auth"
	"watchemgo/db"
	"watchemgo/db/sqlc"
	"watchemgo/encrypt"
	"watchemgo/features"
	"watchemgo/handlers"
	"watchemgo/metrics"
	"watchemgo/mockmode"
	"watchemgo/notify"
	"watchemgo/recovery"
)

func main() {
	_ = godotenv.Load("../.env")
	if err := mockmode.Validate(); err != nil {
		log.Fatal(err)
	}
	feats := features.AlertChannels
	log.Printf("Alert channels on: %v", notify.ChannelsOn(feats))

	auth.InitAuth()

	if err := encrypt.Init(); err != nil {
		log.Fatalf("Failed to initialize encryption: %v", err)
	}

	minGap, err := recoveryMinGap(os.Getenv("RECOVERY_MIN_GAP"))
	if err != nil {
		log.Fatal(err)
	}

	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		log.Fatal("DATABASE_URL is required")
	}
	if err := db.WaitForConnection(context.Background(), databaseURL); err != nil {
		log.Fatal(err)
	}
	if err := db.RunMigrations(databaseURL); err != nil {
		log.Fatalf("Failed to run migrations: %v", err)
	}

	// Connect to DB
	pool, err := db.Connect(context.Background(), databaseURL)
	if err != nil {
		log.Fatalf("Failed to connect to database: %v", err)
	}
	defer pool.Close()

	queries := sqlc.New(pool)

	var discordClient *notify.DiscordClient
	if discordToken := os.Getenv("DISCORD_BOT_TOKEN"); discordToken != "" && !mockmode.Enabled() {
		discordHTTP := notify.NewDiscordHTTP(discordToken)
		discordClient = notify.NewDiscordClient(discordHTTP)
		log.Println("Discord client configured")
	}

	var slackClient *notify.SlackClient
	if slackID := os.Getenv("SLACK_CLIENT_ID"); slackID != "" && !mockmode.Enabled() {
		slackHTTP := notify.NewSlackHTTP()
		slackClient = notify.NewSlackClient(slackHTTP)
		log.Println("Slack client configured")
	}

	hb := &handlers.HeartbeatHandler{
		Queries: queries,
		Pool:    pool,
	}

	// Server-scoped tracker for goroutines handlers spawn for fire-and-forget
	// background work. Drained during graceful shutdown so SIGTERM doesn't
	// orphan in-flight upstream calls (e.g. OAuth token revocation).
	var bgTasks sync.WaitGroup

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	// Dedicated Prometheus metrics server. Access is restricted via
	// firewall rules (UFW/iptables) on the VM to allow only Prometheus.
	metricsSrv := metrics.ServeMetrics("watchemgo", "9090", "0.0.0.0:")

	mux := http.NewServeMux()

	// SPA + static assets are served by nginx (see nginx/nginx.conf).
	// The Go server handles /api/*, /auth/*, and health checks only.
	mux.HandleFunc("GET /health", healthHandler)
	mux.HandleFunc("GET /health/ready", readinessHandler(pool))
	mux.HandleFunc("GET /api/config", configHandler(feats))

	// API routes
	mux.HandleFunc("GET /api/me", auth.RequireUser(meHandler))
	mux.HandleFunc("POST /api/heartbeat", hb.Ping)

	// Server management routes (authenticated)
	servers := &handlers.ServerHandler{Queries: queries, Pool: pool, Features: feats}
	mux.HandleFunc("POST /api/servers", auth.RequireUser(servers.Create))
	mux.HandleFunc("GET /api/servers", auth.RequireUser(servers.List))
	mux.HandleFunc("GET /api/servers/{id}", auth.RequireUser(servers.Get))
	mux.HandleFunc("PUT /api/servers/{id}", auth.RequireUser(servers.Update))
	mux.HandleFunc("DELETE /api/servers/{id}", auth.RequireUser(servers.Delete))
	mux.HandleFunc("POST /api/servers/{id}/rotate", auth.RequireUser(servers.RotateKey))

	monitorPage := &handlers.MonitorPageHandler{Queries: queries}
	events := &handlers.EventsHandler{Queries: queries}
	uptime := &handlers.UptimeHandler{Queries: queries}
	registerMonitorRoutes(mux, auth.RequireUser, auth.OptionalUser, monitorPage, events, uptime)

	discord := &handlers.DiscordHandler{
		Client:       discordClient,
		Queries:      queries,
		ClientID:     os.Getenv("DISCORD_CLIENT_ID"),
		ClientSecret: os.Getenv("DISCORD_CLIENT_SECRET"),
	}

	providers := &handlers.ProviderHandler{Queries: queries, Pool: pool, Discord: discord, BgTasks: &bgTasks}
	mux.HandleFunc("GET /api/user", auth.RequireUser(providers.GetProfile))
	mux.HandleFunc("PUT /api/user", auth.RequireUser(providers.UpdateProfile))
	mux.HandleFunc("DELETE /api/user", auth.RequireUser(providers.DeleteAccount))
	mux.HandleFunc("GET /api/user/providers", auth.RequireUser(providers.List))
	mux.HandleFunc("DELETE /api/user/providers/{provider}", auth.RequireUser(providers.Unlink))

	slack := &handlers.SlackHandler{
		Client:       slackClient,
		Queries:      queries,
		ClientID:     os.Getenv("SLACK_CLIENT_ID"),
		ClientSecret: os.Getenv("SLACK_CLIENT_SECRET"),
		CallbackURL:  os.Getenv("SLACK_CALLBACK_URL"),
	}
	registerChannelRoutes(mux, auth.RequireUser, feats, discord, slack)

	// Auth routes
	login := callbackHandler(pool, discord, &pgUserStore{pool: pool})
	mux.HandleFunc("/auth/{provider}/callback", login)
	registerMockRoutes(mux, login)
	mux.HandleFunc("/auth/{provider}/logout", logoutHandler)
	mux.HandleFunc("/auth/{provider}", beginAuthHandler)

	// CSRF protection — exempt heartbeat (uses Bearer auth, not session cookies)
	// and OAuth callbacks (cross-site redirects from providers).
	handler := auth.CSRFProtect(mux, "/api/heartbeat", "/auth/")
	if mockmode.Enabled() {
		handler = mockExternalAuthDisabled(handler)
	}

	srv := &http.Server{
		Addr:           ":" + port,
		Handler:        handler,
		ReadTimeout:    10 * time.Second,
		WriteTimeout:   15 * time.Second,
		IdleTimeout:    60 * time.Second,
		MaxHeaderBytes: 1 << 20,
	}

	// Bind before taking recovery ownership; workers stay gated until recovery
	// commits. Startup fails if another API already owns this database.
	listener, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		log.Printf("Listen: %v", err)
		return
	}
	startupCtx, startupCancel := context.WithTimeout(context.Background(), 60*time.Second)
	coverage, err := recovery.Start(startupCtx, pool, minGap)
	startupCancel()
	if err != nil {
		_ = listener.Close()
		log.Printf("Recovery: %v", err)
		return
	}
	defer coverage.Close()

	// Start server in a goroutine so we can listen for shutdown signals.
	go func() {
		log.Printf("Server starting on port %s", port)
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("Server error: %v", err)
		}
	}()

	// Wait for interrupt signal, then drain in-flight requests.
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	checkpoint := time.NewTicker(recovery.CheckpointInterval)
	defer checkpoint.Stop()
	running := true
	for running {
		select {
		case <-sigChan:
			running = false
		case <-checkpoint.C:
			checkCtx, checkCancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := coverage.Checkpoint(checkCtx)
			checkCancel()
			if err != nil {
				log.Printf("Coverage checkpoint failed: %v", err)
			}
		}
	}
	coverage.Close()

	log.Println("Shutting down gracefully...")

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := metricsSrv.Shutdown(shutdownCtx); err != nil {
		log.Printf("Metrics server shutdown error: %v", err)
	}
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("Shutdown error: %v", err)
	}

	// Drain handler-spawned background goroutines, bounded by the remaining
	// shutdown budget so a hung upstream can't wedge the process forever.
	done := make(chan struct{})
	go func() { bgTasks.Wait(); close(done) }()
	select {
	case <-done:
	case <-shutdownCtx.Done():
		log.Println("Shutdown: background tasks did not finish in time")
	}

	shutdownCancel()
	log.Println("Server stopped")
}

func registerMonitorRoutes(
	mux *http.ServeMux,
	requireUser func(http.HandlerFunc) http.HandlerFunc,
	optionalUser func(http.HandlerFunc) http.HandlerFunc,
	monitorPage *handlers.MonitorPageHandler,
	events *handlers.EventsHandler,
	uptime *handlers.UptimeHandler,
) {
	// The monitor page and analytics data are read-only. Only the owner-scoped
	// public-access setting has a mutation route.
	mux.HandleFunc("GET /api/monitors/{id}", optionalUser(monitorPage.Show))
	mux.HandleFunc("GET /api/monitors/{id}/events", optionalUser(events.List))
	mux.HandleFunc("GET /api/monitors/{id}/uptime", optionalUser(uptime.Show))
	mux.HandleFunc("GET /api/monitors/{id}/public-access", requireUser(monitorPage.GetPublicAccess))
	mux.HandleFunc("PUT /api/monitors/{id}/public-access", requireUser(monitorPage.SetPublicAccess))
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	handlers.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// readinessHandler verifies the app can serve traffic by pinging the database.
// Used by smoke tests to gate on actual readiness (DB connected, migrations
// applied) rather than just process liveness.
func readinessHandler(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()

		var ready bool
		if err := pool.QueryRow(ctx, "SELECT monitoring_is_ready()").Scan(&ready); err != nil || !ready {
			log.Printf("readiness check failed: %v", err)
			handlers.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
			return
		}
		handlers.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
}

func logoutHandler(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	// A cookie that can't be decoded (e.g. signed before a SESSION_SECRET
	// rotation) must not stop the user signing out: log it and keep clearing.
	if err := gothic.Logout(w, auth.WithProvider(r, provider)); err != nil {
		log.Printf("logout: clearing OAuth session: %v", err)
	}

	if err := auth.ClearSession(w, r); err != nil {
		http.Error(w, "failed to clear session", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, "/", http.StatusTemporaryRedirect)
}

// pgUserStore implements auth.UserStore by wrapping a *pgxpool.Pool.
type pgUserStore struct {
	pool *pgxpool.Pool
}

func (s *pgUserStore) FindUserByProvider(ctx context.Context, arg sqlc.FindUserByProviderParams) (sqlc.User, error) {
	return sqlc.New(s.pool).FindUserByProvider(ctx, arg)
}

func (s *pgUserStore) CreateUserTx(ctx context.Context, params sqlc.CreateUserParams, provider, providerID string) (sqlc.User, error) {
	var user sqlc.User
	err := handlers.WithTx(ctx, s.pool, func(q *sqlc.Queries) error {
		var err error
		if user, err = q.CreateUser(ctx, params); err != nil {
			return err
		}
		return q.LinkProvider(ctx, sqlc.LinkProviderParams{
			UserID:     user.ID,
			Provider:   provider,
			ProviderID: providerID,
		})
	})
	if err != nil {
		return sqlc.User{}, err
	}
	return user, nil
}

func (s *pgUserStore) CleanupOrphan(ctx context.Context, id uuid.UUID) {
	if err := sqlc.New(s.pool).DeleteUser(ctx, id); err != nil {
		log.Printf("failed to clean up orphaned user %s: %v", id, err)
	}
}

func callbackHandler(pool *pgxpool.Pool, discord *handlers.DiscordHandler, store auth.UserStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var gothUser goth.User
		if mockmode.Enabled() {
			gothUser = goth.User{Provider: "google", UserID: "doggo-local-demo", Email: "demo@example.test", Name: "Local demo"}
		} else {
			var err error
			gothUser, err = gothic.CompleteUserAuth(w, auth.WithProvider(r, r.PathValue("provider")))
			if err != nil {
				log.Printf("oauth callback error: %v", err)
				http.Error(w, "authentication failed", http.StatusInternalServerError)
				return
			}
			// An existing session makes this account linking rather than sign-in.
			if sess, ok := auth.ParseSession(r); ok {
				handleLinkProvider(w, r, pool, discord, sess, gothUser)
				return
			}
		}

		dbUser, err := auth.UpsertUser(r.Context(), store, auth.OAuthIdentity{
			Provider:   gothUser.Provider,
			ProviderID: gothUser.UserID,
			Email:      gothUser.Email,
			Name:       gothUser.Name,
			AvatarURL:  gothUser.AvatarURL,
		})
		if err != nil {
			log.Printf("upsert user: %v", err)
			http.Error(w, "database error", http.StatusInternalServerError)
			return
		}

		if !mockmode.Enabled() {
			storeOAuthTokens(r.Context(), pool, discord, dbUser.ID, gothUser)
		}

		// Use DB values for name/email (user may have edited them in settings).
		// Fall back to OAuth values for new accounts where DB fields match OAuth.
		_, err = auth.SaveSession(r, w, auth.SessionUser{
			UserID:    dbUser.ID.String(),
			Email:     dbUser.Email,
			Name:      dbUser.Name.String,
			AvatarURL: dbUser.AvatarUrl.String,
			Provider:  gothUser.Provider,
		})
		if err != nil {
			log.Printf("save session: %v", err)
			http.Error(w, "failed to store session", http.StatusInternalServerError)
			return
		}

		if mockmode.Enabled() {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Redirect(w, r, "/", http.StatusTemporaryRedirect)
	}
}

// handleLinkProvider links an OAuth provider to the currently logged-in user.
// If the provider is already linked to a different user, redirects with an error.
func handleLinkProvider(w http.ResponseWriter, r *http.Request, pool *pgxpool.Pool, discord *handlers.DiscordHandler, sess auth.SessionUser, gothUser goth.User) {
	ctx := r.Context()
	q := sqlc.New(pool)

	userID, err := uuid.Parse(sess.UserID)
	if err != nil {
		http.Error(w, "invalid session", http.StatusInternalServerError)
		return
	}

	// Check if this provider identity is already linked to a user.
	existing, err := q.FindUserByProvider(ctx, sqlc.FindUserByProviderParams{
		Provider:   gothUser.Provider,
		ProviderID: gothUser.UserID,
	})
	if err == nil {
		// Provider is already linked to someone.
		if existing.ID == userID {
			// Already linked to this user — no-op, just redirect.
			http.Redirect(w, r, handlers.LinkRedirectURL(w, r, "/?linked="+gothUser.Provider), http.StatusTemporaryRedirect)
			return
		}
		// Linked to a different user — conflict.
		http.Redirect(w, r, handlers.LinkRedirectURL(w, r, "/?link_error=provider_taken"), http.StatusTemporaryRedirect)
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		log.Printf("handleLinkProvider: find user: %v", err)
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}

	// Provider is not linked to anyone — link it to the current user.
	if err := q.LinkProvider(ctx, sqlc.LinkProviderParams{
		UserID:     userID,
		Provider:   gothUser.Provider,
		ProviderID: gothUser.UserID,
	}); err != nil {
		log.Printf("handleLinkProvider: link provider: %v", err)
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}

	// LinkProvider's ON CONFLICT DO NOTHING hides two conflicts, so check who
	// owns the identity now: another user who claimed it concurrently, or
	// nobody because this user already has a different account at the
	// provider (one per provider). Either way, store no tokens.
	owner, err := q.FindUserByProvider(ctx, sqlc.FindUserByProviderParams{
		Provider:   gothUser.Provider,
		ProviderID: gothUser.UserID,
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		http.Redirect(w, r, handlers.LinkRedirectURL(w, r, "/?link_error=already_linked"), http.StatusTemporaryRedirect)
		return
	case err != nil:
		log.Printf("handleLinkProvider: confirm link: %v", err)
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	case owner.ID != userID:
		http.Redirect(w, r, handlers.LinkRedirectURL(w, r, "/?link_error=provider_taken"), http.StatusTemporaryRedirect)
		return
	}

	storeOAuthTokens(ctx, pool, discord, userID, gothUser)

	http.Redirect(w, r, handlers.LinkRedirectURL(w, r, "/?linked="+gothUser.Provider), http.StatusTemporaryRedirect)
}

// storeOAuthTokens encrypts and persists OAuth tokens for providers that need
// them. Discord tokens enable channel picker guild filtering; GitHub tokens
// enable upstream grant revocation on unlink.
func storeOAuthTokens(ctx context.Context, pool *pgxpool.Pool, discord *handlers.DiscordHandler, uid uuid.UUID, gothUser goth.User) {
	if gothUser.AccessToken == "" {
		return
	}
	switch gothUser.Provider {
	case "discord":
		if discord != nil {
			if err := discord.StoreTokens(ctx, uid, gothUser.AccessToken, gothUser.RefreshToken); err != nil {
				log.Printf("failed to store discord tokens for user %s: %v", uid, err)
			}
		}
	case "github", "google":
		if err := handlers.StoreProviderTokens(ctx, sqlc.New(pool), uid, gothUser.Provider, gothUser.AccessToken, ""); err != nil {
			log.Printf("failed to store %s tokens for user %s: %v", gothUser.Provider, uid, err)
		}
	}
}

func beginAuthHandler(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	// If the link flow was initiated from the monitors page, stash a
	// short-lived cookie so the callback knows where to send the user.
	handlers.SetLinkReturnTo(w, r.URL.Query().Get("return_to"))
	// Clear any cached OAuth session for this provider so gothic always
	// starts a fresh redirect. Without this, gothic reuses stale OAuth
	// data after unlink→re-link flows.
	_ = gothic.Logout(w, auth.WithProvider(r, provider))
	gothic.BeginAuthHandler(&handlers.ConsentRewriter{ResponseWriter: w}, auth.WithProvider(r, provider))
}

func meHandler(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "not authenticated", http.StatusUnauthorized)
		return
	}

	handlers.WriteJSON(w, http.StatusOK, user)
}

func registerMockRoutes(mux *http.ServeMux, login http.HandlerFunc) {
	if mockmode.Enabled() {
		mux.HandleFunc("POST /api/mock/login", login)
		log.Println("MOCK MODE: local demo login enabled; external authentication is disabled")
	}
}

func mockExternalAuthDisabled(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (strings.HasPrefix(r.URL.Path, "/auth/") && !strings.HasSuffix(r.URL.Path, "/logout")) || strings.HasPrefix(r.URL.Path, "/api/slack/") || strings.HasPrefix(r.URL.Path, "/api/discord/") || (r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/user/providers/")) {
			http.Error(w, "External account connections are disabled in mock mode; use email alerts to see delivery in the local alertworker logs.", http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// registerChannelRoutes adds the routes of each alert channel that is on; a
// turned-off channel's routes are not registered (404). The
// Discord handler exists either way because Discord login stores tokens
// through it.
func registerChannelRoutes(mux *http.ServeMux, requireUser func(http.HandlerFunc) http.HandlerFunc, feats map[string]bool, discord *handlers.DiscordHandler, slack *handlers.SlackHandler) {
	if feats[notify.ChannelDiscord] {
		mux.HandleFunc("GET /api/discord/channels", requireUser(discord.ListChannels))
	}
	if feats[notify.ChannelSlack] {
		mux.HandleFunc("GET /api/slack/install", requireUser(slack.Install))
		mux.HandleFunc("GET /api/slack/callback", requireUser(slack.Callback))
		mux.HandleFunc("GET /api/slack/channels", requireUser(slack.ListChannels))
		mux.HandleFunc("GET /api/slack/workspaces", requireUser(slack.ListWorkspaces))
		mux.HandleFunc("DELETE /api/slack/workspaces/{workspace_id}", requireUser(slack.Uninstall))
	}
}

// configHandler serves public config, including the alert channels that are on.
func configHandler(feats map[string]bool) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		cfg := map[string]any{"features": notify.ChannelsOn(feats)}
		if mockmode.Enabled() {
			cfg["mock_mode"] = "true"
		}
		if id := os.Getenv("DISCORD_CLIENT_ID"); id != "" {
			cfg["discord_client_id"] = id
		}
		if id := os.Getenv("SLACK_CLIENT_ID"); id != "" {
			cfg["slack_client_id"] = id
		}
		handlers.WriteJSON(w, http.StatusOK, cfg)
	}
}

// recoveryMinGap parses RECOVERY_MIN_GAP, the shortest DogGO outage that is
// recorded as a monitoring gap (with an outage notice and gap alerts). Shorter
// ones, such as a deploy restart of a few seconds, are ignored. Required, as a
// Go duration (e.g. "60s"); no default.
func recoveryMinGap(raw string) (time.Duration, error) {
	if raw == "" {
		return 0, errors.New("RECOVERY_MIN_GAP is required (a duration such as 60s)")
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("RECOVERY_MIN_GAP: invalid duration %q: %w", raw, err)
	}
	if d < 0 {
		return 0, fmt.Errorf("RECOVERY_MIN_GAP must not be negative, got %s", d)
	}
	return d, nil
}
