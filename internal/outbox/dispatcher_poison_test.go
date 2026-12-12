package outbox

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

// 这组用例钉住「毒事件延后」（PoisonDefer，2026-12-13 三日修订审计轮）。
//
// 现网事实（211，2026-12-11 21:44 起投递停摆）：asm 的 processBatch 对**单条**
// 事件处理失败也回 503 event_retryable；10 条这类事件（缺父会话的
// request.completed，其 session.opened 落在网关自己的 DLQ 里）排在队头，
// 每条失败都熔断整个派发循环 64s ⇒ 其后 20 万条 pending 永远轮不到。
//
// 契约（四条，缺一条这个修复就不成立或者会伤到熔断）：
//
//	① 开关关闭 ⇒ 行为与引入前逐字一致（多出来的那次主键回读都不许发生）；
//	② 已确认的毒事件 ⇒ 只延后它自己，批继续、循环不暂停；
//	③ 进程启动后还没成功过 ⇒ 不确认（熔断照旧）—— 目的地真关门时没有
//	   「中间的成功」可当证据；
//	④ 上次失败晚于最近一次成功 ⇒ 不确认（熔断照旧）—— 成功之后才开始的
//	   全局故障必须仍能触发熔断。

// claimQueryPinned 与 dispatcher_test.go 里逐字钉的 claim 语句同文：毒事件
// 判定不许改动 claim 路径（热路径：20 万条积压每条一次）。
const claimQueryPinned = "SELECT id, event_id, event_type, schema_version, tenant_id,\n\t\t       aggregate_id, aggregate_version, occurred_at, payload,\n\t\t       status, attempts, last_error, next_retry_at\n\t\tFROM outbox_events\n\t\tWHERE (status = 'pending' OR (status = 'failed' AND next_retry_at <= NOW()))\n\t\tORDER BY occurred_at ASC\n\t\tLIMIT 1\n\t\tFOR UPDATE SKIP LOCKED"

const (
	claimByPKQuery  = "SELECT last_attempt_at FROM outbox_events WHERE id = $1"
	markFailedQuery = "UPDATE outbox_events\n\t\tSET status = 'failed', attempts = $1, last_error = $2,\n\t\t    last_attempt_at = NOW(), next_retry_at = $3, updated_at = NOW()\n\t\tWHERE id = $4"
	markSentQuery   = "UPDATE outbox_events\n\t\tSET status = 'sent', last_attempt_at = NOW(), last_error = NULL,\n\t\t    next_retry_at = NULL, updated_at = NOW()\n\t\tWHERE id = $1"
)

// asmBackpressureErr 是 DeliveryError.Error() 对 503 event_retryable 的原文形态
// （outbox_events.last_error 里存的就是它）。
const asmBackpressureErr = `ai-session-manager returned 503: {"code":"event_retryable","message":"event consumption will be retried"}`

// poisonRow 与 outboxRow 同列，但 status='failed' 且带 last_error —— 即一条
// 被投递过、上次以背压码失败的事件。
func poisonRow(id int64, eventID string, attempts int, lastError string) *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id", "event_id", "event_type", "schema_version", "tenant_id",
		"aggregate_id", "aggregate_version", "occurred_at", "payload",
		"status", "attempts", "last_error", "next_retry_at",
	}).AddRow(
		id, eventID, "request.completed.v1", 1, "default",
		"gw_session_001", 1, time.Now(),
		[]byte(`{"session_id":"gw_session_001","status":"succeeded"}`),
		"failed", attempts, lastError, nil,
	)
}

// poisonMarkedArg 断言落账的 last_error 带 `[poison-defer N] ` 前缀且其后是
// 本次失败的原文。
type poisonMarkedArg struct{ n int }

func (a poisonMarkedArg) Match(v driver.Value) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	return strings.HasPrefix(s, fmt.Sprintf("%s%d] %s", poisonDeferMark, a.n, asmBackpressureErr))
}

// unmarkedErrArg 断言落账的 last_error 是不带标记的失败原文（没走毒事件延后）。
type unmarkedErrArg struct{}

func (unmarkedErrArg) Match(v driver.Value) bool {
	s, ok := v.(string)
	return ok && s == asmBackpressureErr
}

// aroundNowPlus 断言时间参数落在 [now+span-slack, now+span+slack]。
type aroundNowPlus struct {
	span  time.Duration
	slack time.Duration
}

func (a aroundNowPlus) Match(v driver.Value) bool {
	t, ok := v.(time.Time)
	if !ok {
		return false
	}
	delta := time.Until(t) - a.span
	return delta >= -a.slack && delta <= a.slack
}

// newPoisonDispatcher 装一个「asm 恒回 503 event_retryable」的派发器。
func newPoisonDispatcher(t *testing.T, poisonDefer bool) (*Dispatcher, sqlmock.Sqlmock) {
	t.Helper()
	return newPoisonDispatcherWithServer(t, poisonDefer, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"code":"event_retryable","message":"event consumption will be retried"}`))
	}))
}

func newPoisonDispatcherWithServer(t *testing.T, poisonDefer bool, h http.HandlerFunc) (*Dispatcher, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	d := NewDispatcher(DispatcherConfig{
		DB:           db,
		ASMEndpoint:  srv.URL + "/events",
		HMACSecret:   "test-secret",
		PollInterval: time.Hour, // 测试直接驱动 dispatchOne / dispatchBatch
		MaxAttempts:  5,
		HTTPTimeout:  2 * time.Second,
		PoisonDefer:  poisonDefer,
		Logger:       slog.New(slog.NewTextHandler(discardWriter{}, nil)),
	})
	return d, mock
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

func TestPoisonDeferBackoff_ExponentialCapped(t *testing.T) {
	cases := []struct {
		confirmations int
		want          time.Duration
	}{
		{0, time.Hour}, {-3, time.Hour}, {1, time.Hour}, {2, 2 * time.Hour},
		{5, 16 * time.Hour}, {6, poisonDeferCap}, {30, poisonDeferCap}, {1000, poisonDeferCap},
	}
	for _, tc := range cases {
		if got := poisonDeferBackoff(tc.confirmations); got != tc.want {
			t.Errorf("poisonDeferBackoff(%d) = %v, want %v", tc.confirmations, got, tc.want)
		}
	}
}

func TestPoisonConfirmations_ParsesMarker(t *testing.T) {
	cases := map[string]int{
		asmBackpressureErr:                       0,
		"":                                       0,
		"[poison-defer 3] " + asmBackpressureErr: 3,
		"[poison-defer 1] " + asmBackpressureErr: 1,
		"[poison-defer x] " + asmBackpressureErr: 0,
		"[poison-defer 0] " + asmBackpressureErr: 0,
		"[poison-defer ":                         0,
		"ai-session-manager returned 503: x [poison-defer 2]": 0,
	}
	for prev, want := range cases {
		if got := poisonConfirmations(prev); got != want {
			t.Errorf("poisonConfirmations(%q) = %d, want %d", prev, got, want)
		}
	}
}

// 契约 ②：已确认的毒事件只延后自己。
func TestDispatcher_PoisonConfirmed_EventDeferredWithoutPause(t *testing.T) {
	d, mock := newPoisonDispatcher(t, true)
	now := time.Now()
	d.noteSent(now) // 上次失败（一小时前）之后，别的 events 已投递成功

	mock.ExpectBegin()
	mock.ExpectQuery(claimQueryPinned).WillReturnRows(poisonRow(7, "evt-poison", 500, asmBackpressureErr))
	mock.ExpectQuery(claimByPKQuery).WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"last_attempt_at"}).AddRow(now.Add(-time.Hour)))
	mock.ExpectExec(markFailedQuery).
		WithArgs(501, poisonMarkedArg{1}, aroundNowPlus{span: time.Hour, slack: time.Minute}, int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	outcome, err := d.dispatchOne(context.Background())
	if err != nil {
		t.Fatalf("dispatchOne: %v", err)
	}
	if outcome != dispatchOutcomeFailed {
		t.Fatalf("outcome = %v, want dispatchOutcomeFailed（批必须继续）", outcome)
	}
	if d.backpressurePaused(time.Now()) {
		t.Error("已确认的毒事件不得熔断整个派发循环")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unmet sqlmock expectations: %v", err)
	}
}

// 再次确认 ⇒ 标记递增、退避翻倍。
func TestDispatcher_PoisonConfirmed_SecondConfirmationDoubles(t *testing.T) {
	d, mock := newPoisonDispatcher(t, true)
	now := time.Now()
	d.noteSent(now)

	mock.ExpectBegin()
	mock.ExpectQuery(claimQueryPinned).
		WillReturnRows(poisonRow(7, "evt-poison", 501, "[poison-defer 1] "+asmBackpressureErr))
	mock.ExpectQuery(claimByPKQuery).WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"last_attempt_at"}).AddRow(now.Add(-time.Hour)))
	mock.ExpectExec(markFailedQuery).
		WithArgs(502, poisonMarkedArg{2}, aroundNowPlus{span: 2 * time.Hour, slack: time.Minute}, int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	outcome, err := d.dispatchOne(context.Background())
	if err != nil {
		t.Fatalf("dispatchOne: %v", err)
	}
	if outcome != dispatchOutcomeFailed || d.backpressurePaused(time.Now()) {
		t.Fatalf("outcome = %v, paused = %v；want dispatchOutcomeFailed / 不暂停", outcome, d.backpressurePaused(time.Now()))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unmet sqlmock expectations: %v", err)
	}
}

// 契约 ①：开关关闭 ⇒ 不回读、不标记、照旧熔断。
func TestDispatcher_PoisonDeferOff_KeepsGlobalPause(t *testing.T) {
	d, mock := newPoisonDispatcher(t, false)
	d.noteSent(time.Now())

	mock.ExpectBegin()
	mock.ExpectQuery(claimQueryPinned).WillReturnRows(poisonRow(7, "evt-poison", 500, asmBackpressureErr))
	// 刻意不给 claimByPKQuery 的期望：回读一旦发生，sqlmock 会把它算进
	// 下一条期望并让整段失配。
	mock.ExpectExec(markFailedQuery).
		WithArgs(501, unmarkedErrArg{}, sqlmock.AnyArg(), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	outcome, err := d.dispatchOne(context.Background())
	if err != nil {
		t.Fatalf("dispatchOne: %v", err)
	}
	if outcome != dispatchOutcomeBackpressure {
		t.Fatalf("outcome = %v, want dispatchOutcomeBackpressure", outcome)
	}
	if !d.backpressurePaused(time.Now()) {
		t.Error("开关关闭时背压必须照旧熔断")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unmet sqlmock expectations（开关关闭时不得多出任何语句）: %v", err)
	}
}

// 契约 ③：进程启动后还没成功过 ⇒ 不确认。
func TestDispatcher_PoisonDeferOn_NotConfirmedBeforeFirstSend(t *testing.T) {
	d, mock := newPoisonDispatcher(t, true)

	mock.ExpectBegin()
	mock.ExpectQuery(claimQueryPinned).WillReturnRows(poisonRow(7, "evt-poison", 500, asmBackpressureErr))
	mock.ExpectExec(markFailedQuery).
		WithArgs(501, unmarkedErrArg{}, sqlmock.AnyArg(), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	outcome, err := d.dispatchOne(context.Background())
	if err != nil {
		t.Fatalf("dispatchOne: %v", err)
	}
	if outcome != dispatchOutcomeBackpressure || !d.backpressurePaused(time.Now()) {
		t.Fatalf("outcome = %v, paused = %v；还没成功过就不得确认毒事件", outcome, d.backpressurePaused(time.Now()))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unmet sqlmock expectations: %v", err)
	}
}

// 契约 ④：上次失败晚于最近一次成功 ⇒ 不确认（成功之后才开始的故障是全局的）。
func TestDispatcher_PoisonDeferOn_NotConfirmedWhenFailedAfterLastSend(t *testing.T) {
	d, mock := newPoisonDispatcher(t, true)
	now := time.Now()
	d.noteSent(now.Add(-30 * time.Minute))

	mock.ExpectBegin()
	mock.ExpectQuery(claimQueryPinned).WillReturnRows(poisonRow(7, "evt-poison", 500, asmBackpressureErr))
	mock.ExpectQuery(claimByPKQuery).WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"last_attempt_at"}).AddRow(now.Add(-5 * time.Minute)))
	mock.ExpectExec(markFailedQuery).
		WithArgs(501, unmarkedErrArg{}, sqlmock.AnyArg(), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	outcome, err := d.dispatchOne(context.Background())
	if err != nil {
		t.Fatalf("dispatchOne: %v", err)
	}
	if outcome != dispatchOutcomeBackpressure || !d.backpressurePaused(time.Now()) {
		t.Fatalf("outcome = %v, paused = %v；上次失败晚于最近成功时不得确认", outcome, d.backpressurePaused(time.Now()))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unmet sqlmock expectations: %v", err)
	}
}

// 从没投递过的事件（pending）不是毒事件：不回读、照旧熔断。
func TestDispatcher_PoisonDeferOn_PendingEventIsNeverPoison(t *testing.T) {
	d, mock := newPoisonDispatcher(t, true)
	d.noteSent(time.Now().Add(-time.Hour))

	mock.ExpectBegin()
	mock.ExpectQuery(claimQueryPinned).WillReturnRows(outboxRow(7, "evt-fresh", 0))
	mock.ExpectExec(markFailedQuery).
		WithArgs(1, unmarkedErrArg{}, sqlmock.AnyArg(), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	outcome, err := d.dispatchOne(context.Background())
	if err != nil {
		t.Fatalf("dispatchOne: %v", err)
	}
	if outcome != dispatchOutcomeBackpressure || !d.backpressurePaused(time.Now()) {
		t.Fatalf("outcome = %v, paused = %v；pending 事件不得被当成毒事件", outcome, d.backpressurePaused(time.Now()))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unmet sqlmock expectations: %v", err)
	}
}

// 上次失败不是背压码（例如网络超时）⇒ 证据不足 ⇒ 不确认。
func TestDispatcher_PoisonDeferOn_NonBackpressureHistoryIsNotConfirmed(t *testing.T) {
	d, mock := newPoisonDispatcher(t, true)
	now := time.Now()
	d.noteSent(now)

	mock.ExpectBegin()
	mock.ExpectQuery(claimQueryPinned).WillReturnRows(poisonRow(7, "evt-net", 3, `Post "http://asm/events": context deadline exceeded`))
	mock.ExpectExec(markFailedQuery).
		WithArgs(4, unmarkedErrArg{}, sqlmock.AnyArg(), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	outcome, err := d.dispatchOne(context.Background())
	if err != nil {
		t.Fatalf("dispatchOne: %v", err)
	}
	if outcome != dispatchOutcomeBackpressure || !d.backpressurePaused(time.Now()) {
		t.Fatalf("outcome = %v, paused = %v；历史不是背压码时不得确认", outcome, d.backpressurePaused(time.Now()))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unmet sqlmock expectations: %v", err)
	}
}

// 回读失败 ⇒ 保守落回熔断（判不出就不延后），且不让这条事件的账漏记。
func TestDispatcher_PoisonDeferOn_ReadFailureFallsBackToPause(t *testing.T) {
	d, mock := newPoisonDispatcher(t, true)
	d.noteSent(time.Now())

	mock.ExpectBegin()
	mock.ExpectQuery(claimQueryPinned).WillReturnRows(poisonRow(7, "evt-poison", 500, asmBackpressureErr))
	mock.ExpectQuery(claimByPKQuery).WithArgs(int64(7)).WillReturnError(errors.New("boom"))
	mock.ExpectExec(markFailedQuery).
		WithArgs(501, unmarkedErrArg{}, sqlmock.AnyArg(), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	outcome, err := d.dispatchOne(context.Background())
	if err != nil {
		t.Fatalf("dispatchOne: %v", err)
	}
	if outcome != dispatchOutcomeBackpressure || !d.backpressurePaused(time.Now()) {
		t.Fatalf("outcome = %v, paused = %v；回读失败时必须保守落回熔断", outcome, d.backpressurePaused(time.Now()))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unmet sqlmock expectations: %v", err)
	}
}

// 批级契约：队头毒事件被延后之后，批**继续** claim 下一条并把它投出去 ——
// 这就是现网那 20 万条 pending 能重新流动的那一步。
func TestDispatcher_PoisonDeferredDoesNotStopBatch(t *testing.T) {
	var hits int
	d, mock := newPoisonDispatcherWithServer(t, true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if hits == 1 { // 队头毒事件：asm 拒收
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"code":"event_retryable","message":"event consumption will be retried"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":{"accepted":1,"duplicates":0,"failed":[]}}`))
	}))
	now := time.Now()
	d.noteSent(now.Add(-10 * time.Minute))

	mock.ExpectBegin()
	mock.ExpectQuery(claimQueryPinned).WillReturnRows(poisonRow(7, "evt-poison", 500, asmBackpressureErr))
	mock.ExpectQuery(claimByPKQuery).WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"last_attempt_at"}).AddRow(now.Add(-time.Hour)))
	mock.ExpectExec(markFailedQuery).
		WithArgs(501, poisonMarkedArg{1}, aroundNowPlus{span: time.Hour, slack: time.Minute}, int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	// 第二条：普通 pending —— 必须被 claim 并成功落账。
	mock.ExpectBegin()
	mock.ExpectQuery(claimQueryPinned).WillReturnRows(outboxRow(8, "evt-normal", 0))
	mock.ExpectExec(markSentQuery).WithArgs(int64(8)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	// 第三次 claim：队列空 ⇒ 批正常结束。
	mock.ExpectBegin()
	mock.ExpectQuery(claimQueryPinned).WillReturnRows(sqlmock.NewRows([]string{
		"id", "event_id", "event_type", "schema_version", "tenant_id",
		"aggregate_id", "aggregate_version", "occurred_at", "payload",
		"status", "attempts", "last_error", "next_retry_at",
	}))
	// 空claim 不提交：dispatchOne 直接返回 None，事务由 defer Rollback 收尾。
	mock.ExpectRollback()

	if err := d.dispatchBatch(context.Background()); err != nil {
		t.Fatalf("dispatchBatch: %v", err)
	}
	if hits != 2 {
		t.Errorf("asm 收到 %d 次请求，want 2（毒事件 1 次 + 被它挡住的普通事件 1 次）", hits)
	}
	if d.backpressurePaused(time.Now()) {
		t.Error("毒事件延后之后批不应触发循环级暂停")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("unmet sqlmock expectations（毒事件之后批必须继续）: %v", err)
	}
}
