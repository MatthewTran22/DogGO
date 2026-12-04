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

// ErrAnotherOwner means another API process already owns recovery for this
// database. DogGO runs exactly one API per database; a second one is a
// misconfiguration, so it refuses to start rather than run alongside.
var ErrAnotherOwner = errors.New("another API process owns monitoring recovery for this database (DogGO runs one API per database)")

// Manager owns monitoring recovery for its database. It holds a session-level
// advisory lock on one dedicated connection. That lock is the liveness signal
// monitoring_is_ready() checks: if the API crashes, its session ends, the lock
// disappears and workers stop at once instead of waiting out the 15-second
// lease. Call methods serially; the API lifecycle owns this manager.
type Manager struct {
	pool   *pgxpool.Pool
	conn   *pgxpool.Conn
	closed bool
	// minGap is the shortest gap that is recorded. Shorter ones (e.g. a
	// deploy restart of a few seconds) leave no gap, notice or alert.
	minGap time.Duration
}

// Start takes ownership and reconciles any coverage gap since the last
// checkpoint. Gaps shorter than minGap are not recorded (0 records every gap).
// It returns ErrAnotherOwner if another process holds the lock.
func Start(ctx context.Context, pool *pgxpool.Pool, minGap time.Duration) (*Manager, error) {
	if minGap < 0 {
		return nil, fmt.Errorf("recovery: minimum gap must not be negative, got %s", minGap)
	}
	m := &Manager{pool: pool, minGap: minGap}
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
		return ErrAnotherOwner
	}
	m.conn = conn
	if err := m.checkpoint(ctx, true); err != nil {
		m.release()
		return err
	}
	log.Printf("Monitoring recovery ownership acquired")
	return nil
}

// Checkpoint renews the lease. After any error the session is discarded (it
// may still hold the lock server-side), and the next tick reconnects, takes
// the lock again and reconciles the gap, e.g. after a database restart.
func (m *Manager) Checkpoint(ctx context.Context) error {
	if m.closed {
		return errors.New("recovery manager is closed")
	}
	if m.conn == nil {
		return m.acquire(ctx)
	}
	if err := m.checkpoint(ctx, false); err != nil {
		m.release()
		log.Printf("Monitoring recovery session discarded after checkpoint failure; reconnecting on the next tick")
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
	// Startup, reconnection and invalid/expired leases exclude all gate readers
	// before locking monitor evidence. Recheck state under that exclusive barrier.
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
		// reconnection only), so the cost of locking every row is paid off the hot path.
		if _, err := tx.Exec(ctx, `SELECT id FROM monitors ORDER BY id FOR UPDATE`); err != nil {
			return err
		}
		var end time.Time
		if err := tx.QueryRow(ctx, "SELECT GREATEST(clock_timestamp(), $1::timestamptz)", last.Time).Scan(&end); err != nil {
			return err
		}
		if gap := end.Sub(last.Time); gap < m.minGap {
			// Too short to matter (e.g. a deploy restart): no gap row, flags,
			// events or alerts, so users see no outage notice. The checkpoint
			// below still re-establishes readiness.
			log.Printf("Coverage gap of %s is below RECOVERY_MIN_GAP (%s); not recorded", gap.Round(time.Millisecond), m.minGap)
			return m.publish(ctx, tx)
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
	return m.publish(ctx, tx)
}

// publish writes this session as the ready owner with a fresh checkpoint and
// commits the reconciliation transaction.
func (m *Manager) publish(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `INSERT INTO monitoring_runtime(singleton,owner_pid,database_started_at,last_seen_at,ready)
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
