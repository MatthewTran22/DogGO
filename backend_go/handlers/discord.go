package handlers

import (
	"context"
	"errors"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/sync/singleflight"

	"watchemgo/db/sqlc"
	"watchemgo/encrypt"
	"watchemgo/notify"
)

// errNoDiscordTokens is returned by loadTokens when the user has no Discord
// tokens stored (expected case — user hasn't authenticated with Discord).
var errNoDiscordTokens = errors.New("no discord tokens stored")

// DiscordQuerier defines the database methods used by DiscordHandler.
type DiscordQuerier interface {
	GetDiscordTokens(ctx context.Context, userID uuid.UUID) (sqlc.GetDiscordTokensRow, error)
	UpdateProviderTokens(ctx context.Context, arg sqlc.UpdateProviderTokensParams) error
}

// userGuildCacheEntry holds a cached user guild list with an expiry time.
type userGuildCacheEntry struct {
	guilds []notify.Guild
	expiry time.Time
}

// DiscordHandler serves the Discord guild/channel list for the frontend
// channel picker dropdown. Only guilds where both the bot AND the
// authenticated user are members are returned.
type DiscordHandler struct {
	Client       *notify.DiscordClient
	Queries      DiscordQuerier
	ClientID     string // Discord OAuth client ID (for token refresh)
	ClientSecret string // Discord OAuth client secret (for token refresh)

	// UserGuildTTL controls how long user guild lists are cached per user.
	// Defaults to 30s if zero.
	UserGuildTTL time.Duration

	userGuildMu    sync.RWMutex
	userGuildCache map[uuid.UUID]userGuildCacheEntry

	refreshGroup   singleflight.Group // coalesces concurrent token refreshes per user
	refreshBackoff sync.Map           // map[uuid.UUID]time.Time — per-user backoff after refresh failure
}

func (h *DiscordHandler) userGuildTTL() time.Duration {
	if h.UserGuildTTL > 0 {
		return h.UserGuildTTL
	}
	return 30 * time.Second
}

// getCachedUserGuilds returns the cached guild list for the given user, if
// present and not expired.
func (h *DiscordHandler) getCachedUserGuilds(uid uuid.UUID) ([]notify.Guild, bool) {
	h.userGuildMu.RLock()
	defer h.userGuildMu.RUnlock()
	entry, ok := h.userGuildCache[uid]
	if !ok || time.Now().After(entry.expiry) {
		return nil, false
	}
	return entry.guilds, true
}

// cacheUserGuilds stores a user's guild list in the per-user cache and
// sweeps expired entries to prevent unbounded growth.
func (h *DiscordHandler) cacheUserGuilds(uid uuid.UUID, guilds []notify.Guild) {
	h.userGuildMu.Lock()
	defer h.userGuildMu.Unlock()
	if h.userGuildCache == nil {
		h.userGuildCache = make(map[uuid.UUID]userGuildCacheEntry)
	}
	now := time.Now()
	// Sweep expired entries to prevent unbounded cache growth.
	for id, entry := range h.userGuildCache {
		if now.After(entry.expiry) {
			delete(h.userGuildCache, id)
		}
	}
	h.userGuildCache[uid] = userGuildCacheEntry{
		guilds: guilds,
		expiry: now.Add(h.userGuildTTL()),
	}
}

// InvalidateUserCache removes the cached guild list for a user.
// Called when a user unlinks their Discord provider.
func (h *DiscordHandler) InvalidateUserCache(uid uuid.UUID) {
	h.userGuildMu.Lock()
	defer h.userGuildMu.Unlock()
	delete(h.userGuildCache, uid)
}

// ListChannels returns guilds (with text channels) where both the bot and
// the current user are members. If the user's Discord token is expired,
// it attempts a refresh. If refresh also fails, returns 403 so the
// frontend can prompt re-authentication.
func (h *DiscordHandler) ListChannels(w http.ResponseWriter, r *http.Request) {
	if h.Client == nil {
		WriteJSON(w, http.StatusOK, []notify.GuildChannels{})
		return
	}

	uid, ok := userID(w, r)
	if !ok {
		return
	}

	// Check per-user guild cache to avoid hitting Discord on every request.
	userGuilds, cached := h.getCachedUserGuilds(uid)
	if !cached {
		// Fetch user's encrypted Discord tokens from DB.
		accessToken, refreshToken, err := h.loadTokens(r.Context(), uid)
		if errors.Is(err, errNoDiscordTokens) {
			writeReauthRequired(w)
			return
		}
		if err != nil {
			log.Printf("discord: unexpected error loading tokens for user %s: %v", uid, err)
			http.Error(w, "failed to load Discord tokens", http.StatusInternalServerError)
			return
		}

		// Fetch user's guilds using their OAuth token.
		userGuilds, err = h.Client.ListUserGuilds(r.Context(), accessToken)
		if errors.Is(err, notify.ErrDiscordUnauthorized) {
			// Check backoff — skip refresh if we recently failed.
			if deadline, ok := h.refreshBackoff.Load(uid); ok {
				if time.Now().Before(deadline.(time.Time)) {
					writeReauthRequired(w)
					return
				}
				h.refreshBackoff.Delete(uid)
			}

			// Token expired — refresh via singleflight so concurrent requests
			// for the same user coalesce into a single Discord token exchange.
			// Without this, the second request would fail because Discord
			// invalidates the old refresh token on first use.
			v, sfErr, _ := h.refreshGroup.Do(uid.String(), func() (any, error) {
				return h.refreshAndRetry(r, uid, refreshToken)
			})
			if sfErr != nil {
				h.refreshBackoff.Store(uid, time.Now().Add(30*time.Second))
				log.Printf("discord: token refresh failed for user %s: %v", uid, sfErr)
				writeReauthRequired(w)
				return
			}
			h.refreshBackoff.Delete(uid)
			userGuilds = v.([]notify.Guild) //nolint:errcheck // singleflight returns our type
		} else if err != nil {
			log.Printf("discord: failed to list user guilds: %v", err)
			http.Error(w, "failed to fetch Discord guilds", http.StatusInternalServerError)
			return
		}

		h.cacheUserGuilds(uid, userGuilds)
	}

	// No point fetching bot channels if user isn't in any guilds.
	if len(userGuilds) == 0 {
		WriteJSON(w, http.StatusOK, []notify.GuildChannels{})
		return
	}

	// Fetch bot's guilds with channels (cached).
	botGuildChannels, err := h.Client.ListGuildChannels(r.Context())
	if err != nil {
		log.Printf("discord: failed to list bot guild channels: %v", err)
		http.Error(w, "failed to fetch Discord channels", http.StatusInternalServerError)
		return
	}

	// Intersect: only return guilds where both bot and user are members.
	filtered := intersectGuilds(botGuildChannels, userGuilds)

	WriteJSON(w, http.StatusOK, filtered)
}

// loadTokens fetches and decrypts the user's Discord tokens from the DB.
// Returns errNoDiscordTokens if the user has no Discord tokens stored
// (expected case). Returns other errors for unexpected failures (DB errors,
// decryption failures).
func (h *DiscordHandler) loadTokens(ctx context.Context, uid uuid.UUID) (accessToken, refreshToken string, err error) {
	if h.Queries == nil {
		return "", "", errNoDiscordTokens
	}

	tokens, err := h.Queries.GetDiscordTokens(ctx, uid)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", errNoDiscordTokens
	}
	if err != nil {
		return "", "", err
	}
	if !tokens.AccessToken.Valid {
		return "", "", errNoDiscordTokens
	}

	accessBytes, err := encrypt.DecryptNoTTL(tokens.AccessToken.String)
	if err != nil {
		return "", "", err
	}

	var refreshStr string
	if tokens.RefreshToken.Valid {
		refreshBytes, err := encrypt.DecryptNoTTL(tokens.RefreshToken.String)
		if err != nil {
			return "", "", err
		}
		refreshStr = string(refreshBytes)
	}

	return string(accessBytes), refreshStr, nil
}

// refreshAndRetry exchanges the refresh token for new tokens, persists them,
// and retries the user guilds fetch.
func (h *DiscordHandler) refreshAndRetry(r *http.Request, uid uuid.UUID, refreshToken string) ([]notify.Guild, error) {
	if refreshToken == "" {
		return nil, errors.New("no refresh token available")
	}

	newTokens, err := h.Client.RefreshToken(r.Context(), refreshToken, h.ClientID, h.ClientSecret)
	if err != nil {
		return nil, err
	}

	// Persist the new tokens (encrypted).
	if err := h.StoreTokens(r.Context(), uid, newTokens.AccessToken, newTokens.RefreshToken); err != nil {
		log.Printf("discord: failed to persist refreshed tokens for user %s: %v", uid, err)
		// Continue — we still have valid tokens in memory for this request.
	}

	return h.Client.ListUserGuilds(r.Context(), newTokens.AccessToken)
}

// StoreTokens encrypts and persists Discord tokens to the DB. Used by both
// the OAuth callback (initial token storage) and the refresh flow.
func (h *DiscordHandler) StoreTokens(ctx context.Context, uid uuid.UUID, accessToken, refreshToken string) error {
	if h.Queries == nil {
		return errors.New("no queries configured")
	}

	encAccess, err := encrypt.Encrypt([]byte(accessToken))
	if err != nil {
		return err
	}
	encRefresh, err := encrypt.Encrypt([]byte(refreshToken))
	if err != nil {
		return err
	}

	return h.Queries.UpdateProviderTokens(ctx, sqlc.UpdateProviderTokensParams{
		UserID:       uid,
		Provider:     "discord",
		AccessToken:  pgtype.Text{String: encAccess, Valid: true},
		RefreshToken: pgtype.Text{String: encRefresh, Valid: true},
	})
}

// intersectGuilds returns only the bot guild/channel entries where the user
// is also a member.
func intersectGuilds(botGuildChannels []notify.GuildChannels, userGuilds []notify.Guild) []notify.GuildChannels {
	userGuildIDs := make(map[string]struct{}, len(userGuilds))
	for _, g := range userGuilds {
		userGuildIDs[g.ID] = struct{}{}
	}

	var filtered []notify.GuildChannels
	for _, gc := range botGuildChannels {
		if _, ok := userGuildIDs[gc.Guild.ID]; ok {
			filtered = append(filtered, gc)
		}
	}
	if filtered == nil {
		filtered = []notify.GuildChannels{}
	}
	return filtered
}

// writeReauthRequired sends a 403 response indicating the frontend should
// prompt the user to re-authenticate with Discord.
func writeReauthRequired(w http.ResponseWriter) {
	WriteJSON(w, http.StatusForbidden, map[string]string{
		"error": "discord_reauth_required",
	})
}
