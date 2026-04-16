package auth

import (
	"log"
	"net/http"
	"os"

	"github.com/gorilla/sessions"
	"github.com/markbates/goth"
	"github.com/markbates/goth/gothic"
	"github.com/markbates/goth/providers/discord"
	"github.com/markbates/goth/providers/github"
	"github.com/markbates/goth/providers/google"
)

func InitAuth() {
	key := os.Getenv("SESSION_SECRET")
	if key == "" {
		log.Fatal("SESSION_SECRET environment variable is required")
	}

	store := sessions.NewCookieStore([]byte(key))
	store.MaxAge(86400 * 7)
	store.Options.Path = "/"
	store.Options.HttpOnly = true
	store.Options.Secure = true
	store.Options.SameSite = http.SameSiteLaxMode

	gothic.Store = store

	if os.Getenv("GOOGLE_CLIENT_ID") == "" || os.Getenv("GOOGLE_CLIENT_SECRET") == "" {
		log.Println("WARNING: Google OAuth credentials not configured")
	}
	if os.Getenv("GH_CLIENT_ID") == "" || os.Getenv("GH_CLIENT_SECRET") == "" {
		log.Println("WARNING: GitHub OAuth credentials not configured")
	}
	if os.Getenv("DISCORD_CLIENT_ID") == "" || os.Getenv("DISCORD_CLIENT_SECRET") == "" {
		log.Println("WARNING: Discord OAuth credentials not configured")
	}

	goth.UseProviders(
		google.New(
			os.Getenv("GOOGLE_CLIENT_ID"),
			os.Getenv("GOOGLE_CLIENT_SECRET"),
			os.Getenv("GOOGLE_CALLBACK_URL"),
			"email", "profile",
		),
		github.New(
			os.Getenv("GH_CLIENT_ID"),
			os.Getenv("GH_CLIENT_SECRET"),
			os.Getenv("GH_CALLBACK_URL"),
			"user:email",
		),
		discord.New(
			os.Getenv("DISCORD_CLIENT_ID"),
			os.Getenv("DISCORD_CLIENT_SECRET"),
			os.Getenv("DISCORD_CALLBACK_URL"),
			discord.ScopeIdentify, discord.ScopeEmail, discord.ScopeGuilds,
		),
	)
}
