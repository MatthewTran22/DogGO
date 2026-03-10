package handlers

import (
	"encoding/json"
	"log"
	"net/http"

	"watchemgo/notify"
)

// DiscordHandler serves the Discord guild/channel list for the frontend
// channel picker dropdown.
type DiscordHandler struct {
	Client *notify.DiscordClient
}

// ListChannels returns all guilds the bot is in with their text channels.
// The result is cached inside DiscordClient with a 60s TTL.
func (h *DiscordHandler) ListChannels(w http.ResponseWriter, r *http.Request) {
	if h.Client == nil {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[]"))
		return
	}

	result, err := h.Client.ListGuildChannels(r.Context())
	if err != nil {
		log.Printf("discord: failed to list channels: %v", err)
		http.Error(w, "failed to fetch Discord channels", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(result); err != nil {
		log.Printf("discord: failed to encode response: %v", err)
	}
}
