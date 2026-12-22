package dispatch

// routing_reliability_test.go — 异常类型 × dispatch 决策矩阵（2026-12-22）。
//
// 钉住原则里的「自动路由到可用节点」这一层的 failover 阶梯：
//   - 余额用尽 / 永久停止 / 认证吊销（凭据致命）：不重试同一节点，直接切兄弟；
//   - 临时错误 / 超时 / 网络 / 并发限制 / 限流：先用完同节点重试预算（每节点
//     1 次重试 = 2 次请求），预算耗尽再切兄弟；
//   - 绑定级 4xx（model_unavailable / model_not_found / request_rejected /
//     rate_limit_observed）：不瞎重试同节点，直接换兄弟；
//   - 请求侧内容错误（context_length）：终态，不换节点也不换模型。

import (
	"testing"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

func TestPlanAfterFailureRoutingReliabilityMatrix(t *testing.T) {
	cfg := Config{RetryPerCredential: 1}

	cases := []struct {
		name           string
		kind           errorsx.ErrorKind
		fatal          bool
		credRetryCount int
		wantAction     NextActionKind
		wantReason     string
	}{
		// 凭据致命族：直接切兄弟（无同节点重试）。
		{name: "quota exhausted switches sibling", kind: errorsx.KindQuotaBalance, fatal: true, wantAction: "", wantReason: "cred_fatal"},
		{name: "quota periodic switches sibling", kind: errorsx.KindQuotaPeriodic, fatal: true, wantAction: "", wantReason: "cred_fatal"},
		{name: "quota permanent switches sibling", kind: errorsx.KindQuotaPermanent, fatal: true, wantAction: "", wantReason: "cred_fatal"},
		{name: "auth failed switches sibling", kind: errorsx.KindAuth, fatal: true, wantAction: "", wantReason: "cred_fatal"},
		{name: "auth revoked switches sibling", kind: errorsx.KindAuthRevoked, fatal: true, wantAction: "", wantReason: "cred_fatal"},

		// 瞬态族：先用同节点重试预算，耗尽后落空进兄弟切换。
		{name: "timeout retries same node first", kind: errorsx.KindTimeout, wantAction: NextActionRetrySameCred},
		{name: "network retries same node first", kind: errorsx.KindNetwork, wantAction: NextActionRetrySameCred},
		{name: "transient 5xx retries same node first", kind: errorsx.KindTransient, wantAction: NextActionRetrySameCred},
		{name: "concurrent limit retries same node first", kind: errorsx.KindConcurrent, wantAction: NextActionRetrySameCred},
		{name: "rate limit retries same node first", kind: errorsx.KindRateLimit, wantAction: NextActionRetrySameCred},
		{name: "upstream down retries same node first", kind: errorsx.KindUpstreamDown, wantAction: NextActionRetrySameCred},
		{name: "upstream overloaded retries same node first", kind: errorsx.KindUpstreamOverloaded, wantAction: NextActionRetrySameCred},
		{name: "timeout budget spent switches sibling", kind: errorsx.KindTimeout, credRetryCount: 1, wantAction: ""},
		{name: "concurrent budget spent switches sibling", kind: errorsx.KindConcurrent, credRetryCount: 1, wantAction: ""},
		{name: "rate limit budget spent switches sibling", kind: errorsx.KindRateLimit, credRetryCount: 1, wantAction: ""},

		// 绑定级 / 请求侧：不重试同节点，落空进兄弟切换（或终态）。
		{name: "model unavailable switches sibling", kind: errorsx.KindModelUnavailable, wantAction: ""},
		{name: "model not found switches sibling", kind: errorsx.KindModelNotFound, wantAction: ""},
		{name: "request rejected switches sibling", kind: errorsx.KindRequestRejected, wantAction: ""},
		{name: "rate limit observed switches sibling", kind: errorsx.KindRateLimitObserved, wantAction: ""},
		{name: "context length is terminal", kind: errorsx.KindContextLength, wantAction: NextActionFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			qr := planQR("rr-" + tc.name)
			qr.CredRetryCount = tc.credRetryCount
			// Production sets FatalCredential from errorsx.IsCredentialFatal(kind)
			// (executor_dispatch.go:1682); mirror that contract so the matrix
			// also catches a future drift in the fatal set.
			fatal := tc.fatal || errorsx.IsCredentialFatal(tc.kind)
			out := ForwardOutcome{
				ErrorKind:       string(tc.kind),
				FatalCredential: fatal,
			}
			d := PlanAfterFailure(qr, out, cfg)
			if d.Action != tc.wantAction {
				t.Fatalf("PlanAfterFailure(%s)=%+v action=%q, want %q", tc.kind, d, d.Action, tc.wantAction)
			}
			if tc.wantReason != "" && d.Reason != tc.wantReason {
				t.Fatalf("PlanAfterFailure(%s) reason=%q, want %q", tc.kind, d.Reason, tc.wantReason)
			}
		})
	}
}
