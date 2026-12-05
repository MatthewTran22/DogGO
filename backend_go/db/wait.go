package db

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
)

// Startup wait for the database: back off from 1 s to 10 s between attempts
// and log a summary every 30 s, instead of exiting and letting Docker
// restart the process in a loop.
const (
	waitFirstDelay = 1 * time.Second
	waitMaxDelay   = 10 * time.Second
	waitLogEvery   = 30 * time.Second
)

// WaitForConnection blocks until a connection to databaseURL succeeds. It
// keeps retrying while the database is unavailable (see IsUnavailable) and
// returns at once for errors waiting can't fix, such as a wrong password or a
// missing database, so configuration mistakes still fail fast.
func WaitForConnection(ctx context.Context, databaseURL string) error {
	return waitForConnection(ctx, databaseURL, waitFirstDelay, waitMaxDelay, waitLogEvery)
}

func waitForConnection(ctx context.Context, databaseURL string, firstDelay, maxDelay, logEvery time.Duration) error {
	cfg, err := poolConfig(databaseURL)
	if err != nil {
		return err
	}
	start := time.Now()
	lastLog := time.Time{}
	delay := firstDelay
	for attempt := 1; ; attempt++ {
		err := tryConnect(ctx, cfg.ConnConfig)
		if err == nil {
			if attempt > 1 {
				log.Printf("database reachable after %s (%d attempts)", time.Since(start).Round(time.Second), attempt)
			}
			return nil
		}
		if !IsUnavailable(err) {
			return fmt.Errorf("connect to database: %w", err)
		}
		if lastLog.IsZero() || time.Since(lastLog) >= logEvery {
			log.Printf("waiting for database (%s so far, %d attempts): %v", time.Since(start).Round(time.Second), attempt, err)
			lastLog = time.Now()
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("gave up waiting for database: %w", ctx.Err())
		case <-time.After(delay):
		}
		delay = min(delay*2, maxDelay)
	}
}

func tryConnect(ctx context.Context, cfg *pgx.ConnConfig) error {
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}
	// A probe connection: a failed close changes nothing about the answer.
	defer func() { _ = conn.Close(context.Background()) }()
	return conn.Ping(ctx)
}
