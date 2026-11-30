// Package recovery tracks DogGO's own coverage separately from client pings.
package recovery

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const CheckpointInterval = 5 * time.Second
const ownerLock = 87023145

// Manager competes for leadership and owns a dedicated connection while leader.
// Call methods serially; the API lifecycle owns this manager.
type Manager struct {
	pool   *pgxpool.Pool
	conn   *pgxpool.Conn
	closed bool
}

// Start attempts leadership. A follower may serve through the shared readiness
// gate while another API owns recovery; it retries election on each checkpoint.
func Start(ctx context.Context, pool *pgxpool.Pool) (*Manager, error) {
	m := &Manager{pool: pool}
	if err := m.acquire(ctx); err != nil {
		m.Close()
		return nil, err
	}
	return m, nil
}

func (m *Manager) acquire(ctx context.Context) error {
	conn, err := m.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	var owned bool
	err = conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", int64(ownerLock)).Scan(&owned)
	if err != nil {
		// Acquisition may have succeeded server-side even if its reply was lost.
		// Never return a potentially locked session to the pool.
		m.conn = conn
		m.release()
		return err
	}
	if !owned {
		conn.Release()
		return nil
	}
	m.conn = conn
	if err := m.checkpoint(ctx, true); err != nil {
		m.release()
		return err
	}
	log.Printf("Recovery leadership acquired")
	return nil
}

// Checkpoint renews leadership or attempts takeover. After any renewal error,
// discard the session so the next tick can reconnect and compete again.
func (m *Manager) Checkpoint(ctx context.Context) error {
	if m.closed {
		return errors.New("recovery manager is closed")
	}
	if m.conn == nil {
		return m.acquire(ctx)
	}
	if err := m.checkpoint(ctx, false); err != nil {
		m.release()
		log.Printf("Recovery leadership released after checkpoint failure")
		return err
	}
	return nil
}

func (m *Manager) checkpoint(ctx context.Context, startup bool) error {
	tx, err := m.conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if !startup {
		// Healthy renewal can coexist with the gate's FOR KEY SHARE lock.
		// Acquire first, then check freshness in a separate statement: a lock
		// wait may outlive the lease even when the row itself has not changed.
		if _, err := tx.Exec(ctx, "SELECT singleton FROM monitoring_runtime WHERE singleton FOR NO KEY UPDATE"); err != nil {
			return err
		}
		renewed, err := tx.Exec(ctx, `UPDATE monitoring_runtime SET last_seen_at=clock_timestamp()
            WHERE singleton AND owner_pid=pg_backend_pid() AND ready
            AND database_started_at=pg_postmaster_start_time()
            AND last_seen_at > clock_timestamp() - interval '15 seconds'`)
		if err != nil {
			return err
		}
		if renewed.RowsAffected() == 1 {
			return tx.Commit(ctx)
		}
	}
	// Startup and invalid/expired leases still exclude all gate readers before
	// locking monitor evidence. Recheck state under that exclusive barrier.
	var last pgtype.Timestamptz
	var current bool
	err = tx.QueryRow(ctx, `SELECT last_seen_at, ready AND owner_pid = pg_backend_pid()
        AND database_started_at = pg_postmaster_start_time()
        AND last_seen_at > clock_timestamp() - interval '15 seconds'
        FROM monitoring_runtime WHERE singleton FOR UPDATE`).Scan(&last, &current)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if last.Valid && (startup || !current) {
		// Freeze all monitor evidence before choosing the gap end. Heartbeats take no
		// global gate, only their own monitor row, so every row is locked here, not
		// just active ones: a pending or down monitor cannot flip to active mid-
		// reconciliation, and no accepted ping can be clobbered. Rare (startup and
		// takeover only), so the cost of locking every row is paid off the hot path.
		if _, err := tx.Exec(ctx, `SELECT id FROM monitors ORDER BY id FOR UPDATE`); err != nil {
			return err
		}
		var end time.Time
		if err := tx.QueryRow(ctx, "SELECT GREATEST(clock_timestamp(), $1::timestamptz)", last.Time).Scan(&end); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO monitoring_gaps(started_at, ended_at) VALUES ($1,$2)", last.Time, end); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `WITH affected AS (
            UPDATE monitors SET monitoring_gap_started_at = COALESCE(monitoring_gap_started_at, $1),
                monitoring_gap_ended_at = $2
            WHERE status = 'active' AND (trigger_at >= $1 OR monitoring_gap_started_at IS NOT NULL)
            RETURNING id
        ), events AS (
            INSERT INTO monitor_events(monitor_id,event_type,occurred_at)
            SELECT id,'monitoring_gap',$2 FROM affected
        ) INSERT INTO alert_queue(monitor_id,alert_type)
          SELECT id,'monitoring_gap' FROM affected`, last.Time, end)
		if err != nil {
			return fmt.Errorf("record coverage gap: %w", err)
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO monitoring_runtime(singleton,owner_pid,database_started_at,last_seen_at,ready)
        VALUES(true,pg_backend_pid(),pg_postmaster_start_time(),clock_timestamp(),true)
        ON CONFLICT(singleton) DO UPDATE SET owner_pid=EXCLUDED.owner_pid,
        database_started_at=EXCLUDED.database_started_at,last_seen_at=EXCLUDED.last_seen_at,ready=true`)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Close releases ownership by closing, never returning a session-level lock
// to the pool. Keep the last checkpoint unchanged as the next gap's boundary.
func (m *Manager) Close() {
	m.closed = true
	m.release()
}

func (m *Manager) release() {
	if m.conn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn := m.conn.Hijack()
	_ = conn.Close(ctx)
	m.conn = nil
}
