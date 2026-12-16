// relay/rate_limit.go — unified gateway-layer API key rate limiting.
//
// 2026-06-15: extracted from handler.go / responses.go / messages.go to fix
// the three-endpoint inconsistency bug where /v1/responses and
// /v1/messages would skip RPM checks whenever the database row's
// rate_limit_rpm column was NULL, while /v1/chat/completions would fall
// back to tierDefaults — same key, different rules, depending on which
// endpoint the client hit.
//
// Behaviour contract (now identical across all three endpoints):
//
//	DB=NULL  → fall back to tier default (per authentication.EffectiveRPM)
//	DB=0     → explicit unlimited (CheckRPM treats limit<=0 as no cap)
//	DB=N>0   → cap at N RPM
package streaming

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/authentication" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/middleware"
	"github.com/kaixuan/llm-gateway-go/ratelimit"
)

// rateLimitOutcome is the structured result of a single gateway RPM check.
//
//	Skipped   — no keyInfo / limiter configured / internal key (caller continues)
//	Blocked   — exceeded the per-key RPM cap (caller MUST stop and write the response)
//	Otherwise — within cap; caller may proceed (Limit/Remaining populated for telemetry)
type rateLimitOutcome struct {
	Skipped   bool
	Blocked   bool // queue full or admission failed; caller writes the canonical error
	Limit     int
	Remaining int
	ResetSec  int
	Queue     ratelimit.AdmissionResult
	Reason    string
}

// checkGatewayRateLimit runs the single-source-of-truth RPM+TPM check used by
// the chat, responses and messages endpoints. It never writes to the
// response — callers compose headers + body themselves so each endpoint
// keeps its own response shape (OpenAI vs Anthropic vs Responses).
//
// 2026-11-15（限流统一按 key 轮）：接入 TPM 执法。estimatedTokens 由调用方
// 按入口估计传入（有 body 的生成面 = len(bodyBytes)/3.5 仓内惯例；读 body 前
// 就要挡住的面如 count_tokens、非 token 面传 0 ⇒ TPM 跳过）。语义：NULL/0
// 不执法（EffectiveTPM），正值按 60s 滑窗预检预记账（admission control 口径，
// 完成侧 token 不入账——登记于 EffectiveTPM）。Reason="tpm_limit" 走各面现有
// Blocked 渲染路径，形状自动统一。
//
// AUDIT-2 (2026-07-12): when rate_limit.enabled is OFF, the entire
// gateway RPM layer is bypassed (Skipped=true). This matches the user
// semantic "限流降级模块关闭时不限制 RPM"; only the upstream provider's
// own rate-limit (which the LLM gateway cannot control) still applies.
//
// The static data-plane key is a gateway admission key shared by frontend
// callers. It must not be treated as a tenant API-key quota, or aggregate
// frontend traffic exhausts one shared RPM window. AuthMiddleware creates the
// context marker only after constant-time static-key verification.
func checkGatewayRateLimit(ctx context.Context, keyInfo *authentication.KeyInfo, rl ratelimit.RPMLimiter, notify func(ratelimit.AdmissionResult), estimatedTokens int) rateLimitOutcome {
	outcome := admitGatewayRPM(ctx, keyInfo, rl, notify)
	if outcome.Skipped || outcome.Blocked {
		return outcome
	}
	// TPM（2026-11-15）：RPM 通过后的第二道按 key 配置闸。显式无限 RPM
	// （DB=0）不豁免 TPM——两列独立语义。仅在有估计值时执法（estimate=0
	// 的面不预记账，避免把「没法估」变成「无限」）。
	//
	// P3-12 (2026-11-16): TPM uses admission-control pre-accounting.
	// Tokens are deducted immediately on admission, NOT on completion.
	// No refunds are issued even if actual consumption < estimate.
	// Rationale: fail-fast (reject before LLM inference), simple concurrency model,
	// predictable load curve. Configure limit = 0.85 * measured_peak to absorb variance.
	// See docs/P3-12-TPM-preaccounting-design.md
	if estimatedTokens > 0 {
		if tpmLimit := keyInfo.EffectiveTPM(); tpmLimit > 0 {
			if tpmc, ok := rl.(ratelimit.TPMChecker); ok {
				if !tpmc.CheckTPM(keyInfo.ID, estimatedTokens, tpmLimit) {
					// ★ 2026-12-16 P0-1：同 RPM 闸 —— 降级拒绝单独归因
					//   （详见 admitGatewayRPM 里的同名注释）。
					reason := "tpm_limit"
					resetSec := 60
					if limiterDegraded(rl) {
						reason = "limiter_unavailable"
						resetSec = 5
					}
					return rateLimitOutcome{
						Blocked:   true,
						Limit:     tpmLimit,
						Remaining: 0,
						ResetSec:  resetSec,
						Reason:    reason,
					}
				}
			}
		}
	}
	return outcome
}

// TPMChecker 是支持 token 预算预检的限流器可选能力（SlidingWindowLimiter /
// RedisLimiter 均已实现，此前零调用方）。
var _ ratelimit.TPMChecker = (*ratelimit.SlidingWindowLimiter)(nil)

// limiterDegraded 报告限流器是否处于「后端存储不可用」的 fail-closed 态。
//
// ★ 2026-12-16 P0-1：Redis 限流器在 Redis 挂掉时**拒绝**而不是退回进程内
//
//	计数（进程内计数在 N 副本下把全局配额放大 N 倍）。但「拒绝」这个动作
//	 与「命中 RPM/TPM 上限」长得一模一样 ⇒ 若共用成因码，运维会去调一把
//	 **根本没被限**的 Key 的限额 ⇒ ⇒ 必须能单独归因。
//
// ★ 判据用**能力接口**（ratelimit.DegradationState）而不是具体类型 ⇒
//
//	限流包不反向依赖本包（避免 import 环）⇒ 单进程限流器
//	（SlidingWindowLimiter）天然不实现该接口 ⇒ 不会被误判为 degraded。
func limiterDegraded(rl ratelimit.RPMLimiter) bool {
	d, ok := rl.(ratelimit.DegradationState)
	if !ok {
		return false
	}
	return d.Degraded()
}

// admitGatewayRPM 是既有的 RPM 准入逻辑（原 checkGatewayRateLimit 函数体），
// 提取出来以便 TPM 作为第二道闸叠加。
func admitGatewayRPM(ctx context.Context, keyInfo *authentication.KeyInfo, rl ratelimit.RPMLimiter, notify func(ratelimit.AdmissionResult)) rateLimitOutcome {
	// AUDIT-2: 限流总开关关闭 → 整个 RPM 检查 no-op。
	if !ratelimit.IsRateLimitEnabled() {
		return rateLimitOutcome{Skipped: true}
	}
	if middleware.IsGlobalAuthPassed(ctx) {
		return rateLimitOutcome{Skipped: true}
	}
	if keyInfo == nil || rl == nil || keyInfo.IsInternal {
		return rateLimitOutcome{Skipped: true}
	}
	limit := keyInfo.EffectiveRPM()
	if limit <= 0 {
		// Explicit unlimited (DB=0). No headers, no check.
		return rateLimitOutcome{Limit: 0, Remaining: -1, ResetSec: 0}
	}
	if admission, ok := rl.(ratelimit.RPMAdmission); ok {
		// 2026-08-26: budget the queue wait. Queued requests used to wait up
		// to 2 minutes (maxMinuteBucketWait) while the request context only
		// carries the upstream timeout (LLM_GATEWAY_UPSTREAM_TIMEOUT=60s on
		// 154/245). Any queue wait longer than the remaining budget produced
		// a mid-flight "context canceled" 502 with no _request_logs row — the
		// kimi-k3 "always fails" incident. When the limiter supports
		// budgeted admission, reject fast with a 429 + Retry-After instead.
		maxQueueWait, hasDeadline := rateLimitQueueBudget(ctx)
		if hasDeadline && maxQueueWait <= 0 {
			// No usable budget left at all (deadline already within headroom).
			// Reject immediately rather than queue-then-cancel.
			return rateLimitOutcome{Blocked: true, Limit: limit, ResetSec: 1, Reason: "queue_budget_exceeded"}
		}
		if budgeted, ok := rl.(ratelimit.RPMBudgetedAdmission); ok && hasDeadline {
			result, err := budgeted.AdmitRPMWithBudget(ctx, keyInfo.ID, limit, maxQueueWait, notify)
			if err == nil {
				return rateLimitOutcome{Limit: limit, Remaining: result.Remaining, Queue: result}
			}
			if errors.Is(err, ratelimit.ErrQueueBudgetExceeded) {
				resetSec := result.EstimatedWaitSec
				if resetSec < 1 {
					resetSec = 1
				}
				return rateLimitOutcome{Blocked: true, Limit: limit, ResetSec: resetSec, Queue: result, Reason: "queue_budget_exceeded"}
			}
			if errors.Is(err, ratelimit.ErrMinuteBucketFull) {
				return rateLimitOutcome{Blocked: true, Limit: limit, ResetSec: 60, Queue: result, Reason: "queue_full"}
			}
			if errors.Is(err, ratelimit.ErrMinuteBucketWaitTimeout) {
				return rateLimitOutcome{Blocked: true, Limit: limit, ResetSec: 60, Queue: result, Reason: "bucket_timeout"}
			}
			return rateLimitOutcome{Blocked: true, Limit: limit, ResetSec: 1, Reason: "admission_error"}
		}
		if waiting, ok := rl.(ratelimit.RPMWaitingNotifier); ok {
			result, err := waiting.AdmitRPMWithWait(ctx, keyInfo.ID, limit, notify)
			if err == nil {
				return rateLimitOutcome{Limit: limit, Remaining: result.Remaining, Queue: result}
			}
			if errors.Is(err, ratelimit.ErrMinuteBucketWaitTimeout) {
				return rateLimitOutcome{Blocked: true, Limit: limit, ResetSec: 60, Queue: result, Reason: "bucket_timeout"}
			}
			if !errors.Is(err, ratelimit.ErrMinuteBucketFull) {
				return rateLimitOutcome{Blocked: true, Limit: limit, ResetSec: 1, Reason: "admission_error"}
			}
			return rateLimitOutcome{Blocked: true, Limit: limit, ResetSec: 60, Queue: result, Reason: "queue_full"}
		}
		result, err := admission.AdmitRPM(ctx, keyInfo.ID, limit)
		if err == nil {
			return rateLimitOutcome{Limit: limit, Remaining: result.Remaining, Queue: result}
		}
		if errors.Is(err, ratelimit.ErrMinuteBucketWaitTimeout) {
			return rateLimitOutcome{Blocked: true, Limit: limit, ResetSec: 60, Queue: result, Reason: "bucket_timeout"}
		}
		if !errors.Is(err, ratelimit.ErrMinuteBucketFull) {
			return rateLimitOutcome{Blocked: true, Limit: limit, ResetSec: 1, Reason: "admission_error"}
		}
		return rateLimitOutcome{Blocked: true, Limit: limit, ResetSec: 60, Queue: result, Reason: "queue_full"}
	}
	if !rl.CheckRPM(keyInfo.ID, limit) {
		_, remaining := rl.RPMStatus(keyInfo.ID, limit)
		if remaining < 0 {
			remaining = 0
		}
		// ★ 2026-12-16 P0-1：降级拒绝必须**单独归因**。
		//   Redis 限流器在 Redis 不可用时 fail-closed（拒绝）⇒ 这时
		//   「拒绝」不代表这把 Key 超额 ⇒ 若仍记成 rpm_limit，运维会去
		//   调一把根本没被限的 Key 的限额 ⇒ ⇒换成 limiter_unavailable。
		reason := "rpm_limit"
		resetSec := 60
		if limiterDegraded(rl) {
			reason = "limiter_unavailable"
			remaining = 0
			// ★ Retry-After 用**秒级**：降级拒绝的可恢复性取决于后端恢复
			//   （Redis 探活每 5 秒一次、恢复即自动放行）⇒ 给 60 秒会让
			//   客户端白等一个分钟窗口。
			resetSec = 5
		}
		return rateLimitOutcome{
			Blocked:   true,
			Limit:     limit,
			Remaining: remaining,
			ResetSec:  resetSec,
			Reason:    reason,
		}
	}
	return rateLimitOutcome{Limit: limit, Remaining: -1, ResetSec: 0}
}

// queueBudgetHeadroom is the minimum time that must remain for the request
// to reach upstream after rate-limit admission. Queueing beyond this always
// ends in "context canceled" mid-flight, so it is never a useful wait.
const queueBudgetHeadroom = 5 * time.Second

// rateLimitQueueBudget derives how long a request may sit in the RPM queue:
// the request context's remaining deadline minus a fixed headroom reserved
// for the actual upstream call. A context without a deadline (background
// callers, tests) means "no budget" → 0 → legacy unlimited queueing.
// rateLimitQueueBudget returns the maximum time a request may sit in the
// RPM queue and whether the context carries a deadline. No deadline means
// "no budget" → hasDeadline=false and callers fall back to legacy queuing.
func rateLimitQueueBudget(ctx context.Context) (maxWait time.Duration, hasDeadline bool) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return 0, false
	}
	return time.Until(deadline) - queueBudgetHeadroom, true
}

func rateLimitOutcomeKind(o rateLimitOutcome) string {
	if o.Skipped {
		return "skipped"
	}
	if o.Blocked {
		return "blocked"
	}
	return "passed"
}

// rateLimitDetailCode 把限流闸的**成因**映射到 request_logs.failure_detail_code。
//
// ★ 为什么要分型（2026-11-17 节点状态漂移审计 D-new）：网关的限流闸有**两道**——
// 请求数闸（RPM）与 token 预算闸（TPM）——两者的 error_kind 同为
// "rate_limit_exceeded"，于是明细码被 mapGatewayErrorToDetail **压成同一个**
// "gw_rpm_exceeded"。
//
// ★ 211 真库实测（11-14~11-16，489 笔）：被拒时刻该 key 的滚动 60 秒请求数
// 中位数 4~14、**最小 2**，而这两把 key 的 rate_limit_rpm = 120 ⇒ 撞的**不是**
// 请求数闸（真因是 token 预算闸）；但库里两者不可区分 ⇒ 运维会去提 RPM 配额
// （对 token 闸完全无效），这是「请求不稳定」被误判成「上游不行」的一个来源。
//
// ★ 词表单一事实源不变：覆盖值全部由 mapGatewayErrorToDetail 产出 ⇒
// "gw_tpm_exceeded" 这一臂（与前端标签 requests.gwErrorKind.gw_tpm_exceeded）
// 都是**既有的**，本次只是接线，不是新增词表。
func rateLimitDetailCode(o rateLimitOutcome) string {
	switch o.Reason {
	case "tpm_limit":
		return mapGatewayErrorToDetail("tpm_limit_exceeded")
	case "limiter_unavailable":
		// ★ 2026-12-16 P0-1：降级拒绝（限流后端 Redis 不可用 ⇒ fail-closed）
		//   **不是**这把 Key 超额 ⇒ 必须有自己的明细码 ⇒ 否则会落到
		//   default 臂（gw_rpm_exceeded）⇒ 运维会去调一把根本没被限的 Key
		//   的限额 ⇒ 与 2026-12-16「限流成因误归因修正」要消除的错误同类。
		return mapGatewayErrorToDetail("limiter_unavailable")
	default:
		return mapGatewayErrorToDetail("rate_limit_exceeded")
	}
}

// applicable. Always writes Retry-After when the request was blocked.
//
// Header semantics follow RFC draft-ietf-httpapi-ratelimit-headers:
//   - X-RateLimit-Limit      : per-minute cap (omitted when unlimited)
//   - X-RateLimit-Remaining  : remaining requests in the current window
//   - X-RateLimit-Reset      : Unix epoch seconds when the window resets
//   - Retry-After            : seconds the client should wait before retrying
func writeRateLimitHeaders(w http.ResponseWriter, o rateLimitOutcome) {
	if o.Blocked {
		// For credential self-checks this is the worker's shared gateway API
		// key, not a provider credential. Mark local admission rejections so
		// the worker can apply a shared cooldown without guessing from HTTP 429.
		w.Header().Set(ratelimit.GatewayRateLimitScopeHeader, ratelimit.GatewayRateLimitScopeSharedKey)
	}
	if o.Limit > 0 {
		w.Header().Set("X-RateLimit-Limit", fmt.Sprintf("%d", o.Limit))
		if o.Remaining >= 0 {
			w.Header().Set("X-RateLimit-Remaining", fmt.Sprintf("%d", o.Remaining))
		}
		if o.ResetSec > 0 {
			w.Header().Set("X-RateLimit-Reset",
				fmt.Sprintf("%d", time.Now().Add(time.Duration(o.ResetSec)*time.Second).Unix()))
		}
	}
	if o.Blocked && o.ResetSec > 0 {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", o.ResetSec))
	}
	if o.Queue.Limit > 0 {
		w.Header().Set("X-RateLimit-Queue-Limit", fmt.Sprintf("%d", o.Queue.Limit))
		w.Header().Set("X-RateLimit-Queue-Remaining", fmt.Sprintf("%d", o.Queue.QueueRemaining))
		if o.Queue.Position > 0 {
			w.Header().Set("X-RateLimit-Queue-Position", fmt.Sprintf("%d", o.Queue.Position))
		}
	}
}

func notifyRateLimitWait(w http.ResponseWriter, stream bool) func(ratelimit.AdmissionResult) {
	if !stream {
		return nil
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil
	}
	return func(result ratelimit.AdmissionResult) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		fmt.Fprintf(w, "event: rate_limit_waiting\ndata: %s\n\n", fmt.Sprintf(`{"type":"rate_limit_waiting","message":"rate limited; waiting for next time bucket","position":%d}`, result.Position))
		flusher.Flush()
	}
}
