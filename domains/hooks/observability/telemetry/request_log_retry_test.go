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
	expectExistsCheckNotPersisted(mockDB)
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

// expectExistsCheckNotPersisted expects the requestLogAlreadyPersisted probe
// query (the replay-idempotence guard added by the 2026-12-29 12h audit round)
// and makes it report that the row is NOT yet persisted.
func expectExistsCheckNotPersisted(mockDB pgxmock.PgxPoolIface) {
	mockDB.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM usage_ledger_hot WHERE request_id = \$1\)`).
		WithArgs(pgxmock.AnyArg()).
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(false))
}

// expectExistsCheckPersisted makes the same probe report the row IS persisted.
func expectExistsCheckPersisted(mockDB pgxmock.PgxPoolIface) {
	mockDB.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM usage_ledger_hot WHERE request_id = \$1\)`).
		WithArgs(pgxmock.AnyArg()).
		WillReturnRows(pgxmock.NewRows([]string{"exists"}).AddRow(true))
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
	// The existence probe runs before persistRequestLog on every INSERT retry;
	// here it reports "not persisted" and the Begin then fails transiently.
	expectExistsCheckNotPersisted(mockDB)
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

	expectExistsCheckNotPersisted(mockDB)
	mockDB.ExpectBegin()
	mockDB.ExpectExec(`INSERT INTO usage_ledger_hot`).
		WithArgs(makeAnyArgs(19)...).
		WillReturnError(&pgconn.PgError{Code: "23505"})
	mockDB.ExpectRollback()

	client := &Client{requestLogDB: mockDB}
	hooked := make(chan string, 2)
	client.AddOnRequestLogPersisted(func(e *RequestLogEntry) { hooked <- e.RequestID })
	before := testutil.ToFloat64(requestLogRetryTotal.WithLabelValues("success"))
	entry := retryTestEntry("req-retry-dup")
	item := &requestLogRetryItem{key: requestLogRetryKey(entry), entry: entry, nextAt: time.Now()}
	require.Nil(t, client.attemptRequestLogRetry(item), "duplicate insert means the row already exists")
	require.NoError(t, mockDB.ExpectationsWereMet())
	require.Equal(t, before+1, testutil.ToFloat64(requestLogRetryTotal.WithLabelValues("success")))
	// ★ 2026-12-29 24h 审计：23505 短路同样要补成功尾巴（hooks + releaseBodies）。
	requireHookFired(t, hooked, "req-retry-dup", "duplicate-key short-circuit must fire persisted hooks")
	require.Nil(t, entry.ResponseBody, "duplicate-key short-circuit must release bodies")
}

// requireHookFired asserts a persisted hook fired exactly for want without
// blocking forever when the hook is missing (a missing hook must fail the
// test cleanly, not hang the package run).
func requireHookFired(t *testing.T, hooked <-chan string, want, msg string) {
	t.Helper()
	select {
	case got := <-hooked:
		require.Equal(t, want, got, msg)
	case <-time.After(time.Second):
		t.Fatal(msg)
	}
}

func TestAttemptRequestLogRetryExhaustsAndSkipsWhileDegraded(t *testing.T) {
	mockDB, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mockDB.Close()

	client := &Client{requestLogDB: mockDB}
	entry := retryTestEntry("req-retry-exhausted")
	item := &requestLogRetryItem{key: requestLogRetryKey(entry), entry: entry, attempts: requestLogRetryMaxAttempts - 1, nextAt: time.Now()}

	expectExistsCheckNotPersisted(mockDB)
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

// ★ 2026-12-29（12h 修订审计复验轮）★：requestLogAlreadyPersisted 幂等判据的
// **负控钉测**。本复验轮实测：把判据禁用（`if false && …`）后既有用例**不红**
// ⇒ 判据此前**无牙**。以下两用例把「重放幂等」钉成会红可翻的断言：
// 禁用前置判据（INSERT 已在库仍重放）⇒ TestRed 用例红；
// 禁用复核判据（UPDATE 0 行仍判成功）⇒ TestGreen 用例红。

func TestRequestLogRetryInsertReplaySkippedWhenAlreadyPersisted(t *testing.T) {
	mockDB, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mockDB.Close()

	client := &Client{requestLogDB: mockDB}
	entry := retryTestEntry("req-replay-already")

	// 前置判据判定该行已在库 ⇒ 不重放 ⇒ 无 Begin/INSERT 期望。
	expectExistsCheckPersisted(mockDB)
	hooked := make(chan string, 2)
	client.AddOnRequestLogPersisted(func(e *RequestLogEntry) { hooked <- e.RequestID })

	before := testutil.ToFloat64(requestLogRetryTotal.WithLabelValues("success"))
	item := &requestLogRetryItem{key: requestLogRetryKey(entry), entry: entry, nextAt: time.Now()}
	require.Nil(t, client.attemptRequestLogRetry(item),
		"an already-persisted INSERT must be treated as done without replaying")
	require.NoError(t, mockDB.ExpectationsWereMet(),
		"no replay write may run when the row already exists (api_keys double-count guard)")
	require.Equal(t, before+1, testutil.ToFloat64(requestLogRetryTotal.WithLabelValues("success")))
	// ★ 2026-12-29 24h 审计：短路分支必须补齐成功尾巴（hooks + releaseBodies）。
	requireHookFired(t, hooked, "req-replay-already", "already-persisted short-circuit must fire persisted hooks")
	require.Len(t, hooked, 0, "hooks must fire exactly once")
	require.Nil(t, entry.ResponseBody, "already-persisted short-circuit must release bodies")
}

// ★ 2026-12-29 24h 审计：INSERT 探针失败时**不得**盲目重放（否则会插出同
// request_id 的重复计费行）⇒ 必须按失败退避重试，且不发起 Begin/INSERT。
func TestRequestLogRetryInsertProbeErrorDefersReplay(t *testing.T) {
	mockDB, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mockDB.Close()

	client := &Client{requestLogDB: mockDB}
	entry := retryTestEntry("req-probe-error")
	mockDB.ExpectQuery(`SELECT EXISTS \(SELECT 1 FROM usage_ledger_hot WHERE request_id = \$1\)`).
		WithArgs(pgxmock.AnyArg()).
		WillReturnError(context.DeadlineExceeded)
	// If a failed probe fell through to replay, these expectations would be
	// consumed and the item would resolve as a success. They intentionally
	// stay unconsumed under fail-closed deferral.
	mockDB.ExpectBegin()
	mockDB.ExpectExec(`INSERT INTO usage_ledger_hot`).
		WithArgs(makeAnyArgs(19)...).
		WillReturnResult(pgxmock.NewResult("INSERT", 1))
	mockDB.ExpectCommit()
	hooked := make(chan string, 2)
	client.AddOnRequestLogPersisted(func(e *RequestLogEntry) { hooked <- e.RequestID })

	item := &requestLogRetryItem{key: requestLogRetryKey(entry), entry: entry, nextAt: time.Now()}
	requeued := client.attemptRequestLogRetry(item)
	require.NotNil(t, requeued, "a failed existence probe must defer the replay, not replay blindly")
	require.Equal(t, 1, requeued.attempts)
	require.Error(t, mockDB.ExpectationsWereMet(),
		"replay expectations must remain unconsumed (no Begin/INSERT when the probe fails)")
	require.Len(t, hooked, 0, "probe failure must not fire persisted hooks")
	require.NotNil(t, entry.ResponseBody, "bodies must be kept while the replay is still pending")
}

func TestRequestLogRetryUpdateReplayRejectedWhenRowMissing(t *testing.T) {
	mockDB, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mockDB.Close()

	client := &Client{requestLogDB: mockDB}
	entry := retryTestEntry("req-update-missing")
	entry.Op = RequestLogUpdate
	latency := 42
	entry.LatencyMs = &latency

	// ★ 2026-12-29 24h 审计：存在性判据**前置**到 persistRequestLog 之前 ⇒
	// 行不在时**不发 UPDATE、不发 hooks**（旧修复把复核放在 persistRequestLog
	// 之后，而它在 err==nil 时已 firePersistedHooks）⇒ 直接退避重试。
	hooked := make(chan string, 2)
	client.AddOnRequestLogPersisted(func(e *RequestLogEntry) { hooked <- e.RequestID })
	item := &requestLogRetryItem{key: requestLogRetryKey(entry), entry: entry, attempts: 1, nextAt: time.Now()}
	expectExistsCheckNotPersisted(mockDB)

	requeued := client.attemptRequestLogRetry(item)
	require.NotNil(t, requeued,
		"an UPDATE whose target row is missing must NOT be treated as success; it must requeue")
	require.Equal(t, 2, requeued.attempts, "the failed replay must burn one attempt")
	require.Len(t, hooked, 0, "persisted hooks must NOT fire when the row does not exist")
	require.NoError(t, mockDB.ExpectationsWereMet(),
		"no UPDATE may run when the probe reports the row is missing")
}

func TestRequestLogRetryUpdateReplaySucceedsWhenRowPresent(t *testing.T) {
	mockDB, err := pgxmock.NewPool()
	require.NoError(t, err)
	defer mockDB.Close()

	client := &Client{requestLogDB: mockDB}
	entry := retryTestEntry("req-update-present")
	entry.Op = RequestLogUpdate
	latency := 42
	entry.LatencyMs = &latency

	item := &requestLogRetryItem{key: requestLogRetryKey(entry), entry: entry, nextAt: time.Now()}
	// 前置探针 → UPDATE → 提交（顺序由 pgxmock 的顺序期望钉死）。
	expectExistsCheckPersisted(mockDB)
	expectUpdateUsageCommit(mockDB)

	hooked := make(chan string, 2)
	client.AddOnRequestLogPersisted(func(e *RequestLogEntry) { hooked <- e.RequestID })
	require.Nil(t, client.attemptRequestLogRetry(item),
		"an UPDATE that really persisted must resolve as success")
	require.NoError(t, mockDB.ExpectationsWereMet())
	requireHookFired(t, hooked, entry.RequestID, "persisted hooks must fire for real persistence")
	require.Len(t, hooked, 0, "hooks must fire exactly once per retry attempt")
}

// expectUpdateUsageCommit expects the terse (9-arg) usage_ledger_hot UPDATE
// variant used when neither token count is set, as a committed transaction.
func expectUpdateUsageCommit(mockDB pgxmock.PgxPoolIface) {
	mockDB.ExpectBegin()
	mockDB.ExpectExec(`UPDATE usage_ledger_hot`).
		WithArgs(makeAnyArgs(9)...).
		WillReturnResult(pgxmock.NewResult("UPDATE", 1))
	mockDB.ExpectCommit()
}
