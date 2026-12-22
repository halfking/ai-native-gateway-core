// 2026-12-22 full #3 缺陷根修测试：URSM v2 authoritative 读取的瞬时失败
// 必须有界重试并恢复；「闸门显式关闭」不得重试（fail-closed 安全边界不变）；
// 重试耗尽后仍然返回零候选并记录读失败指标（与闸门关闭可区分）。
package executors

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/redis/go-redis/v9"

	ursmv2 "github.com/kaixuan/llm-gateway-go/domains/ursm/v2"
	"github.com/kaixuan/llm-gateway-go/domains/ursm/v2/api"
	"github.com/kaixuan/llm-gateway-go/domains/ursm/v2/statesource"
	"github.com/kaixuan/llm-gateway-go/provider"
)

const testURSMReadyKey = "ursm:v2:meta:ready"

// transientURSMReadFailHook injects transient Redis failures into the real
// router decision path without touching miniredis state: failReadyKeyGets
// fails the next N GETs of the ready key, failPipelines fails the next N
// pipeline executions.
type transientURSMReadFailHook struct {
	failReadyKeyGets int
	failPipelines    int

	readyKeyGets  int
	pipelineCalls int
}

func (h *transientURSMReadFailHook) DialHook(next redis.DialHook) redis.DialHook {
	return next
}

func (h *transientURSMReadFailHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if strings.EqualFold(cmd.Name(), "get") && len(cmd.Args()) > 1 {
			if key, ok := cmd.Args()[1].(string); ok && key == testURSMReadyKey {
				h.readyKeyGets++
				if h.failReadyKeyGets > 0 {
					h.failReadyKeyGets--
					return context.DeadlineExceeded
				}
			}
		}
		return next(ctx, cmd)
	}
}

func (h *transientURSMReadFailHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		// Only count/fail URSM node-read pipelines (TYPE/HGETALL from
		// SafeHGetAllPipeline); skip go-redis connection handshake pipelines
		// (CLIENT SETINFO) which share the same hook.
		isNodeRead := false
		for _, cmd := range cmds {
			switch strings.ToLower(cmd.Name()) {
			case "type", "hgetall", "hmget":
				isNodeRead = true
			}
		}
		if !isNodeRead {
			return next(ctx, cmds)
		}
		h.pipelineCalls++
		if h.failPipelines > 0 {
			h.failPipelines--
			return context.DeadlineExceeded
		}
		return next(ctx, cmds)
	}
}

func buildV2ManagerWithHook(t *testing.T, hook redis.Hook) (*ursmv2.Manager, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	if hook != nil {
		rdb.AddHook(hook)
	}
	cfg := ursmv2.DefaultConfig()
	cfg.Mode = api.ModeAuthoritative
	cfg.LRUMirrorSize = 100
	cfg.LRUMirrorSoftTTL = 30 * time.Second
	mgr := ursmv2.New(ursmv2.Dependencies{Redis: rdb, Config: cfg})
	if err := mgr.SetReady(context.Background(), true); err != nil {
		t.Fatalf("set ready: %v", err)
	}
	return mgr, mr
}

func ursmReadMetricDelta(before float64, phase, event string) float64 {
	return testutil.ToFloat64(ursmV2AuthoritativeReadTotal.WithLabelValues(phase, event)) - before
}

// TestPlanCandidates_AuthoritativeReadyTransientError_RetriesAndServes:
// one transient Ready-read failure must be retried and the request must be
// served authoritatively (not 503 / fallback).
func TestPlanCandidates_AuthoritativeReadyTransientError_RetriesAndServes(t *testing.T) {
	statesource.ResetForTest()
	hook := &transientURSMReadFailHook{failReadyKeyGets: 1}
	mgr, mr := buildV2ManagerWithHook(t, hook)
	seedV2Node(t, mr, 1, "m", 1, true)
	seedV2Node(t, mr, 2, "m", 1, true)

	r := NewRouter(nil, nil)
	r.URSMv2 = mgr

	retryBefore := testutil.ToFloat64(ursmV2AuthoritativeReadTotal.WithLabelValues("ready", "retry"))
	recoveredBefore := testutil.ToFloat64(ursmV2AuthoritativeReadTotal.WithLabelValues("ready", "recovered"))
	readErrBefore := testutil.ToFloat64(ursmV2AuthoritativeReadTotal.WithLabelValues("ready", "read_error"))

	got := r.PlanCandidatesWithContext(
		context.Background(), candidateSet(), nil, &provider.Policy{}, nil, "t", "m", "req-ready-transient",
	)
	if len(got) == 0 {
		t.Fatal("transient Ready read failure must be retried and served, got zero candidates")
	}
	if hook.readyKeyGets != 2 {
		t.Fatalf("ready key GETs = %d, want 2 (one failed + one retried success)", hook.readyKeyGets)
	}
	snap := statesource.Snapshot()
	if snap[statesource.StateSourceAuthoritative] != 1 {
		t.Fatalf("authoritative count = %d, want 1; snapshot = %+v", snap[statesource.StateSourceAuthoritative], snap)
	}
	if snap[statesource.StateSourceFallback] != 0 {
		t.Fatalf("fallback count = %d, want 0; snapshot = %+v", snap[statesource.StateSourceFallback], snap)
	}
	if d := ursmReadMetricDelta(retryBefore, "ready", "retry"); d != 1 {
		t.Fatalf("ready retry metric delta = %v, want 1", d)
	}
	if d := ursmReadMetricDelta(recoveredBefore, "ready", "recovered"); d != 1 {
		t.Fatalf("ready recovered metric delta = %v, want 1", d)
	}
	if d := ursmReadMetricDelta(readErrBefore, "ready", "read_error"); d != 0 {
		t.Fatalf("ready read_error metric delta = %v, want 0", d)
	}
}

// TestPlanCandidates_AuthoritativeReadyTransientErrorExhausted_StaysFailClosed:
// persistent Ready-read failures retry exactly maxAttempts times, then keep
// the fail-closed contract (zero candidates, fallback source) and record the
// read_error metric.
func TestPlanCandidates_AuthoritativeReadyTransientErrorExhausted_StaysFailClosed(t *testing.T) {
	statesource.ResetForTest()
	hook := &transientURSMReadFailHook{failReadyKeyGets: 99}
	mgr, mr := buildV2ManagerWithHook(t, hook)
	seedV2Node(t, mr, 1, "m", 1, true)
	seedV2Node(t, mr, 2, "m", 1, true)

	r := NewRouter(nil, nil)
	r.URSMv2 = mgr

	retryBefore := testutil.ToFloat64(ursmV2AuthoritativeReadTotal.WithLabelValues("ready", "retry"))
	readErrBefore := testutil.ToFloat64(ursmV2AuthoritativeReadTotal.WithLabelValues("ready", "read_error"))

	got := r.PlanCandidatesWithContext(
		context.Background(), candidateSet(), nil, &provider.Policy{}, nil, "t", "m", "req-ready-exhausted",
	)
	if len(got) != 0 {
		t.Fatalf("exhausted Ready read failures must stay fail-closed, got %+v", got)
	}
	if hook.readyKeyGets != ursmV2AuthReadMaxAttempts {
		t.Fatalf("ready key GETs = %d, want bounded %d", hook.readyKeyGets, ursmV2AuthReadMaxAttempts)
	}
	snap := statesource.Snapshot()
	if snap[statesource.StateSourceFallback] != 1 {
		t.Fatalf("fallback count = %d, want 1; snapshot = %+v", snap[statesource.StateSourceFallback], snap)
	}
	if d := ursmReadMetricDelta(retryBefore, "ready", "retry"); d != float64(ursmV2AuthReadMaxAttempts-1) {
		t.Fatalf("ready retry metric delta = %v, want %d", d, ursmV2AuthReadMaxAttempts-1)
	}
	if d := ursmReadMetricDelta(readErrBefore, "ready", "read_error"); d != 1 {
		t.Fatalf("ready read_error metric delta = %v, want 1", d)
	}
}

// TestPlanCandidates_AuthoritativeGateClosed_DoesNotRetry: a successful read
// returning ready=false is a deliberate gate closure — never retried, and
// recorded as gate_closed (distinct from read_error).
func TestPlanCandidates_AuthoritativeGateClosed_DoesNotRetry(t *testing.T) {
	statesource.ResetForTest()
	hook := &transientURSMReadFailHook{}
	mgr, mr := buildV2ManagerWithHook(t, hook)
	seedV2Node(t, mr, 1, "m", 1, true)
	seedV2Node(t, mr, 2, "m", 1, true)
	if err := mgr.SetReady(context.Background(), false); err != nil {
		t.Fatalf("close gate: %v", err)
	}

	r := NewRouter(nil, nil)
	r.URSMv2 = mgr

	retryBefore := testutil.ToFloat64(ursmV2AuthoritativeReadTotal.WithLabelValues("ready", "retry"))
	closedBefore := testutil.ToFloat64(ursmV2AuthoritativeReadTotal.WithLabelValues("ready", "gate_closed"))
	readErrBefore := testutil.ToFloat64(ursmV2AuthoritativeReadTotal.WithLabelValues("ready", "read_error"))

	got := r.PlanCandidatesWithContext(
		context.Background(), candidateSet(), nil, &provider.Policy{}, nil, "t", "m", "req-gate-closed",
	)
	if len(got) != 0 {
		t.Fatalf("closed gate must stay fail-closed, got %+v", got)
	}
	if hook.readyKeyGets != 1 {
		t.Fatalf("ready key GETs = %d, want 1 (no retry on explicit gate closure)", hook.readyKeyGets)
	}
	if d := ursmReadMetricDelta(retryBefore, "ready", "retry"); d != 0 {
		t.Fatalf("ready retry metric delta = %v, want 0", d)
	}
	if d := ursmReadMetricDelta(closedBefore, "ready", "gate_closed"); d != 1 {
		t.Fatalf("ready gate_closed metric delta = %v, want 1", d)
	}
	if d := ursmReadMetricDelta(readErrBefore, "ready", "read_error"); d != 0 {
		t.Fatalf("ready read_error metric delta = %v, want 0", d)
	}
}

// TestPlanCandidates_AuthoritativeFilterTransientError_RetriesAndServes:
// one transient FilterAndScore pipeline failure must be retried and the
// request served authoritatively.
func TestPlanCandidates_AuthoritativeFilterTransientError_RetriesAndServes(t *testing.T) {
	statesource.ResetForTest()
	hook := &transientURSMReadFailHook{failPipelines: 1}
	mgr, mr := buildV2ManagerWithHook(t, hook)
	seedV2Node(t, mr, 1, "m", 1, true)
	seedV2Node(t, mr, 2, "m", 1, true)

	r := NewRouter(nil, nil)
	r.URSMv2 = mgr

	retryBefore := testutil.ToFloat64(ursmV2AuthoritativeReadTotal.WithLabelValues("filter", "retry"))
	recoveredBefore := testutil.ToFloat64(ursmV2AuthoritativeReadTotal.WithLabelValues("filter", "recovered"))
	readErrBefore := testutil.ToFloat64(ursmV2AuthoritativeReadTotal.WithLabelValues("filter", "read_error"))

	got := r.PlanCandidatesWithContext(
		context.Background(), candidateSet(), nil, &provider.Policy{}, nil, "t", "m", "req-filter-transient",
	)
	if len(got) == 0 {
		t.Fatal("transient filter read failure must be retried and served, got zero candidates")
	}
	if hook.readyKeyGets != 1 {
		t.Fatalf("ready key GETs = %d, want 1", hook.readyKeyGets)
	}
	if hook.pipelineCalls < 2 {
		t.Fatalf("pipeline calls = %d, want >= 2 (one failed + retried reads)", hook.pipelineCalls)
	}
	snap := statesource.Snapshot()
	if snap[statesource.StateSourceAuthoritative] != 1 {
		t.Fatalf("authoritative count = %d, want 1; snapshot = %+v", snap[statesource.StateSourceAuthoritative], snap)
	}
	if snap[statesource.StateSourceFallback] != 0 {
		t.Fatalf("fallback count = %d, want 0; snapshot = %+v", snap[statesource.StateSourceFallback], snap)
	}
	if d := ursmReadMetricDelta(retryBefore, "filter", "retry"); d != 1 {
		t.Fatalf("filter retry metric delta = %v, want 1", d)
	}
	if d := ursmReadMetricDelta(recoveredBefore, "filter", "recovered"); d != 1 {
		t.Fatalf("filter recovered metric delta = %v, want 1", d)
	}
	if d := ursmReadMetricDelta(readErrBefore, "filter", "read_error"); d != 0 {
		t.Fatalf("filter read_error metric delta = %v, want 0", d)
	}
}

// TestPlanCandidates_AuthoritativeFilterTransientErrorExhausted_StaysFailClosed:
// persistent filter failures retry exactly maxAttempts times, then keep the
// fail-closed contract and record read_error.
func TestPlanCandidates_AuthoritativeFilterTransientErrorExhausted_StaysFailClosed(t *testing.T) {
	statesource.ResetForTest()
	hook := &transientURSMReadFailHook{failPipelines: 99}
	mgr, mr := buildV2ManagerWithHook(t, hook)
	seedV2Node(t, mr, 1, "m", 1, true)
	seedV2Node(t, mr, 2, "m", 1, true)

	r := NewRouter(nil, nil)
	r.URSMv2 = mgr

	retryBefore := testutil.ToFloat64(ursmV2AuthoritativeReadTotal.WithLabelValues("filter", "retry"))
	readErrBefore := testutil.ToFloat64(ursmV2AuthoritativeReadTotal.WithLabelValues("filter", "read_error"))

	got := r.PlanCandidatesWithContext(
		context.Background(), candidateSet(), nil, &provider.Policy{}, nil, "t", "m", "req-filter-exhausted",
	)
	if len(got) != 0 {
		t.Fatalf("exhausted filter read failures must stay fail-closed, got %+v", got)
	}
	if hook.pipelineCalls != ursmV2AuthReadMaxAttempts {
		t.Fatalf("pipeline calls = %d, want bounded %d", hook.pipelineCalls, ursmV2AuthReadMaxAttempts)
	}
	snap := statesource.Snapshot()
	if snap[statesource.StateSourceFallback] != 1 {
		t.Fatalf("fallback count = %d, want 1; snapshot = %+v", snap[statesource.StateSourceFallback], snap)
	}
	if snap[statesource.StateSourceAuthoritative] != 0 {
		t.Fatalf("authoritative count = %d, want 0; snapshot = %+v", snap[statesource.StateSourceAuthoritative], snap)
	}
	if d := ursmReadMetricDelta(retryBefore, "filter", "retry"); d != float64(ursmV2AuthReadMaxAttempts-1) {
		t.Fatalf("filter retry metric delta = %v, want %d", d, ursmV2AuthReadMaxAttempts-1)
	}
	if d := ursmReadMetricDelta(readErrBefore, "filter", "read_error"); d != 1 {
		t.Fatalf("filter read_error metric delta = %v, want 1", d)
	}
}

// TestIsRetryableURSMV2ReadError pins the retry classifier: transient errors
// retry, deterministic validation errors do not.
func TestIsRetryableURSMV2ReadError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"deadline", context.DeadlineExceeded, true},
		{"canceled", context.Canceled, false},
		{"wrapped deadline", wrappedErr{context.DeadlineExceeded}, true},
		{"tenant validation", errString("ursm.v2: tenant_id is required"), false},
		{"not ready", errString("ursm.v2: not ready"), false},
		{"redis pipeline timeout", errString("ursm.v2: pipeline: context deadline exceeded"), true},
	}
	for _, tc := range cases {
		if got := isRetryableURSMV2ReadError(tc.err); got != tc.want {
			t.Errorf("%s: isRetryableURSMV2ReadError(%v) = %v, want %v", tc.name, tc.err, got, tc.want)
		}
	}
}

type errString string

func (e errString) Error() string { return string(e) }

type wrappedErr struct{ err error }

func (w wrappedErr) Error() string { return "wrapped: " + w.err.Error() }
func (w wrappedErr) Unwrap() error { return w.err }
