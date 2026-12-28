package telemetry

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pashagolub/pgxmock/v4"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

func retryTestEntry(id string) *RequestLogEntry {
	status := RequestStatusSuccess
	body := `{"ok":true}`
	return &RequestLogEntry{
		RequestID:     id,
		Op:            RequestLogInsert,
		Success:       true,
		RequestStatus: &status,
		ResponseBody:  &body,
	}
}

func expectInsertUsageCommit(mockDB pgxmock.PgxPoolIface) {
	mockDB.ExpectBegin()
	usageArgs := make([]interface{}, 19)
	for i := range usageArgs {
		usageArgs[i] = pgxmock.AnyArg()
	}
	mockDB.ExpectExec(`INSERT INTO usage_ledger_hot`).
		WithArgs(usageArgs...).
		WillReturnResult(pgxmock.NewResult("INSERT", 1))
	mockDB.ExpectCommit()
}

func TestEnqueueRequestLogRetryReplacesSameKeyAndBoundsQueue(t *testing.T) {
	client := &Client{retryNotify: make(chan struct{}, 1)}
	replacedBefore := testutil.ToFloat64(requestLogRetryTotal.WithLabelValues("replaced"))
	droppedBefore := testutil.ToFloat64(requestLogRetryTotal.WithLabelValues("dropped"))

	first := retryTestEntry("req-same")
	first.Op = RequestLogUpdate
	latency := 11
	first.LatencyMs = &latency
	client.enqueueRequestLogRetry(first)

	second := retryTestEntry("req-same")
	second.Op = RequestLogUpdate
	latency = 22
	second.LatencyMs = &latency
	client.enqueueRequestLogRetry(second)

	client.retryMu.Lock()
	require.Len(t, client.retryPending, 1, "same request_id:op must replace instead of piling up")
	require.Same(t, second, client.retryPending[0].entry, "newest entry must win")
	client.retryMu.Unlock()
	require.Equal(t, replacedBefore+1, testutil.ToFloat64(requestLogRetryTotal.WithLabelValues("replaced")))

	for i := 0; i < requestLogRetryMaxPending+4; i++ {
		entry := retryTestEntry("req-fill-" + itoa(i))
		client.enqueueRequestLogRetry(entry)
	}
	client.retryMu.Lock()
	require.Len(t, client.retryPending, requestLogRetryMaxPending)
	require.NotEqual(t, "req-fill-0:"+string(RequestLogInsert), client.retryPending[0].key, "oldest entries must be evicted")
	require.Equal(t, "req-fill-"+itoa(requestLogRetryMaxPending+3)+":"+string(RequestLogInsert), client.retryPending[len(client.retryPending)-1].key)
	client.retryMu.Unlock()
	// Initial req-same entry plus 4 overflow pushes were evicted.
	require.Equal(t, droppedBefore+5, testutil.ToFloat64(requestLogRetryTotal.WithLabelValues("dropped")))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func TestAttemptRequestLogRetryRecoversAfterTransientFailure(t *testing.T) {
	mockDB, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mockDB.Close()

	client := NewClientWithRequestLogDB(mockDB)
	defer client.Stop()
	hooked := make(chan string, 1)
	client.AddOnRequestLogPersisted(func(e *RequestLogEntry) { hooked <- e.RequestID })

	entry := retryTestEntry("req-retry-transient")
	mockDB.ExpectBegin().WillReturnError(context.DeadlineExceeded)

	item := &requestLogRetryItem{key: requestLogRetryKey(entry), entry: entry, nextAt: time.Now()}
	requeued := client.attemptRequestLogRetry(item)
	require.NotNil(t, requeued, "transient failure must schedule a retry")
	require.Equal(t, 1, requeued.attempts)
	require.True(t, requeued.nextAt.After(time.Now()), "retry must be scheduled in the future")
	require.LessOrEqual(t, time.Until(requeued.nextAt), requestLogRetryBaseDelay+time.Second)

	bothBefore := testutil.ToFloat64(requestLogRetryTotal.WithLabelValues("success"))
	expectInsertUsageCommit(mockDB)
	require.Nil(t, client.attemptRequestLogRetry(requeued), "successful retry must resolve the item")
	require.NoError(t, mockDB.ExpectationsWereMet())
	require.Equal(t, bothBefore+1, testutil.ToFloat64(requestLogRetryTotal.WithLabelValues("success")))
	require.Equal(t, "req-retry-transient", <-hooked, "retry success must fire persisted hooks")
	require.Nil(t, entry.ResponseBody, "retry success must release bodies")
}

func TestAttemptRequestLogRetryTreatsDuplicateInsertAsPersisted(t *testing.T) {
	mockDB, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mockDB.Close()

	mockDB.ExpectBegin()
	mockDB.ExpectExec(`INSERT INTO usage_ledger_hot`).
		WithArgs(makeAnyArgs(19)...).
		WillReturnError(&pgconn.PgError{Code: "23505"})
	mockDB.ExpectRollback()

	client := &Client{requestLogDB: mockDB}
	before := testutil.ToFloat64(requestLogRetryTotal.WithLabelValues("success"))
	entry := retryTestEntry("req-retry-dup")
	item := &requestLogRetryItem{key: requestLogRetryKey(entry), entry: entry, nextAt: time.Now()}
	require.Nil(t, client.attemptRequestLogRetry(item), "duplicate insert means the row already exists")
	require.NoError(t, mockDB.ExpectationsWereMet())
	require.Equal(t, before+1, testutil.ToFloat64(requestLogRetryTotal.WithLabelValues("success")))
}

func TestAttemptRequestLogRetryExhaustsAndSkipsWhileDegraded(t *testing.T) {
	mockDB, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mockDB.Close()

	client := &Client{requestLogDB: mockDB}
	entry := retryTestEntry("req-retry-exhausted")
	item := &requestLogRetryItem{key: requestLogRetryKey(entry), entry: entry, attempts: requestLogRetryMaxAttempts - 1, nextAt: time.Now()}

	mockDB.ExpectBegin().WillReturnError(context.DeadlineExceeded)
	exhaustedBefore := testutil.ToFloat64(requestLogRetryTotal.WithLabelValues("exhausted"))
	require.Nil(t, client.attemptRequestLogRetry(item), "last attempt must drop the item")
	require.NoError(t, mockDB.ExpectationsWereMet())
	require.Equal(t, exhaustedBefore+1, testutil.ToFloat64(requestLogRetryTotal.WithLabelValues("exhausted")))

	degradedClient := &Client{}
	degradedClient.degraded.Store(true)
	degradedEntry := retryTestEntry("req-retry-degraded")
	degradedItem := &requestLogRetryItem{key: requestLogRetryKey(degradedEntry), entry: degradedEntry, nextAt: time.Now()}
	requeued := degradedClient.attemptRequestLogRetry(degradedItem)
	require.NotNil(t, requeued)
	require.Equal(t, 0, requeued.attempts, "degraded mode must not burn attempts or touch the DB")
	require.True(t, requeued.nextAt.After(time.Now()))
}

func TestRequestLogRetryBackoffIsMonotonicAndCapped(t *testing.T) {
	prev := time.Duration(0)
	for attempt := 1; attempt <= requestLogRetryMaxAttempts; attempt++ {
		delay := requestLogRetryBackoff(attempt)
		require.GreaterOrEqual(t, delay, prev)
		require.LessOrEqual(t, delay, requestLogRetryMaxDelay)
		prev = delay
	}
	require.Equal(t, requestLogRetryBaseDelay, requestLogRetryBackoff(1))
	require.Equal(t, requestLogRetryMaxDelay, requestLogRetryBackoff(requestLogRetryMaxAttempts))
}

func TestRequestLogRetryWorkerDrainsDueItemAndFiresHooks(t *testing.T) {
	mockDB, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mockDB.Close()

	client := NewClientWithRequestLogDB(mockDB)
	defer client.Stop()
	hooked := make(chan string, 1)
	client.AddOnRequestLogPersisted(func(e *RequestLogEntry) { hooked <- e.RequestID })

	entry := retryTestEntry("req-retry-worker")
	expectInsertUsageCommit(mockDB)

	client.retryMu.Lock()
	client.retryPending = append(client.retryPending, &requestLogRetryItem{
		key: requestLogRetryKey(entry), entry: entry, nextAt: time.Now().Add(-time.Second),
	})
	client.retryMu.Unlock()
	client.enqueueRequestLogRetry(&RequestLogEntry{}) // empty id is ignored; wake worker explicitly below
	select {
	case client.retryNotify <- struct{}{}:
	default:
	}

	select {
	case id := <-hooked:
		require.Equal(t, "req-retry-worker", id)
	case <-time.After(3 * time.Second):
		t.Fatal("retry worker did not persist the due item")
	}
	require.NoError(t, mockDB.ExpectationsWereMet())
}

func makeAnyArgs(n int) []interface{} {
	args := make([]interface{}, n)
	for i := range args {
		args[i] = pgxmock.AnyArg()
	}
	return args
}
