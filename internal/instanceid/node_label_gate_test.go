package instanceid

// node_label_gate_test.go —— P1-2（统一节点 ID）的门。
//
// ★ 本门最关键的一条是 **TestResolveIgnoresLegacyNodeID**（负控）：
//
//	它钉死「GATEWAY_NODE_ID 只能进**标签**，绝不进**身份**」。
//	理由见 instanceid.go：身份必须每副本唯一（main_dispatch.go 自述
//	「a hostname alone is shared by sibling processes on one host and must
//	not grant reclaim rights」）；而 GATEWAY_NODE_ID 零文档、语义未知，
//	完全可能被设成集群级名字 ⇒ 一旦并进 Resolve()，两个副本会拿到同一个
//	身份 ⇒ 围栏/归属失效、session_turns.host 再也答不出「这行是谁写的」。
//	⇒ 若后来者「顺手合并」，本门当场翻红。

import (
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

// TestLegacyNodeIDEnvName 钉住变量名：它是运维面契约（部署脚本会设）。
func TestLegacyNodeIDEnvName(t *testing.T) {
	if EnvLegacyNodeID != "GATEWAY_NODE_ID" {
		t.Fatalf("兼容别名变量名 = %q，必须是 GATEWAY_NODE_ID", EnvLegacyNodeID)
	}
	if EnvInstanceID != "LLM_GATEWAY_INSTANCE_ID" {
		t.Fatalf("规范身份变量名 = %q，必须是 LLM_GATEWAY_INSTANCE_ID", EnvInstanceID)
	}
}

// TestResolveNodeLabelPrefersLegacyEnv —— 正控：已设 GATEWAY_NODE_ID 的部署
// **零行为变化**（它今天就是 gateway_node 标签的唯一来源）。
func TestResolveNodeLabelPrefersLegacyEnv(t *testing.T) {
	t.Setenv(EnvLegacyNodeID, "  prod-east-1  ")
	t.Setenv(EnvInstanceID, "gw-prod-7")
	if got := ResolveNodeLabel(); got != "prod-east-1" {
		t.Fatalf("标签必须优先取 GATEWAY_NODE_ID（且去空白），实得 %q", got)
	}
}

// TestResolveNodeLabelFallsBackToCanonical —— 正控：只设规范变量时标签取它。
func TestResolveNodeLabelFallsBackToCanonical(t *testing.T) {
	t.Setenv(EnvLegacyNodeID, "   ")
	t.Setenv(EnvInstanceID, "gw-prod-7")
	if got := ResolveNodeLabel(); got != "gw-prod-7" {
		t.Fatalf("别名未设时标签应回落规范身份，实得 %q", got)
	}
}

// TestResolveNodeLabelNeverEmpty —— 两个变量都没设时必须非空（回落 hostname
// 或兜底常量）⇒ 不会把空标签写进 request_metrics 行。
func TestResolveNodeLabelNeverEmpty(t *testing.T) {
	t.Setenv(EnvLegacyNodeID, "")
	t.Setenv(EnvInstanceID, "")
	if got := ResolveNodeLabel(); strings.TrimSpace(got) == "" {
		t.Fatal("ResolveNodeLabel() 不得返回空标签")
	}
}

// TestResolveIgnoresLegacyNodeID —— ★★ 负控（最关键的一条）：
// GATEWAY_NODE_ID **绝不能**影响身份解析。
func TestResolveIgnoresLegacyNodeID(t *testing.T) {
	// ① 规范变量已设：身份取规范值，与别名无关。
	t.Setenv(EnvInstanceID, "gw-prod-7")
	t.Setenv(EnvLegacyNodeID, "cluster-wide-name")
	if got := Resolve(); got != "gw-prod-7" {
		t.Fatalf("★ 身份不得被 GATEWAY_NODE_ID 影响：want gw-prod-7，实得 %q", got)
	}

	// ② 规范变量未设：身份仍不得取别名（否则两副本可能同身份）。
	t.Setenv(EnvInstanceID, "")
	t.Setenv(EnvLegacyNodeID, "cluster-wide-name")
	if got := Resolve(); got == "cluster-wide-name" {
		t.Fatal("★ 身份绝不能取 GATEWAY_NODE_ID —— 它可能被设成集群级名字，" +
			"并进身份会让两个副本拿到同一身份（围栏/归属失效）")
	}
}

// TestNodeInfoGaugeRegistered —— 正控：info 指标已注册、恰一条序列、值为 1、
// 标签非空。★ 这是「常量标签不可行」的替代方案，必须真的出现在 /metrics 上。
func TestNodeInfoGaugeRegistered(t *testing.T) {
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	var found bool
	for _, f := range families {
		if f.GetName() != "llmgw_node_info" {
			continue
		}
		found = true
		if got := len(f.GetMetric()); got != 1 {
			t.Fatalf("llmgw_node_info 序列数 = %d，want 1", got)
		}
		m := f.GetMetric()[0]
		if m.GetGauge().GetValue() != 1 {
			t.Fatalf("info 指标值 = %v，want 1", m.GetGauge().GetValue())
		}
		var label string
		for _, lp := range m.GetLabel() {
			if lp.GetName() == "gateway_node" {
				label = lp.GetValue()
			}
		}
		if strings.TrimSpace(label) == "" {
			t.Fatal("gateway_node 标签不得为空")
		}
		// ★ 负控：标签名必须是 gateway_node，不能是 node_id ——
		//   后者在仓内是业务字段（proxy 节点主键 / 移动节点 ID）。
		for _, lp := range m.GetLabel() {
			if lp.GetName() == "node_id" {
				t.Fatal("★ 标签名不得是 node_id —— 会与 proxy/移动节点的 node_id 语义混淆")
			}
		}
	}
	if !found {
		t.Fatal("/metrics 上没有 llmgw_node_info —— init 注册没生效")
	}
}

// TestNodeInfoGaugeIsGaugeVec —— 暴露面自检：门与运维都通过它读。
func TestNodeInfoGaugeIsGaugeVec(t *testing.T) {
	if NodeInfoGauge() == nil {
		t.Fatal("NodeInfoGauge() 不得为 nil")
	}
}
