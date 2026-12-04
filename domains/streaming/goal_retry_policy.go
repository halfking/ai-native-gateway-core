package streaming

import (
	"context"
	"time"
)

// GoalRetryPolicy is an immutable per-request retry policy resolved from
// tenant settings and cost-mode presets. It decouples the streaming layer
// from direct settings.Global access and provides a stable snapshot for
// the entire request lifecycle.
type GoalRetryPolicy struct {
	CostMode     string
	Enabled      bool
	MaxRetries   int
	TotalTimeout time.Duration
	BaseDelay    time.Duration
	MaxDelay     time.Duration
}

// GoalRetryPolicyResolver resolves tenant-scoped retry policy.
// Implementations should read from settings registry and apply cost-mode presets.
type GoalRetryPolicyResolver interface {
	ResolveGoalRetryPolicy(tenantID string) GoalRetryPolicy
}

// GoalRetryRecorder persists actual retry attempts to goal_sessions.retry_count.
// Implementations must be fail-open: persistence errors should not block requests.
type GoalRetryRecorder interface {
	AddRetryCount(ctx context.Context, tenantID, sessionID string, delta int) error
}

// defaultGoalRetryPolicy returns a safe fallback when resolver is unavailable.
// Matches settings spec defaults: minimal mode, 2 retries, 40s timeout.
func defaultGoalRetryPolicy() GoalRetryPolicy {
	return GoalRetryPolicy{
		CostMode:     "minimal",
		Enabled:      true,
		MaxRetries:   2,
		TotalTimeout: 40 * time.Second,
		BaseDelay:    100 * time.Millisecond,
		MaxDelay:     5 * time.Second,
	}
}

// TransientChatRetryPolicy 是普通流式 chat（非 Goal 会话）的**内建保守瞬态
// 重试档**（2026-12-03 211 在役取证轮交付）。
//
// 背景：goal retry 循环此前只对 Goal 会话启用（goalRetryActive 门），普通
// 流式请求遇上游瞬态失败（429 候选全耗尽 / 上游 200 后 0-chunk 断流——
// executor 已判 retryable=true）时，恢复通道为零：候选间 failover 耗尽后
// 终态错误直接抛给客户端（在役实录：goal_retry_exhausted 6 次、
// "all 5 candidates failed: 429"）。mux 层 streamretry 包装器因 pre-stream
// keepalive 已把 200 + SSE 注释 commit（errorRecorder.committed=true）而
// 对流式请求不触发，也救不了这一层。
//
// 语义合同：
//   - 只吃 isRetriableError 判真的瞬态类（network/timeout/upstream_down/
//     rate_limit/concurrent/circuit_open/model_not_found）；4xx 永久类照旧
//     立即呈现，不消耗退避预算；
//   - retryWriter.wrote（语义首帧已上线）后重试照旧被压制
//     （goal_retry_suppressed_after_stream_commit）——keepalive 注释不算
//     语义帧，是 retryCommitWriter 刻意不覆盖的形态；
//   - 有界：≤2 次、退避预算 40s（2026-12-05 批判式审计轮 N3 口径订正：
//     TotalTimeout 只约束「attempt 间退避等待 + attempt 前置取消检查」，
//     **不约束单次在飞的上游执行**——ExecParams 不携带 retryCtx，执行走
//     r.Context() 派生链 ⇒ 最坏耗时 = 40s + 最后一次完整执行时长，仍可能
//     突破客户端 50-60s 读超时。这是有意保守的取舍：给在飞执行设硬截止
//     属语义变更（会掐断慢上游的正常长流），需 owner 裁决后再做）；
//   - 不读租户设置、不受 cost_mode 影响——它是网关的基础恢复能力，
//     与 Goal 会话的租户可调策略是两回事。
func TransientChatRetryPolicy() GoalRetryPolicy {
	return GoalRetryPolicy{
		CostMode:     "transient",
		Enabled:      true,
		MaxRetries:   2,
		TotalTimeout: 40 * time.Second,
		BaseDelay:    1 * time.Second,
		MaxDelay:     8 * time.Second,
	}
}

// Normalize ensures policy values are safe and consistent.
// Clamps illegal values to safe bounds rather than failing the request.
//
// 注意：Enabled 的判读不在此处统一处理（零值未初始化 = false，会误伤未写 Enabled
// 的合法策略），改由调用方在使用前根据策略来源显式分支。handler 通过
// EffectiveMaxRetries() 收敛「Enabled=false ⇒ MaxRetries=0」的不变量。
func (p GoalRetryPolicy) Normalize() GoalRetryPolicy {
	if p.MaxRetries < 0 {
		p.MaxRetries = 0
	}
	if p.TotalTimeout <= 0 {
		p.TotalTimeout = 40 * time.Second
	}
	if p.BaseDelay <= 0 {
		p.BaseDelay = 100 * time.Millisecond
	}
	if p.MaxDelay < p.BaseDelay {
		p.MaxDelay = p.BaseDelay
	}
	return p
}

// EffectiveMaxRetries returns the MaxRetries actually used by the retry loop.
// 当 Enabled=false 时强制返回 0（仅一次执行），防止下游直接读取 MaxRetries
// 绕过关闭开关、跑满指数退避（2026-07-24 审计修复）。
func (p GoalRetryPolicy) EffectiveMaxRetries() int {
	if !p.Enabled {
		return 0
	}
	return p.MaxRetries
}
