package main

import (
	"log"
	"net/http"
	"strings"

	"watchemgo/auth"
	"watchemgo/mockmode"
)

func registerMockRoutes(mux *http.ServeMux, store auth.UserStore) {
	if mockmode.Enabled() {
		mux.HandleFunc("POST /api/mock/login", mockLoginHandler(store))
		log.Println("MOCK MODE: local demo login enabled; external authentication is disabled")
	}
}

// Uses the same account upsert and signed session as OAuth. The route is only
// registered when the mock build and MOCK_MODE flag are both enabled.
func mockLoginHandler(store auth.UserStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, err := auth.UpsertUser(r.Context(), store, auth.OAuthIdentity{
			Provider: "google", ProviderID: "doggo-local-demo",
			Email: "demo@example.test", Name: "Local demo",
		})
		if err != nil {
			log.Printf("mock login: %v", err)
			http.Error(w, "could not create demo session", http.StatusInternalServerError)
			return
		}
		_, err = auth.SaveSession(r, w, auth.SessionUser{
			UserID: user.ID.String(), Email: user.Email, Name: user.Name.String,
			AvatarURL: user.AvatarUrl.String, Provider: "google",
		})
		if err != nil {
			log.Printf("mock session: %v", err)
			http.Error(w, "could not save demo session", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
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
