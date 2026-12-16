package metricsstore

// processor_node_gate_test.go —— P1-2：metricsstore 不得再自己读 env 当
// 第二事实源（REFACTORING_PROGRESS.md 待确认项 21 登记的静默分叉）。

import (
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/instanceid"
)

// TestNewProcessorUsesSharedNodeLabel —— 正控：标签取共享解析器。
func TestNewProcessorUsesSharedNodeLabel(t *testing.T) {
	t.Setenv("GATEWAY_NODE_ID", "prod-east-1")
	p := NewProcessor(nil)
	if p.gatewayNode != "prod-east-1" {
		t.Fatalf("gatewayNode = %q，want prod-east-1（必须与日志/指标同一份解析）", p.gatewayNode)
	}
	if p.gatewayNode != instanceid.ResolveNodeLabel() {
		t.Fatalf("gatewayNode 必须等于 instanceid.ResolveNodeLabel()，实得 %q", p.gatewayNode)
	}
}

// TestNewProcessorFallsBackToCanonicalIdentity —— ★ 这条才是「不再是第二事实源」
// 的判据：只设规范身份变量时必须取它。
//
// 旧实现只读 GATEWAY_NODE_ID ⇒ 这里会得到 hostname，与日志/指标侧分叉。
func TestNewProcessorFallsBackToCanonicalIdentity(t *testing.T) {
	t.Setenv("GATEWAY_NODE_ID", "")
	t.Setenv("LLM_GATEWAY_INSTANCE_ID", "gw-prod-7")
	p := NewProcessor(nil)
	if p.gatewayNode != "gw-prod-7" {
		t.Fatalf("★ 别名未设时必须回落规范身份（否则本文件仍是第二事实源），实得 %q", p.gatewayNode)
	}
}

// TestNewProcessorNodeLabelNeverEmpty —— ★ 负控：标签绝不能为空。
//
// 旧实现用 `hostname, _ := os.Hostname()` 且**丢弃 error** ⇒ Hostname 失败时
// 会把空串写进 request_metrics 行。现在有兜底常量。
func TestNewProcessorNodeLabelNeverEmpty(t *testing.T) {
	t.Setenv("GATEWAY_NODE_ID", "")
	t.Setenv("LLM_GATEWAY_INSTANCE_ID", "")
	p := NewProcessor(nil)
	if p.gatewayNode == "" {
		t.Fatal("gatewayNode 不得为空（旧实现会在 os.Hostname() 失败时写空标签）")
	}
}
