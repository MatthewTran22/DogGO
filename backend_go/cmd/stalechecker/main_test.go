package main

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"watchemgo/db/sqlc"
)

// ---------------------------------------------------------------------------
// Mock StaleQuerier
// ---------------------------------------------------------------------------

type mockStaleQuerier struct {
	findMarkStaleAndEnqueueAlertsFn func(ctx context.Context, batchSize int32) ([]sqlc.FindMarkStaleAndEnqueueAlertsRow, error)
	batchInsertDownEventsFn         func(ctx context.Context, ids []uuid.UUID) error
	calledWithBatchSize             int32
	callCount                       int
	batchInsertCallCount            int
	batchInsertCalledWith           []uuid.UUID
}

func (m *mockStaleQuerier) FindMarkStaleAndEnqueueAlerts(ctx context.Context, batchSize int32) ([]sqlc.FindMarkStaleAndEnqueueAlertsRow, error) {
	m.calledWithBatchSize = batchSize
	m.callCount++
	return m.findMarkStaleAndEnqueueAlertsFn(ctx, batchSize)
}

func (m *mockStaleQuerier) BatchInsertDownEvents(ctx context.Context, ids []uuid.UUID) error {
	m.batchInsertCallCount++
	m.batchInsertCalledWith = ids
	if m.batchInsertDownEventsFn != nil {
		return m.batchInsertDownEventsFn(ctx, ids)
	}
	return nil
}

// Compile-time check that mock satisfies the interface.
var _ StaleQuerier = (*mockStaleQuerier)(nil)

// Compile-time check that *sqlc.Queries satisfies StaleQuerier.
var _ StaleQuerier = (*sqlc.Queries)(nil)

// ---------------------------------------------------------------------------
// Tests: processStaleMonitors
// ---------------------------------------------------------------------------

func TestProcessStaleMonitors_NoStaleMonitors(t *testing.T) {
	q := &mockStaleQuerier{
		findMarkStaleAndEnqueueAlertsFn: func(_ context.Context, _ int32) ([]sqlc.FindMarkStaleAndEnqueueAlertsRow, error) {
			return []sqlc.FindMarkStaleAndEnqueueAlertsRow{}, nil
		},
	}

	processStaleMonitors(context.Background(), q, 100)

	assert.Equal(t, 1, q.callCount, "should call FindMarkStaleAndEnqueueAlerts once")
	assert.Equal(t, int32(100), q.calledWithBatchSize, "should pass batch size")
}

func TestProcessStaleMonitors_WithStaleMonitors(t *testing.T) {
	staleMonitors := []sqlc.FindMarkStaleAndEnqueueAlertsRow{
		{ID: uuid.New(), Name: "monitor-1"},
		{ID: uuid.New(), Name: "monitor-2"},
		{ID: uuid.New(), Name: "monitor-3"},
	}
	q := &mockStaleQuerier{
		findMarkStaleAndEnqueueAlertsFn: func(_ context.Context, _ int32) ([]sqlc.FindMarkStaleAndEnqueueAlertsRow, error) {
			return staleMonitors, nil
		},
	}

	// Should not panic. Metrics are incremented but we don't assert exact
	// counter values since prometheus counters are process-global and
	// other tests may have already incremented them.
	processStaleMonitors(context.Background(), q, 100)

	assert.Equal(t, 1, q.callCount)
}

func TestProcessStaleMonitors_DatabaseError(t *testing.T) {
	q := &mockStaleQuerier{
		findMarkStaleAndEnqueueAlertsFn: func(_ context.Context, _ int32) ([]sqlc.FindMarkStaleAndEnqueueAlertsRow, error) {
			return nil, errors.New("connection refused")
		},
	}

	// Should not panic; just logs the error and returns.
	processStaleMonitors(context.Background(), q, 100)

	assert.Equal(t, 1, q.callCount)
}

func TestProcessStaleMonitors_PassesBatchSize(t *testing.T) {
	tests := []struct {
		name      string
		batchSize int32
	}{
		{"default batch size", 100},
		{"small batch", 1},
		{"large batch", 500},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			q := &mockStaleQuerier{
				findMarkStaleAndEnqueueAlertsFn: func(_ context.Context, _ int32) ([]sqlc.FindMarkStaleAndEnqueueAlertsRow, error) {
					return nil, nil
				},
			}

			processStaleMonitors(context.Background(), q, tc.batchSize)

			require.Equal(t, 1, q.callCount)
			assert.Equal(t, tc.batchSize, q.calledWithBatchSize)
		})
	}
}

func TestProcessStaleMonitors_LogsDownEventsForMarkedMonitors(t *testing.T) {
	staleMonitors := []sqlc.FindMarkStaleAndEnqueueAlertsRow{
		{ID: uuid.New(), Name: "monitor-a"},
		{ID: uuid.New(), Name: "monitor-b"},
	}
	q := &mockStaleQuerier{
		findMarkStaleAndEnqueueAlertsFn: func(_ context.Context, _ int32) ([]sqlc.FindMarkStaleAndEnqueueAlertsRow, error) {
			return staleMonitors, nil
		},
	}

	processStaleMonitors(context.Background(), q, 100)

	require.Equal(t, 1, q.batchInsertCallCount, "BatchInsertDownEvents should be called exactly once")
	require.Len(t, q.batchInsertCalledWith, 2)
	assert.Equal(t, staleMonitors[0].ID, q.batchInsertCalledWith[0])
	assert.Equal(t, staleMonitors[1].ID, q.batchInsertCalledWith[1])
}

func TestProcessStaleMonitors_SkipsBatchInsert_WhenNoStaleMonitors(t *testing.T) {
	q := &mockStaleQuerier{
		findMarkStaleAndEnqueueAlertsFn: func(_ context.Context, _ int32) ([]sqlc.FindMarkStaleAndEnqueueAlertsRow, error) {
			return nil, nil
		},
	}

	processStaleMonitors(context.Background(), q, 100)

	assert.Equal(t, 0, q.batchInsertCallCount, "no stale monitors → no event insert call")
}

func TestProcessStaleMonitors_BatchInsertError_DoesNotPanic(t *testing.T) {
	staleMonitors := []sqlc.FindMarkStaleAndEnqueueAlertsRow{
		{ID: uuid.New(), Name: "monitor-x"},
	}
	q := &mockStaleQuerier{
		findMarkStaleAndEnqueueAlertsFn: func(_ context.Context, _ int32) ([]sqlc.FindMarkStaleAndEnqueueAlertsRow, error) {
			return staleMonitors, nil
		},
		batchInsertDownEventsFn: func(_ context.Context, _ []uuid.UUID) error {
			return errors.New("event log insert failed")
		},
	}

	// Should not panic; the failure is logged and the tick completes.
	processStaleMonitors(context.Background(), q, 100)

	assert.Equal(t, 1, q.batchInsertCallCount)
}

func TestProcessStaleMonitors_NilResult(t *testing.T) {
	q := &mockStaleQuerier{
		findMarkStaleAndEnqueueAlertsFn: func(_ context.Context, _ int32) ([]sqlc.FindMarkStaleAndEnqueueAlertsRow, error) {
			return nil, nil // nil slice, not empty slice
		},
	}

	// nil slice has len 0, so should take the early return path without panic.
	processStaleMonitors(context.Background(), q, 100)

	assert.Equal(t, 1, q.callCount)
}
