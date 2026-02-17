package main

import (
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"os"
	"time"

	_ "github.com/joho/godotenv/autoload"
	"github.com/markbates/goth/gothic"

	"watchemgo/auth"
	"watchemgo/encrypt"
)

func main() {
	auth.InitAuth()

	if err := encrypt.Init(); err != nil {
		log.Fatalf("Failed to initialize encryption: %v", err)
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	mux := http.NewServeMux()

	// Static files
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.Dir("static"))))
	mux.HandleFunc("GET /{$}", indexHandler)
	mux.HandleFunc("GET /health", healthHandler)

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
