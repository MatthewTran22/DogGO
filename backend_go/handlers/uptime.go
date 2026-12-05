package handlers

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"
	// Embeds the IANA time zone database (~450 KB). The production image has
	// no /usr/share/zoneinfo, so without this time.LoadLocation rejects every
	// zone except UTC.
	_ "time/tzdata"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"watchemgo/db/sqlc"
)

// uptimeDays is how many days the monitor page's uptime strip covers.
const uptimeDays = 30

// maxTimeZoneLen bounds the tz query parameter; IANA names are far shorter.
const maxTimeZoneLen = 64

// MonitorUptimeQuerier defines the database methods used by UptimeHandler.
// *sqlc.Queries satisfies this interface.
type MonitorUptimeQuerier interface {
	GetMonitorPage(ctx context.Context, arg sqlc.GetMonitorPageParams) (sqlc.GetMonitorPageRow, error)
	GetMonitorUptimeDays(ctx context.Context, arg sqlc.GetMonitorUptimeDaysParams) ([]sqlc.GetMonitorUptimeDaysRow, error)
}

// UptimeHandler serves the per-day uptime behind the monitor page's strip.
type UptimeHandler struct {
	Queries MonitorUptimeQuerier
}

type uptimeDay struct {
	Date             string `json:"date"`
	MonitoredSeconds int64  `json:"monitored_seconds"`
	DownSeconds      int64  `json:"down_seconds"`
}

type uptimeResponse struct {
	TimeZone string      `json:"time_zone"`
	Days     []uptimeDay `json:"days"`
	// Share of monitored time not spent down, 0–100. Null when nothing was
	// monitored in the period (no data is not the same as 100%).
	UptimePercent *float64 `json:"uptime_percent"`
}

// Show handles GET /api/monitors/{id}/uptime?tz=Area/City.
// Same access rule as the page and events: owners always, others only while
// the monitor is public; private and missing monitors share a generic 404.
// tz defaults to UTC and must be an IANA time zone name.
func (h *UptimeHandler) Show(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")

	mid, ok := publicMonitorID(w, r)
	if !ok {
		return
	}
	tz, ok := uptimeTimeZone(w, r)
	if !ok {
		return
	}
	viewerID := optionalUserID(r)

	if _, err := h.Queries.GetMonitorPage(r.Context(), sqlc.GetMonitorPageParams{ViewerUserID: viewerID, ID: mid}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.Error(w, monitorNotFoundMessage, http.StatusNotFound)
			return
		}
		log.Printf("authorize monitor uptime: %v", err)
		http.Error(w, "failed to load uptime", http.StatusInternalServerError)
		return
	}

	rows, err := h.Queries.GetMonitorUptimeDays(r.Context(), sqlc.GetMonitorUptimeDaysParams{
		ID: mid, ViewerUserID: viewerID, Tz: tz, Days: uptimeDays,
	})
	if err != nil {
		// Go and PostgreSQL ship separate time zone databases; a name only Go
		// knows is still the caller's bad input, not a server error.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "22023" {
			http.Error(w, "unknown time zone", http.StatusBadRequest)
			return
		}
		log.Printf("monitor uptime: %v", err)
		http.Error(w, "failed to load uptime", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, buildUptimeResponse(tz, rows))
}

func uptimeTimeZone(w http.ResponseWriter, r *http.Request) (string, bool) {
	tz := r.URL.Query().Get("tz")
	if tz == "" {
		return "UTC", true
	}
	// "Local" means the server's zone to Go and nothing to PostgreSQL.
	if len(tz) > maxTimeZoneLen || tz == "Local" {
		http.Error(w, "unknown time zone", http.StatusBadRequest)
		return "", false
	}
	if _, err := time.LoadLocation(tz); err != nil {
		http.Error(w, "unknown time zone", http.StatusBadRequest)
		return "", false
	}
	return tz, true
}

func buildUptimeResponse(tz string, rows []sqlc.GetMonitorUptimeDaysRow) uptimeResponse {
	resp := uptimeResponse{TimeZone: tz, Days: make([]uptimeDay, 0, len(rows))}
	var monitored, down int64
	for _, row := range rows {
		resp.Days = append(resp.Days, uptimeDay{
			Date:             row.Day.Time.Format(time.DateOnly),
			MonitoredSeconds: row.MonitoredSeconds,
			DownSeconds:      row.DownSeconds,
		})
		monitored += row.MonitoredSeconds
		down += row.DownSeconds
	}
	if monitored > 0 {
		pct := 100 * float64(monitored-down) / float64(monitored)
		resp.UptimePercent = &pct
	}
	return resp
}
