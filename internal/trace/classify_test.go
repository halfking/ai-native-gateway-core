package trace

import "testing"

// TestClassifyFailureToStage_UpstreamVsGatewayRateLimit 钉住 2026-12-17 审计修正：
// 上游 429（rate_limit）与上游并发（concurrent）绝不能落到 rate_limit_check，
// 否则链路里会出现「限流闸事件 passed=true，但 failed_at_stage=rate_limit_check」
// 的自相矛盾（245 生产样本 eb0561ac500c438c4524036da780d403 实测）。
func TestClassifyFailureToStage_UpstreamVsGatewayRateLimit(t *testing.T) {
	cases := []struct {
		code string
		want Stage
	}{
		// 上游侧 429 / 并发 / 传输失败 → upstream_request
		{"rate_limit", StageUpstreamRequest},
		{"concurrent", StageUpstreamRequest},
		{"upstream_rate_limit", StageUpstreamRequest},
		{"transient", StageUpstreamRequest},
		{"timeout", StageUpstreamRequest},
		{"provider_error", StageUpstreamRequest},
		{"provider_circuit_open", StageUpstreamRequest},
		{"request_rejected", StageUpstreamRequest},
		// 网关自身限流闸 → rate_limit_check
		{"rate_limit_exceeded", StageRateLimit},
		{"tpm_limit_exceeded", StageRateLimit},
		{"concurrent_limit_exceeded", StageRateLimit},
		{"limiter_unavailable", StageRateLimit},
		// 未经过限流闸的早退拒绝 → 不冒充 rate_limit_check
		{"key_throttled", StageRequestComplete},
		{"budget_exhausted", StageRequestComplete},
		{"insufficient_credits", StageRequestComplete},
		{"tenant_budget_exceeded", StageRequestComplete},
		{"team_budget_exceeded", StageRequestComplete},
		// 路由零候选与会话不可用
		{"no_candidate", StageRouteResolve},
		{"invalid_model", StageRouteResolve},
		{"modality_mismatch", StageRouteResolve},
		{"session_unavailable", StageSessionLookup},
		{"session_forbidden", StageSessionLookup},
	}
	for _, tc := range cases {
		if got := ClassifyFailureToStage(tc.code); got != tc.want {
			t.Errorf("ClassifyFailureToStage(%q) = %q, want %q", tc.code, got, tc.want)
		}
	}
}
