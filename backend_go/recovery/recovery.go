// Package recovery tracks DogGO's own coverage separately from client pings.
package recovery

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const CheckpointInterval = 5 * time.Second
const ownerLock = 87023145

// Manager owns a dedicated connection. Losing it invalidates worker readiness.
// Call methods serially; the API lifecycle owns this manager.
type Manager struct{ conn *pgxpool.Conn }

// Start establishes exclusive API ownership and reconciles before serving.
func Start(ctx context.Context, pool *pgxpool.Pool) (*Manager, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	var owned bool
	err = conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", int64(ownerLock)).Scan(&owned)
	if err != nil || !owned {
		conn.Release()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("another API owns monitoring recovery")
	}
	m := &Manager{conn: conn}
	if err := m.checkpoint(ctx, true); err != nil {
		m.Close()
		return nil, err
	}
	return m, nil
}

func (m *Manager) Checkpoint(ctx context.Context) error { return m.checkpoint(ctx, false) }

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
		// Freeze monitor evidence before choosing the gap end. Heartbeats also
		// take the runtime row lock first, so no accepted ping can be clobbered.
		if _, err := tx.Exec(ctx, `SELECT id FROM monitors WHERE status = 'active' ORDER BY id FOR UPDATE`); err != nil {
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
	if m.conn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn := m.conn.Hijack()
	_ = conn.Close(ctx)
	m.conn = nil
}
