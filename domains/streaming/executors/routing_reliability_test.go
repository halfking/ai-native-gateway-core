package executors

// routing_reliability_test.go — 异常处理与路由可靠性矩阵（2026-12-22）。
//
// 目标原则：上游不稳定（余额用尽 / 临时错误 / 永久停止 / 并发限制）时，
// 路由记忆请求最初的模型与节点，按请求设定自动路由到可用节点或可用模型，
// 原节点/模型恢复后自动切回。
//
// 本文件钉住「错误类型 → 致命判定 / 归责 / 节点健康档位 / 瞬时抑制码」
// 的跨层一致性：每一层（sticky 保持、nodehealth 降级、breaker 冷却、探针
// 调度、dispatch 重试/切换）都依赖同一套分类，任何一处分叉都会让恢复后
// 切回或故障转移静默失效。

import (
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/nodehealth"
	"github.com/kaixuan/llm-gateway-go/errorsx"
)

func TestRoutingReliabilityErrorClassificationMatrix(t *testing.T) {
	type want struct {
		fatal       bool
		requestSide bool
		nodeHealth  nodehealth.ErrorKind
		penalty     errorsx.PenaltyTarget
		suppress    string
		suppressed  bool
	}
	cases := []struct {
		kind errorsx.ErrorKind
		want want
	}{
		{errorsx.KindTimeout, want{fatal: false, nodeHealth: nodehealth.ErrorKindTimeout, penalty: errorsx.PenaltyBinding, suppress: "timeout", suppressed: true}},
		{errorsx.KindNetwork, want{fatal: false, nodeHealth: nodehealth.ErrorKindNetwork, penalty: errorsx.PenaltyBinding, suppress: "network", suppressed: true}},
		{errorsx.KindStreamTimeout, want{fatal: false, nodeHealth: nodehealth.ErrorKindTimeout, penalty: errorsx.PenaltyBinding, suppress: "timeout", suppressed: true}},
		{errorsx.KindTransient, want{fatal: false, nodeHealth: nodehealth.ErrorKindUpstream, penalty: errorsx.PenaltyBinding, suppress: "http_5xx", suppressed: true}},
		{errorsx.KindRateLimit, want{fatal: false, nodeHealth: nodehealth.ErrorKindRateLimit, penalty: errorsx.PenaltyBinding, suppress: "http_429", suppressed: true}},
		{errorsx.KindConcurrent, want{fatal: false, nodeHealth: nodehealth.ErrorKindRateLimit, penalty: errorsx.PenaltyBinding, suppress: "concurrent", suppressed: true}},
		{errorsx.KindUpstreamDown, want{fatal: false, nodeHealth: nodehealth.ErrorKindUpstream, penalty: errorsx.PenaltyProvider, suppress: "upstream_down", suppressed: true}},
		{errorsx.KindUpstreamOverloaded, want{fatal: false, nodeHealth: nodehealth.ErrorKindUpstream, penalty: errorsx.PenaltyBinding, suppress: "upstream_down", suppressed: true}},
		{errorsx.KindEmptyResponse, want{fatal: false, nodeHealth: nodehealth.ErrorKindEmptyResponse, penalty: errorsx.PenaltyBinding}},
		{errorsx.KindNoAvailableChannel, want{fatal: false, nodeHealth: nodehealth.ErrorKindNoAvailableChannel, penalty: errorsx.PenaltyBinding}},
		{errorsx.KindModelNotFound, want{fatal: false, nodeHealth: nodehealth.ErrorKindModelBinding, penalty: errorsx.PenaltyBinding}},
		{errorsx.KindModelDeprecated, want{fatal: false, nodeHealth: nodehealth.ErrorKindModelBinding, penalty: errorsx.PenaltyBinding}},
		{errorsx.KindModelUnavailable, want{fatal: false, nodeHealth: nodehealth.ErrorKindModelUnavailable, penalty: errorsx.PenaltyBinding}},
		{errorsx.KindAuth, want{fatal: true, nodeHealth: nodehealth.ErrorKindAuth, penalty: errorsx.PenaltyCredential}},
		{errorsx.KindAuthRevoked, want{fatal: true, nodeHealth: nodehealth.ErrorKindAuth, penalty: errorsx.PenaltyCredential}},
		{errorsx.KindQuota, want{fatal: true, nodeHealth: nodehealth.ErrorKindQuota, penalty: errorsx.PenaltyCredential}},
		{errorsx.KindQuotaPeriodic, want{fatal: true, nodeHealth: nodehealth.ErrorKindQuota, penalty: errorsx.PenaltyCredential}},
		{errorsx.KindQuotaBalance, want{fatal: true, nodeHealth: nodehealth.ErrorKindQuota, penalty: errorsx.PenaltyCredential}},
		{errorsx.KindQuotaPermanent, want{fatal: true, nodeHealth: nodehealth.ErrorKindQuota, penalty: errorsx.PenaltyCredential}},
		{errorsx.KindRequestRejected, want{fatal: false, requestSide: true, nodeHealth: nodehealth.ErrorKindRequest, penalty: errorsx.PenaltyNone}},
		{errorsx.KindRateLimitObserved, want{fatal: false, requestSide: true, nodeHealth: nodehealth.ErrorKindRequest, penalty: errorsx.PenaltyNone}},
		{errorsx.KindClientBug, want{fatal: false, requestSide: true, nodeHealth: nodehealth.ErrorKindRequest, penalty: errorsx.PenaltyNone}},
		{errorsx.KindContextLength, want{fatal: false, nodeHealth: nodehealth.ErrorKindRequest, penalty: errorsx.PenaltyNone}},
	}
	for _, tc := range cases {
		t.Run(string(tc.kind), func(t *testing.T) {
			if got := errorsx.IsCredentialFatal(tc.kind); got != tc.want.fatal {
				t.Errorf("IsCredentialFatal(%s)=%v want %v", tc.kind, got, tc.want.fatal)
			}
			if got := errorsx.IsRequestSideError(tc.kind); got != tc.want.requestSide {
				t.Errorf("IsRequestSideError(%s)=%v want %v", tc.kind, got, tc.want.requestSide)
			}
			if got := nodeHealthErrorKind(tc.kind); got != tc.want.nodeHealth {
				t.Errorf("nodeHealthErrorKind(%s)=%s want %s", tc.kind, got, tc.want.nodeHealth)
			}
			if got := errorsx.PenaltyOf(tc.kind).Target; got != tc.want.penalty {
				t.Errorf("PenaltyOf(%s).Target=%s want %s", tc.kind, got, tc.want.penalty)
			}
			code, ok := transientSuppressErrorCode(tc.kind)
			if ok != tc.want.suppressed || code != tc.want.suppress {
				t.Errorf("transientSuppressErrorCode(%s)=(%q,%v) want (%q,%v)",
					tc.kind, code, ok, tc.want.suppress, tc.want.suppressed)
			}
			// 请求侧错误（且非 client bug / context length）映射到
			// nodehealth.ErrorKindRequest ⇒ reducer effectsFor 返回 nil
			// ⇒ 不写任何共享节点状态。
			if tc.want.requestSide && tc.want.nodeHealth != nodehealth.ErrorKindRequest {
				t.Errorf("request-side kind %s mapped to %s, want ErrorKindRequest", tc.kind, tc.want.nodeHealth)
			}
		})
	}
}

// TestRoutingReliabilityFatalKindSetIsClosed 钉住「凭据致命」闭集：
// 这些 kind 在 dispatch 不重试同节点（直接切兄弟），并且 sticky 绑定
// 仍保持原节点记忆（恢复后切回）。
func TestRoutingReliabilityFatalKindSetIsClosed(t *testing.T) {
	wantFatal := map[errorsx.ErrorKind]bool{
		errorsx.KindAuth:           true,
		errorsx.KindAuthRevoked:    true,
		errorsx.KindQuota:          true,
		errorsx.KindQuotaPeriodic:  true,
		errorsx.KindQuotaBalance:   true,
		errorsx.KindQuotaPermanent: true,
	}
	nonFatal := []errorsx.ErrorKind{
		errorsx.KindTimeout, errorsx.KindNetwork, errorsx.KindStreamTimeout,
		errorsx.KindTransient, errorsx.KindRateLimit, errorsx.KindConcurrent,
		errorsx.KindUpstreamDown, errorsx.KindUpstreamOverloaded,
		errorsx.KindEmptyResponse, errorsx.KindNoAvailableChannel,
		errorsx.KindRequestRejected, errorsx.KindRateLimitObserved,
		errorsx.KindClientBug, errorsx.KindContextLength,
	}
	for kind := range wantFatal {
		if !errorsx.IsCredentialFatal(kind) {
			t.Errorf("IsCredentialFatal(%s)=false want true", kind)
		}
	}
	for _, kind := range nonFatal {
		if errorsx.IsCredentialFatal(kind) {
			t.Errorf("IsCredentialFatal(%s)=true want false", kind)
		}
	}
}

// TestRoutingReliabilityAutomaticProbePolicy 钉住恢复探测节奏存在且按档位
// 区分：余额/配额族（2-5 分钟固定）比瞬时族（5s 阶梯）慢，用于评估
// 「原节点恢复后自动切回」的最大等待时间。
func TestRoutingReliabilityAutomaticProbePolicy(t *testing.T) {
	cases := []struct {
		kind     errorsx.ErrorKind
		enabled  bool
		scope    errorsx.AutomaticProbeScope
		interval int // seconds; 0 = unused
	}{
		{errorsx.KindQuotaPeriodic, true, errorsx.AutomaticProbeCredential, 300},
		{errorsx.KindQuotaBalance, true, errorsx.AutomaticProbeCredential, 120},
		{errorsx.KindQuotaPermanent, true, errorsx.AutomaticProbeCredential, 120},
		{errorsx.KindRateLimit, true, errorsx.AutomaticProbeModel, 180},
		{errorsx.KindConcurrent, true, errorsx.AutomaticProbeModel, 300},
		{errorsx.KindTimeout, true, errorsx.AutomaticProbeModel, 5},
		{errorsx.KindTransient, true, errorsx.AutomaticProbeModel, 5},
		{errorsx.KindRateLimitObserved, false, errorsx.AutomaticProbeNone, 0},
	}
	for _, tc := range cases {
		t.Run(string(tc.kind), func(t *testing.T) {
			p := errorsx.AutomaticProbePolicyFor(tc.kind)
			if p.Enabled != tc.enabled || p.Scope != tc.scope {
				t.Fatalf("AutomaticProbePolicyFor(%s)=%+v, want enabled=%v scope=%s", tc.kind, p, tc.enabled, tc.scope)
			}
			if tc.interval > 0 && int(p.Interval.Seconds()) != tc.interval {
				t.Fatalf("AutomaticProbePolicyFor(%s).Interval=%v, want %ds", tc.kind, p.Interval, tc.interval)
			}
		})
	}
}
