package executors

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	ursmv2 "github.com/kaixuan/llm-gateway-go/domains/ursm/v2"
	ursmv2api "github.com/kaixuan/llm-gateway-go/domains/ursm/v2/api"
)

// 2026-12-22 full #3 根修（缺陷 3）：URSM v2 authoritative 读取瞬时失败曾被
// 当成「闸门关闭」⇒ Router 在 Redis 仍可 PING 时无法走 outage 兜底 ⇒ 返回零
// 候选 ⇒ 请求 503 concurrent。权威读取的 timeout 只有 50ms，150 clients 压测
// 下偶发一次超时（full #3: 14386 条请求里 1 条）就让整条请求失败。
//
// 修法边界：
//   - 只重试「读取失败」（Redis/传输/超时），永不重试「闸门显式关闭」
//     （Ready=true/false 读成功但值为 false / 键缺失）——刻意关闭的闸门仍然
//     fail-closed，安全边界不变（router_outage_test 的契约保持不变）。
//   - 有界：最多 3 次尝试，退避 20ms/40ms，单次预算 50/100/150ms；最坏新增
//     延迟约 360ms，且仅发生在原本会 503 的失败请求上。
//   - 重试耗尽后维持原有语义：先尝试 outage fallback（仅当 Redis 被证明不可达），
//     否则记录 fallback 并返回零候选。
//   - 指标把「闸门关闭」与「读取失败」分开，下一个可观测面能一眼归因。
const (
	ursmV2AuthReadMaxAttempts = 3
)

// ursmV2AuthoritativeReadTotal is the low-cardinality observability surface
// for the authoritative read path. Only anomalies are recorded (normal
// success is already counted by routing_state_source_total{source="authoritative"}).
//
//	phase ∈ {ready, filter}
//	event ∈ {retry, recovered, read_error, gate_closed, cancelled}
var ursmV2AuthoritativeReadTotal = promauto.NewCounterVec(
	prometheus.CounterOpts{
		Name: "llmgw_ursm_v2_authoritative_read_total",
		Help: "URSM v2 authoritative routing read anomalies by phase (ready|filter) and event (retry|recovered|read_error|gate_closed|cancelled).",
	},
	[]string{"phase", "event"},
)

func recordURSMV2AuthoritativeRead(phase, event string) {
	ursmV2AuthoritativeReadTotal.WithLabelValues(phase, event).Inc()
}

func ursmV2AuthReadAttemptTimeout(attempt int) time.Duration {
	switch attempt {
	case 0:
		return 50 * time.Millisecond
	case 1:
		return 100 * time.Millisecond
	default:
		return 150 * time.Millisecond
	}
}

func ursmV2AuthReadBackoff(attempt int) time.Duration {
	if attempt <= 0 {
		return 20 * time.Millisecond
	}
	return 40 * time.Millisecond
}

// isRetryableURSMV2ReadError reports whether an authoritative read error is a
// transient transport/Redis failure worth retrying. Deliberate gate closure
// is NOT an error (ReadyWithError returns (false, nil)); deterministic seed
// validation errors are not retried either.
func isRetryableURSMV2ReadError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "tenant_id is required") || strings.Contains(msg, "not ready") {
		return false
	}
	// Remaining manager-side read failures are Redis/timeout/transport
	// errors (pipeline read, mirror liveness ping, connection resets, EOF).
	return true
}

func sleepURSMV2ReadBackoff(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// readURSMV2ReadySnapshot reads the URSM v2 recovery gate with bounded retry
// on transient read errors. Returns false when the gate is explicitly closed
// OR when every read attempt failed; the caller's fail-closed handling is
// unchanged, but the two causes are now distinguishable via the metric.
func (r *Router) readURSMV2ReadySnapshot(requestCtx context.Context, requestID, canonical string) bool {
	var lastErr error
	for attempt := 0; attempt < ursmV2AuthReadMaxAttempts; attempt++ {
		if requestCtx.Err() != nil {
			recordURSMV2AuthoritativeRead("ready", "cancelled")
			return false
		}
		ctx, cancel := context.WithTimeout(requestCtx, ursmV2AuthReadAttemptTimeout(attempt))
		ready, err := r.URSMv2.ReadyWithError(ctx)
		cancel()
		if err == nil {
			if attempt > 0 {
				recordURSMV2AuthoritativeRead("ready", "recovered")
				slog.Warn("router: URSM v2 Ready read recovered after retry",
					"request_id", requestID, "model", canonical, "attempt", attempt+1)
			}
			if !ready {
				// Read succeeded and the gate value is false/missing: this is
				// a deliberate closure (or an unwarmed gate), never retried.
				recordURSMV2AuthoritativeRead("ready", "gate_closed")
			}
			return ready
		}
		lastErr = err
		if requestCtx.Err() != nil {
			break
		}
		if !isRetryableURSMV2ReadError(err) {
			break
		}
		if attempt+1 >= ursmV2AuthReadMaxAttempts {
			break
		}
		recordURSMV2AuthoritativeRead("ready", "retry")
		if !sleepURSMV2ReadBackoff(requestCtx, ursmV2AuthReadBackoff(attempt)) {
			break
		}
	}
	if requestCtx.Err() != nil {
		recordURSMV2AuthoritativeRead("ready", "cancelled")
		return false
	}
	recordURSMV2AuthoritativeRead("ready", "read_error")
	slog.Warn("router: URSM v2 Ready read failed after retries, treating recovery gate as not ready",
		"request_id", requestID, "model", canonical, "error", lastErr)
	return false
}

// filterAndScoreURSMV2Authoritative wraps FilterAndScoreReadyWithSource with
// bounded retry on transient failures (same budget/backoff as the Ready read).
func (r *Router) filterAndScoreURSMV2Authoritative(
	requestCtx context.Context,
	seeds []ursmv2.CandidateSeed,
	ready bool,
	requestID, canonical string,
) ([]ursmv2api.NodeView, error) {
	var lastErr error
	for attempt := 0; attempt < ursmV2AuthReadMaxAttempts; attempt++ {
		if requestCtx.Err() != nil {
			recordURSMV2AuthoritativeRead("filter", "cancelled")
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, requestCtx.Err()
		}
		ctx, cancel := context.WithTimeout(requestCtx, ursmV2AuthReadAttemptTimeout(attempt))
		views, _, err := r.URSMv2.FilterAndScoreReadyWithSource(ctx, seeds, ready)
		cancel()
		if err == nil {
			if attempt > 0 {
				recordURSMV2AuthoritativeRead("filter", "recovered")
				slog.Warn("router: URSM v2 authoritative filter read recovered after retry",
					"request_id", requestID, "model", canonical, "attempt", attempt+1, "seed_count", len(seeds))
			}
			return views, nil
		}
		lastErr = err
		if requestCtx.Err() != nil {
			break
		}
		if !isRetryableURSMV2ReadError(err) {
			break
		}
		if attempt+1 >= ursmV2AuthReadMaxAttempts {
			break
		}
		recordURSMV2AuthoritativeRead("filter", "retry")
		if !sleepURSMV2ReadBackoff(requestCtx, ursmV2AuthReadBackoff(attempt)) {
			break
		}
	}
	if requestCtx.Err() != nil {
		recordURSMV2AuthoritativeRead("filter", "cancelled")
	} else {
		recordURSMV2AuthoritativeRead("filter", "read_error")
	}
	return nil, lastErr
}
