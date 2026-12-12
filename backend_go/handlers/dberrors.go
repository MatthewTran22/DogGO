package handlers

import "net/http"

// dbUnavailableRetryAfter is the Retry-After (seconds) sent with a 503 when
// the database is unreachable or too slow. Short: most outages we expect are
// restarts and blips, and the documented client policy retries 1 → 2 → 4 s.
const dbUnavailableRetryAfter = "5"

// writeDBUnavailable sends 503 with Retry-After so clients back off and retry.
func writeDBUnavailable(w http.ResponseWriter) {
	w.Header().Set("Retry-After", dbUnavailableRetryAfter)
	http.Error(w, "service temporarily unavailable, retry shortly", http.StatusServiceUnavailable)
}
