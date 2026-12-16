package streaming

// limiter_degraded_attribution_gate_test.go —— 降级拒绝的**归因**门
// （2026-12-16 P0-1）。
//
// ★ 这道门钉的是「fail-closed 之后，账本与链路还说得清这是怎么回事」：
//
//	降级拒绝（限流后端 Redis 不可用 ⇒ 闸 fail-closed）**不是**这把 Key 超额
//	⇒ 成因码必须是 limiter_unavailable ⇒ 明细码必须是 gw_limiter_unavailable
//	⇒绝不能落回 rpm_limit / gw_rpm_exceeded。
//
// ★ 为什么这道门必须存在：
//   fail-closed 把「Redis 挂了」和「Key 超额」变成**同一个拒绝动作**
//   ⇒ 若共用成因码，运维会去调一把**根本没被限**的 Key 的限额
//   ⇒ 这与 2026-12-16 那笔「限流成因误归因修正」（68ac8e5897）要消除的
//   错误**同类** ⇒ ⇒ 必须有门钉住。
//
// ★ 门的三条腿各对应一个观测面：
//   ① 链路 reason（rate_limit_check事件里的 details.reason）；
//   ② 账本明细码（request_logs.failure_detail_code）；
//   ③ **正控**：没降级时仍必须是 rpm_limit / gw_rpm_exceeded
//   （否则这道门会变成「一律记 limiter_unavailable」的假绿）。

import (
	"context"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/authentication"
	"github.com/kaixuan/llm-gateway-go/ratelimit"
	dto "github.com/prometheus/client_model/go"
)

// degradedLimiter 是一个**已降级**的限流器替身：
// 它模拟 Redis 限流器在 fail-closed 时的行为（拒绝 + 报告降级态）。
type degradedLimiter struct {
	limiter ratelimit.RPMLimiter
}

func (l degradedLimiter) CheckRPM(int, int) bool { return false }

func (l degradedLimiter) RPMStatus(_ int, limit int) (int, int) { return limit, 0 }

func (l degradedLimiter) CheckTPM(int, int, int) bool { return false }

func (l degradedLimiter) Degraded() bool { return true }

// ── 门 1：降级拒绝的成因码必须是 limiter_unavailable（不是 rpm_limit）──
func TestRateLimitOutcome_DegradedRejectionIsNotRPMCause(t *testing.T) {
	ratelimit.EnableRateLimit()
	limit := 100
	keyInfo := &authentication.KeyInfo{ID: 9001, RateLimitRPM: &limit}

	outcome := checkGatewayRateLimit(context.Background(), keyInfo,
		degradedLimiter{limiter: ratelimit.NewSlidingWindowLimiter()}, nil, 0)

	if !outcome.Blocked {
		t.Fatal("★ 降级态下的拒绝必须是 Blocked")
	}
	if outcome.Reason != "limiter_unavailable" {
		t.Fatalf("★ 降级拒绝的成因码必须是 limiter_unavailable，★ 实际 %q（★ 若落成 rpm_limit，运维会去调一把根本没被限的 Key 的限额）", outcome.Reason)
	}
}

// ── 门 2：降级拒绝的账本明细码必须与「命中 RPM 上限」分开 ─────────────
func TestRateLimitDetailCode_DegradedHasItsOwnDetailCode(t *testing.T) {
	degraded := rateLimitOutcome{Blocked: true, Reason: "limiter_unavailable", Limit: 100}
	overQuota := rateLimitOutcome{Blocked: true, Reason: "rpm_limit", Limit: 100}

	dg := rateLimitDetailCode(degraded)
	og := rateLimitDetailCode(overQuota)

	if dg != "gw_limiter_unavailable" {
		t.Fatalf("★ 降级拒绝的明细码必须是 gw_limiter_unavailable，★ 实际 %q", dg)
	}
	if og != "gw_rpm_exceeded" {
		t.Fatalf("★ 命中 RPM 上限的明细码必须是 gw_rpm_exceeded，★ 实际 %q（★ 正控：这道门不能变成「一律记降级」）", og)
	}
	if dg == og {
		t.Fatal("★ 降级拒绝与命中上限必须落到不同明细码，★ 否则账本分不出两件事")
	}
}

// plainLimiter 是一个**只实现 RPMLimiter**（CheckRPM + RPMStatus）的替身：
// 它**不实现** RPMAdmission ⇒ 上层走的是 CheckRPM 闸（与 Redis 限流器在
// 聊天路径上的实际走向一致），也**不实现** DegradationState ⇒ 永远不会是降级态。
//
// ★ 为什么不用 ratelimit.NewSlidingWindowLimiter() 做正控：
// 进程内限流器**实现了** RPMAdmission ⇒ 上层会走分钟桶排队准入面
//
//	⇒ 超限请求会**排队等下一个分钟桶**（实测 12 秒）而不是立刻被拒
//	⇒ 那样测的就不是「CheckRPM 闸的成因码」了 ⇒ ⇒ 必须用这个轻量替身。
type plainLimiter struct {
	limit int
	used  int
}

func (l *plainLimiter) CheckRPM(int, int) bool {
	if l.used >= l.limit {
		return false
	}
	l.used++
	return true
}

func (l *plainLimiter) RPMStatus(_ int, limit int) (int, int) {
	remaining := limit - l.used
	if remaining < 0 {
		remaining = 0
	}
	return l.used, remaining
}

// ── 门 3（正控）：没降级时成因码仍是 rpm_limit ───────────────────────
//
// ★ 这条是门 1 的对照：没有它，一道「一律记 limiter_unavailable」的实现
//
//	也能通过门 1 ⇒ ⇒ 必须钉住正控。
func TestRateLimitOutcome_NormalRejectionKeepsRPMCause(t *testing.T) {
	ratelimit.EnableRateLimit()
	limit := 2
	keyInfo := &authentication.KeyInfo{ID: 9002, RateLimitRPM: &limit}

	rl := &plainLimiter{limit: limit}

	var last rateLimitOutcome
	for i := 0; i < limit+1; i++ {
		last = checkGatewayRateLimit(context.Background(), keyInfo, rl, nil, 0)
	}
	if !last.Blocked {
		t.Fatal("★ 超限请求必须被拒")
	}
	if last.Reason != "rpm_limit" {
		t.Fatalf("★ 未降级时成因码必须是 rpm_limit，★ 实际 %q", last.Reason)
	}
}

// ── 门 4：降级态下 TPM 闸也要单独归因 ───────────────────────────────
func TestRateLimitOutcome_DegradedTPMHasItsOwnCause(t *testing.T) {
	ratelimit.EnableRateLimit()
	rpm := 100
	tpm := 1000
	keyInfo := &authentication.KeyInfo{ID: 9003, RateLimitRPM: &rpm, RateLimitTPM: &tpm}

	outcome := checkGatewayRateLimit(context.Background(), keyInfo,
		degradedLimiter{limiter: ratelimit.NewSlidingWindowLimiter()}, nil, 500)

	if !outcome.Blocked {
		t.Fatal("★ 降级态下的 TPM 拒绝必须是 Blocked")
	}
	if outcome.Reason != "limiter_unavailable" {
		t.Fatalf("★ 降级的 TPM 拒绝成因码必须是 limiter_unavailable，★ 实际 %q", outcome.Reason)
	}
}

// ── 门 5：降级判定只认「能力接口」，不认具体类型 ────────────────────
//
// ★ limiterDegraded 用的是 ratelimit.DegradationState 能力接口 ⇒
//
//	进程内限流器（SlidingWindowLimiter）天然不实现它 ⇒ 不会被误判为降级。
func TestLimiterDegraded_NonImplementingLimiterIsNotDegraded(t *testing.T) {
	if limiterDegraded(ratelimit.NewSlidingWindowLimiter()) {
		t.Fatal("★ 进程内限流器不是降级态（★ 它没实现 DegradationState）")
	}
	if !limiterDegraded(degradedLimiter{limiter: ratelimit.NewSlidingWindowLimiter()}) {
		t.Fatal("★ 实现了 DegradationState 且报告降级的限流器必须被识别为降级")
	}
}

// ── 门 6：限流拒绝的指标标签能区分降级与超限 ───────────────────────
//
// ★ recordGatewayRateLimitRejection 按 reason 打标签 ⇒ 降级拒绝会以
//
//	limiter_unavailable 单列 ⇒ 监控上能看出「是后端挂了」而不是「配额打满」。
func TestRecordGatewayRateLimitRejection_SeparatesDegradedLabel(t *testing.T) {
	before := counterValue(t, "llm_gateway_rate_limit_rejections_total", "limiter_unavailable")
	recordGatewayRateLimitRejection(rateLimitOutcome{Blocked: true, Reason: "limiter_unavailable"})
	after := counterValue(t, "llm_gateway_rate_limit_rejections_total", "limiter_unavailable")
	if after != before+1 {
		t.Fatalf("★ 降级拒绝必须单列 limiter_unavailable 标签：before=%v after=%v", before, after)
	}
}

// counterValue 读取某个 prometheus counter 的当前值（按标签取值）。
func counterValue(t *testing.T, metricName, reason string) float64 {
	t.Helper()
	// ★ 用 CounterVec 自身的 Write（与既有 rate_limit_test.go 同款手法）
	//   ⇒ 读的是**该标签**的值，而不是全量 Collect 后再筛。
	var metric dto.Metric
	if err := gatewayRateLimitRejectionsTotal.WithLabelValues(reason).Write(&metric); err != nil {
		t.Fatalf("write metric: %v", err)
	}
	return metric.GetCounter().GetValue()
}

// ── 门 7：降级拒绝的重试提示要与「配额打满」不同 ──────────────────────
//
// ★ ResetSec 决定客户端的 Retry-After。降级拒绝的可恢复性取决于 Redis
//
//	恢复时间（秒级），而不是分钟窗口 ⇒ 给 60 秒会让客户端空等一个窗口。
func TestRateLimitOutcome_DegradedRetryAfterIsShort(t *testing.T) {
	ratelimit.EnableRateLimit()
	limit := 100
	keyInfo := &authentication.KeyInfo{ID: 9004, RateLimitRPM: &limit}

	outcome := checkGatewayRateLimit(context.Background(), keyInfo,
		degradedLimiter{limiter: ratelimit.NewSlidingWindowLimiter()}, nil, 0)

	if outcome.ResetSec <= 0 || outcome.ResetSec > 10 {
		t.Fatalf("★ 降级拒绝的 Retry-After 应当是秒级（后端恢复即可放行），★ 实际 %d 秒", outcome.ResetSec)
	}
	_ = time.Second
}
