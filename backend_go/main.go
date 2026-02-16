package main

import (
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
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

	// Static files
	http.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.Dir("static"))))
	http.HandleFunc("/", indexHandler)
	http.HandleFunc("/health", healthHandler)

	// Auth routes
	http.HandleFunc("/auth/", authRouter)

	log.Printf("Server starting on port %s", port)
	log.Fatal(http.ListenAndServe(":"+port, nil))
}

func indexHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, "static/index.html")
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"status": "ok",
	})
}

func authRouter(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/auth/")
	parts := strings.Split(path, "/")

	// /auth/logout/{provider}
	if len(parts) == 2 && parts[0] == "logout" {
		provider := parts[1]
		q := r.URL.Query()
		q.Set("provider", provider)
		r.URL.RawQuery = q.Encode()

		gothic.Logout(w, r)
		http.Redirect(w, r, "/", http.StatusTemporaryRedirect)
		return
	}

	// /auth/verify?token=... — decrypt token and return user JSON
	if len(parts) == 1 && parts[0] == "verify" {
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
		return
	}

	// /auth/{provider}/callback
	if len(parts) == 2 && parts[1] == "callback" {
		provider := parts[0]
		q := r.URL.Query()
		q.Set("provider", provider)
		r.URL.RawQuery = q.Encode()

		user, err := gothic.CompleteUserAuth(w, r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		userData, _ := json.Marshal(map[string]string{
			"user_id":    user.UserID,
			"email":      user.Email,
			"name":       user.Name,
			"avatar_url": user.AvatarURL,
			"provider":   user.Provider,
		})

		// Encrypt user data so it is not visible in the browser URL
		token, err := encrypt.Encrypt(userData)
		if err != nil {
			http.Error(w, "encryption error", http.StatusInternalServerError)
			return
		}

		http.Redirect(w, r, "/?token="+url.QueryEscape(token), http.StatusTemporaryRedirect)
		return
	}

	// /auth/{provider} — begin OAuth flow
	if len(parts) == 1 {
		provider := parts[0]
		q := r.URL.Query()
		q.Set("provider", provider)
		r.URL.RawQuery = q.Encode()

		gothic.BeginAuthHandler(w, r)
		return
	}

	http.NotFound(w, r)
}
