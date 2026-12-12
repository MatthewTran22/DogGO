package db

import (
	"context"
	"errors"
	"net"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// IsUnavailable reports whether err means "the database could not be used
// right now" (unreachable, restarting, overloaded, or slower than a time
// limit) rather than a bug or a configuration mistake. Callers retry these:
// handlers answer 503, startup keeps waiting.
func IsUnavailable(err error) bool {
	if err == nil {
		return false
	}
	// A time limit, or the pool waiting for a connection that never came.
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	// Never sent to the server (e.g. connection refused): pgconn marks these.
	if pgconn.SafeToRetry(err) || pgconn.Timeout(err) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case strings.HasPrefix(pgErr.Code, "08"): // connection exception class
			return true
		case pgErr.Code == "57P01", // admin_shutdown
			pgErr.Code == "57P02", // crash_shutdown
			pgErr.Code == "57P03", // cannot_connect_now (starting up)
			pgErr.Code == "53300": // too_many_connections
			return true
		}
		// Any other server error (bad password, missing database, SQL error)
		// will not fix itself by waiting.
		return false
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}
