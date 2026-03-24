package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/joho/godotenv/autoload"
	"github.com/markbates/goth"
	"github.com/markbates/goth/gothic"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"watchemgo/auth"
	"watchemgo/db"
	"watchemgo/db/sqlc"
	"watchemgo/encrypt"
	"watchemgo/handlers"
	_ "watchemgo/metrics" // Register Prometheus metrics.
	"watchemgo/notify"
)

func main() {
	auth.InitAuth()

	if err := encrypt.Init(); err != nil {
		log.Fatalf("Failed to initialize encryption: %v", err)
	}

	// Validate SMTP config early — before any defers — so log.Fatalf
	// doesn't skip cleanup of resources allocated later.
	smtpHost := os.Getenv("SMTP_HOST")
	smtpPort := os.Getenv("SMTP_PORT")
	smtpUser := os.Getenv("SMTP_USER")
	smtpPass := os.Getenv("SMTP_PASS")
	smtpFrom := os.Getenv("SMTP_FROM")
	if smtpHost != "" {
		var missing []string
		if smtpPort == "" {
			missing = append(missing, "SMTP_PORT")
		}
		if smtpUser == "" {
			missing = append(missing, "SMTP_USER")
		}
		if smtpPass == "" {
			missing = append(missing, "SMTP_PASS")
		}
		if smtpFrom == "" {
			missing = append(missing, "SMTP_FROM")
		}
		if len(missing) > 0 {
			log.Fatalf("SMTP_HOST is set but missing required SMTP vars: %v", missing)
		}
	}

	// Run DB migrations
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		log.Fatal("DATABASE_URL is required")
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

	var smtpAlerter notify.Alerter
	if smtpHost != "" {
		smtpAlerter = notify.NewSMTPAlerter(smtpHost, smtpPort, smtpUser, smtpPass, smtpFrom)
		log.Println("SMTP alerter configured")
	}

	var discordAlerter *notify.DiscordAlerter
	var discordClient *notify.DiscordClient
	if discordToken := os.Getenv("DISCORD_BOT_TOKEN"); discordToken != "" {
		discordHTTP := notify.NewDiscordHTTP(discordToken)
		discordAlerter = notify.NewDiscordAlerter(discordHTTP)
		discordClient = notify.NewDiscordClient(discordHTTP)
		log.Println("Discord alerter configured")
	}

	var slackAlerter *notify.SlackAlerter
	var slackClient *notify.SlackClient
	if slackID := os.Getenv("SLACK_CLIENT_ID"); slackID != "" {
		slackHTTP := notify.NewSlackHTTP()
		slackAlerter = notify.NewSlackAlerter(slackHTTP)
		slackClient = notify.NewSlackClient(slackHTTP)
		log.Println("Slack alerter configured")
	}

	notifier := notify.NewNotificationService(smtpAlerter, discordAlerter, slackAlerter)

	timerMgr := handlers.NewStaleTimerManager(queries, notifier)
	timerMgr.LoadExisting(context.Background())

	hb := &handlers.HeartbeatHandler{
		Queries:   queries,
		Timers:    timerMgr,
		Notifier:  notifier,
		MaxJitter: 5 * time.Second,
	}
	sweepCtx, sweepCancel := context.WithCancel(context.Background())
	defer sweepCancel()
	hb.StartLimiterSweep(sweepCtx)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	// Dedicated Prometheus metrics server. Access is restricted via
	// firewall rules (UFW/iptables) on the VM to allow only Prometheus.
	metricsPort := os.Getenv("METRICS_PORT")
	if metricsPort == ""{
		metricsPort = "9090"
	}
	metricsMux := http.NewServeMux()
	metricsMux.Handle("GET /metrics", promhttp.Handler())
	metricsSrv := &http.Server{
		Addr:         "0.0.0.0:" + metricsPort,
		Handler:      metricsMux,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 10 * time.Second,
	}
	go func() {
		log.Printf("Metrics server starting on 0.0.0.0:%s", metricsPort)
		if err := metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("Metrics server error: %v", err)
		}
	}()

	mux := http.NewServeMux()

	// Static files
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.Dir("static"))))
	mux.HandleFunc("GET /{$}", indexHandler)
	mux.HandleFunc("GET /health", healthHandler)
	mux.HandleFunc("GET /health/ready", readinessHandler(pool))
	mux.HandleFunc("GET /api/config", configHandler)

	// API routes
	mux.HandleFunc("GET /api/me", auth.RequireUser(meHandler))
	mux.HandleFunc("GET /api/heartbeat", hb.Ping)
	mux.HandleFunc("POST /api/heartbeat", hb.Ping)

	// Server management routes (authenticated)
	servers := &handlers.ServerHandler{Queries: queries, Timers: timerMgr, Pool: pool}
	mux.HandleFunc("POST /api/servers", auth.RequireUser(servers.Create))
	mux.HandleFunc("GET /api/servers", auth.RequireUser(servers.List))
	mux.HandleFunc("GET /api/servers/{id}", auth.RequireUser(servers.Get))
	mux.HandleFunc("PUT /api/servers/{id}", auth.RequireUser(servers.Update))
	mux.HandleFunc("DELETE /api/servers/{id}", auth.RequireUser(servers.Delete))
	mux.HandleFunc("POST /api/servers/{id}/rotate", auth.RequireUser(servers.RotateKey))

	discord := &handlers.DiscordHandler{
		Client:       discordClient,
		Queries:      queries,
		ClientID:     os.Getenv("DISCORD_CLIENT_ID"),
		ClientSecret: os.Getenv("DISCORD_CLIENT_SECRET"),
	}
	mux.HandleFunc("GET /api/discord/channels", auth.RequireUser(discord.ListChannels))

	providers := &handlers.ProviderHandler{Queries: queries, Discord: discord}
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
	mux.HandleFunc("GET /api/slack/install", auth.RequireUser(slack.Install))
	mux.HandleFunc("GET /api/slack/callback", auth.RequireUser(slack.Callback))
	mux.HandleFunc("GET /api/slack/channels", auth.RequireUser(slack.ListChannels))
	mux.HandleFunc("GET /api/slack/workspaces", auth.RequireUser(slack.ListWorkspaces))
	mux.HandleFunc("DELETE /api/slack/workspaces/{workspace_id}", auth.RequireUser(slack.Uninstall))

	// Auth routes
	mux.HandleFunc("GET /auth/verify", verifyHandler)
	mux.HandleFunc("/auth/{provider}/callback", callbackHandler(pool, discord))
	mux.HandleFunc("/auth/{provider}/logout", logoutHandler)
	mux.HandleFunc("/auth/{provider}", beginAuthHandler)

	srv := &http.Server{
		Addr:         ":" + port,
		Handler:      mux,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	// Start server in a goroutine so we can listen for shutdown signals.
	go func() {
		log.Printf("Server starting on port %s", port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("Server error: %v", err)
		}
	}()

	// Wait for interrupt signal, then drain in-flight requests.
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	<-sigChan

	log.Println("Shutting down gracefully...")

	// Stop the rate-limiter sweep goroutine.
	sweepCancel()

	// Stop all per-monitor stale timers before draining HTTP requests
	// and closing the pool.
	timerMgr.StopAll()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := metricsSrv.Shutdown(shutdownCtx); err != nil {
		log.Printf("Metrics server shutdown error: %v", err)
	}
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("Shutdown error: %v", err)
	}
	shutdownCancel()
	log.Println("Server stopped")
}

func indexHandler(w http.ResponseWriter, r *http.Request) {
	http.ServeFile(w, r, "static/index.html")
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]string{
		"status": "ok",
	}); err != nil {
		log.Printf("healthHandler: failed to write response: %v", err)
	}
}

// readinessHandler verifies the app can serve traffic by pinging the database.
// Used by smoke tests to gate on actual readiness (DB connected, migrations
// applied) rather than just process liveness.
func readinessHandler(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()

		w.Header().Set("Content-Type", "application/json")
		if err := pool.Ping(ctx); err != nil {
			log.Printf("readiness check failed: %v", err)
			w.WriteHeader(http.StatusServiceUnavailable)
			if encErr := json.NewEncoder(w).Encode(map[string]string{
				"status": "unavailable",
			}); encErr != nil {
				log.Printf("readinessHandler: failed to write response: %v", encErr)
			}
			return
		}
		if err := json.NewEncoder(w).Encode(map[string]string{
			"status": "ok",
		}); err != nil {
			log.Printf("readinessHandler: failed to write response: %v", err)
		}
	}
}

// withProvider returns a shallow clone of the request with the provider query
// param set. Gothic reads the provider name from r.URL.Query().Get("provider").
func withProvider(r *http.Request, provider string) *http.Request {
	r2 := r.Clone(r.Context())
	q := r2.URL.Query()
	q.Set("provider", provider)
	r2.URL.RawQuery = q.Encode()
	return r2
}

func logoutHandler(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	if err := gothic.Logout(w, withProvider(r, provider)); err != nil {
		http.Error(w, "logout failed", http.StatusInternalServerError)
		return
	}

	// Clear app session
	if session, err := gothic.Store.Get(r, "watchemgo_user"); err == nil {
		session.Options.MaxAge = -1
		if err := session.Save(r, w); err != nil {
			http.Error(w, "failed to clear session", http.StatusInternalServerError)
			return
		}
	}

	http.Redirect(w, r, "/", http.StatusTemporaryRedirect)
}

func verifyHandler(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if token == "" {
		http.Error(w, "missing token", http.StatusBadRequest)
		return
	}

	plaintext, err := encrypt.Decrypt(token, 30*time.Second)
	if err != nil {
		http.Error(w, "invalid or expired token", http.StatusUnauthorized)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if _, err := w.Write(plaintext); err != nil {
		log.Printf("verifyHandler: failed to write response: %v", err)
	}
}

// pgUserStore implements auth.UserStore by wrapping a *pgxpool.Pool.
type pgUserStore struct {
	pool *pgxpool.Pool
}

func (s *pgUserStore) FindUserByProvider(ctx context.Context, arg sqlc.FindUserByProviderParams) (sqlc.User, error) {
	return sqlc.New(s.pool).FindUserByProvider(ctx, arg)
}

func (s *pgUserStore) CreateUserTx(ctx context.Context, params sqlc.CreateUserParams, provider, providerID string) (sqlc.User, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return sqlc.User{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := sqlc.New(tx)
	user, err := q.CreateUser(ctx, params)
	if err != nil {
		return sqlc.User{}, err
	}

	if err := q.LinkProvider(ctx, sqlc.LinkProviderParams{
		UserID:     user.ID,
		Provider:   provider,
		ProviderID: providerID,
	}); err != nil {
		return sqlc.User{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return sqlc.User{}, err
	}

	return user, nil
}

func (s *pgUserStore) CleanupOrphan(ctx context.Context, id uuid.UUID) {
	if err := sqlc.New(s.pool).DeleteUser(ctx, id); err != nil {
		log.Printf("failed to clean up orphaned user %s: %v", id, err)
	}
}

// sessionUser reads the watchemgo_user session and returns the SessionUser if
// present and valid. Returns zero value and false otherwise.
func sessionUser(r *http.Request) (auth.SessionUser, bool) {
	return auth.ParseSession(r)
}

func callbackHandler(pool *pgxpool.Pool, discord *handlers.DiscordHandler) http.HandlerFunc {
	store := &pgUserStore{pool: pool}
	return func(w http.ResponseWriter, r *http.Request) {
		provider := r.PathValue("provider")

		gothUser, err := gothic.CompleteUserAuth(w, withProvider(r, provider))
		if err != nil {
			log.Printf("oauth callback error: %v", err)
			http.Error(w, "authentication failed", http.StatusInternalServerError)
			return
		}

		// Check for an existing session — if the user is already logged in,
		// this is an account-linking flow rather than a login/signup.
		if sess, ok := sessionUser(r); ok {
			handleLinkProvider(w, r, pool, discord, sess, gothUser)
			return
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

		// Store Discord OAuth tokens (encrypted) for the channel picker.
		if gothUser.Provider == "discord" && gothUser.AccessToken != "" && discord != nil {
			if err := discord.StoreTokens(r.Context(), dbUser.ID, gothUser.AccessToken, gothUser.RefreshToken); err != nil {
				log.Printf("failed to store discord tokens for user %s: %v", dbUser.ID, err)
				// Non-fatal: user can still log in, channel picker will prompt re-auth.
			}
		}

		// Use DB values for name/email (user may have edited them in settings).
		// Fall back to OAuth values for new accounts where DB fields match OAuth.
		userData, err := auth.SaveSession(r, w, auth.SessionUser{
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

		token, err := encrypt.Encrypt(userData)
		if err != nil {
			http.Error(w, "encryption error", http.StatusInternalServerError)
			return
		}

		http.Redirect(w, r, "/?token="+url.QueryEscape(token), http.StatusTemporaryRedirect)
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
			http.Redirect(w, r, "/?linked="+gothUser.Provider, http.StatusTemporaryRedirect)
			return
		}
		// Linked to a different user — conflict.
		http.Redirect(w, r, "/?link_error=provider_taken", http.StatusTemporaryRedirect)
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

	// Store Discord OAuth tokens (encrypted) for the channel picker.
	if gothUser.Provider == "discord" && gothUser.AccessToken != "" && discord != nil {
		if err := discord.StoreTokens(ctx, userID, gothUser.AccessToken, gothUser.RefreshToken); err != nil {
			log.Printf("failed to store discord tokens for user %s: %v", userID, err)
		}
	}

	http.Redirect(w, r, "/?linked="+gothUser.Provider, http.StatusTemporaryRedirect)
}

func beginAuthHandler(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	// Clear any cached OAuth session for this provider so gothic always
	// starts a fresh redirect. Without this, gothic reuses stale OAuth
	// data after unlink→re-link flows.
	_ = gothic.Logout(w, withProvider(r, provider))
	gothic.BeginAuthHandler(w, withProvider(r, provider))
}

func meHandler(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "not authenticated", http.StatusUnauthorized)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(user); err != nil {
		log.Printf("meHandler: failed to write response: %v", err)
	}
}

func configHandler(w http.ResponseWriter, _ *http.Request) {
	cfg := map[string]string{}
	if id := os.Getenv("DISCORD_CLIENT_ID"); id != "" {
		cfg["discord_client_id"] = id
	}
	if id := os.Getenv("SLACK_CLIENT_ID"); id != "" {
		cfg["slack_client_id"] = id
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(cfg); err != nil {
		log.Printf("configHandler: failed to write response: %v", err)
	}
}
