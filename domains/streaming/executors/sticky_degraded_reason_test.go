package executors

// sticky_degraded_reason_test.go —— L461／第 330 轮「路由记忆与回切」轮：
// 降级记忆**原因文案**的判据。
//
// ★ 这组用例只测「解释」，不测「判定」★：判定（失败后是否保留原节点记忆）
// 由并行车道 6f081114cd 落地的 `stickyPreserveBinding` 负责，其矩阵见
// `sticky_preserve_test.go`。

import (
	"testing"

	"github.com/kaixuan/llm-gateway-go/errorsx"
)

// TestStickyMemoryReason_ReportsCause —— 原节点被尝试过 ⇒ 原因就是这次的
// 真实错误类别（余额用尽 / 临时错误 / 永久停止 / 并发限制 一视同仁地
// 被**解释**，但不被用来做「记不记」的判定）。
func TestStickyMemoryReason_ReportsCause(t *testing.T) {
	cases := []struct {
		kind    errorsx.ErrorKind
		attempt bool
		want    string
	}{
		{kind: errorsx.KindQuotaBalance, attempt: true, want: "quota_balance"},
		{kind: errorsx.KindTransient, attempt: true, want: "transient"},
		{kind: errorsx.KindQuotaPermanent, attempt: true, want: "quota_permanent"},
		{kind: errorsx.KindConcurrent, attempt: true, want: "concurrent"},
		{kind: errorsx.KindFpSlotSaturated, attempt: true, want: "fp_slot_saturated"},
		{kind: errorsx.KindCircuitOpen, attempt: true, want: "circuit_open"},
		// 原节点没被尝试（被可用性门过滤）⇒ 原因 = node_not_routable。
		{kind: "", attempt: false, want: "node_not_routable"},
		{kind: errorsx.KindQuotaBalance, attempt: false, want: "node_not_routable"},
		// 被尝试过但没有错误类别 ⇒ 同样退到 node_not_routable（不编造原因）。
		{kind: "", attempt: true, want: "node_not_routable"},
	}
	for _, tc := range cases {
		if got := StickyMemoryReason(tc.kind, tc.attempt); got != tc.want {
			t.Fatalf("StickyMemoryReason(%q, %v) = %q, want %q", tc.kind, tc.attempt, got, tc.want)
		}
	}
}
