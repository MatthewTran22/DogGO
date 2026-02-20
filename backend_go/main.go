package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"os"
	"time"

	_ "github.com/joho/godotenv/autoload"
	"github.com/markbates/goth/gothic"

	"watchemgo/auth"
	"watchemgo/db"
	"watchemgo/db/sqlc"
	"watchemgo/encrypt"
)

func main() {
	auth.InitAuth()

	if err := encrypt.Init(); err != nil {
		log.Fatalf("Failed to initialize encryption: %v", err)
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
	_ = queries // will be passed to handlers when wired up

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	mux := http.NewServeMux()

	// Static files
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.Dir("static"))))
	mux.HandleFunc("GET /{$}", indexHandler)
	mux.HandleFunc("GET /health", healthHandler)

	// API routes
	mux.HandleFunc("GET /api/me", meHandler)

	// Auth routes
	mux.HandleFunc("GET /auth/verify", verifyHandler)
	mux.HandleFunc("/auth/{provider}/callback", callbackHandler)
	mux.HandleFunc("/auth/{provider}/logout", logoutHandler)
	mux.HandleFunc("/auth/{provider}", beginAuthHandler)

	log.Printf("Server starting on port %s", port)
	srv := &http.Server{
		Addr:         ":" + port,
		Handler:      mux,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}
	log.Fatal(srv.ListenAndServe())
}

func indexHandler(w http.ResponseWriter, r *http.Request) {
	http.ServeFile(w, r, "static/index.html")
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"status": "ok",
	})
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
	gothic.Logout(w, withProvider(r, provider))

	// Clear app session
	if session, err := gothic.Store.Get(r, "watchemgo_user"); err == nil {
		session.Options.MaxAge = -1
		session.Save(r, w)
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
	w.Write(plaintext)
}

func callbackHandler(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")

	user, err := gothic.CompleteUserAuth(w, withProvider(r, provider))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	userData, err := json.Marshal(map[string]string{
		"user_id":    user.UserID,
		"email":      user.Email,
		"name":       user.Name,
		"avatar_url": user.AvatarURL,
		"provider":   user.Provider,
	})
	if err != nil {
		http.Error(w, "failed to encode user data", http.StatusInternalServerError)
		return
	}

	// Store user data in a separate session so /api/me can retrieve it.
	// We use a different session name ("watchemgo_user") to avoid conflicts
	// with gothic's internal _gothic_session — gothic uses Store.New() which
	// creates fresh session objects, so multiple Save() calls on the same
	// session name clobber each other.
	appSession, _ := gothic.Store.New(r, "watchemgo_user")
	appSession.Values["user_data"] = string(userData)
	if err := appSession.Save(r, w); err != nil {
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

func beginAuthHandler(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	gothic.BeginAuthHandler(w, withProvider(r, provider))
}

func meHandler(w http.ResponseWriter, r *http.Request) {
	session, err := gothic.Store.Get(r, "watchemgo_user")
	if err != nil || session.IsNew {
		http.Error(w, "not authenticated", http.StatusUnauthorized)
		return
	}

	userData, ok := session.Values["user_data"].(string)
	if !ok || userData == "" {
		http.Error(w, "not authenticated", http.StatusUnauthorized)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(userData))
}
