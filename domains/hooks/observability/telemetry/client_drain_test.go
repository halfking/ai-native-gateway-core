package telemetry

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

type drainTestSink func(context.Context, *RequestLogEntry) error

func (fn drainTestSink) PersistRequestLog(ctx context.Context, e *RequestLogEntry) error {
	return fn(ctx, e)
}

// Force the first batch into storage before filling the queue. When Stop
// wins the next select it must still persist every already accepted event.
func TestClientStopDrainsAcceptedRequestLogs(t *testing.T) {
	c := newClientWithBufSize(200)
	started, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	t.Cleanup(c.Stop)
	t.Cleanup(resume)
	var ids []string
	c.SetRequestLogSink(drainTestSink(func(ctx context.Context, e *RequestLogEntry) error {
		if len(ids) == 0 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		ids = append(ids, e.RequestID)
		return nil
	}))
	for i := range 167 {
		c.EmitRequestLog(&RequestLogEntry{Op: RequestLogStandaloneUsage, RequestID: strconv.Itoa(i)})
		if i == 49 {
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("first batch never reached the sink")
			}
		}
	}
	done := make(chan struct{}, 4)
	for range 4 {
		go func() { c.Stop(); done <- struct{}{} }()
	}
	require.Eventually(t, c.stopped.Load, 2*time.Second, time.Millisecond)
	c.EmitRequestLog(&RequestLogEntry{RequestID: "post-stop"})
	resume()
	for range 4 {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent Stop did not return")
		}
	}
	require.Len(t, ids, 167)
	for i, id := range ids {
		require.Equal(t, strconv.Itoa(i), id)
	}
	// The ancillary PG producer shares this queue and must also be fenced.
	c.SetDB(&pgxpool.Pool{})
	c.EmitContextAttrs(&ContextAttrsEntry{RequestID: "post-stop"})
	require.Empty(t, c.queue)
}

// A stalled, context-aware sink must not consume a fresh per-write timeout
// for each queued row once shutdown starts.
func TestClientStopSharesOneWriteBudget(t *testing.T) {
	c := newClientWithBufSize(100)
	c.SetRequestLogSink(drainTestSink(func(ctx context.Context, _ *RequestLogEntry) error {
		<-ctx.Done()
		return ctx.Err()
	}))
	for i := range 70 {
		c.EmitRequestLog(&RequestLogEntry{Op: RequestLogStandaloneUsage, RequestID: strconv.Itoa(i)})
	}
	done := make(chan struct{})
	go func() { c.stopWithin(50 * time.Millisecond); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown exceeded its shared budget")
	}
	c.Stop()
	_, permanent, _, _ := c.FailCounts()
	require.Equal(t, uint64(70), permanent)
	require.Empty(t, c.queue)
}
