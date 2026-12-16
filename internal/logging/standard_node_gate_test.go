package logging

// standard_node_gate_test.go —— P1-2 的日志侧门。
//
// ★ 三条判据：
//
//	① 正控：规范层**必须**注入稳定节点标签 gateway_node（非空）；
//	② 正控：gateway_node 是**保留名** —— 业务同名 attr 必须被剥离并记进
//	   reserved_name_conflicts，且不得产出重复键；
//	③ ★★ 负控：**node_id 绝不能**是保留名 —— 它在仓内是业务字段且语义
//	   完全不同（proxy/manager.go 6 处 slog 用它记 proxy 节点主键、
//	   admin/mobile_node.go 1 处记移动节点 ID）。若把它设为保留名，这 7 处
//	   诊断字段会被静默剥离并报冲突 ⇒ 既有诊断能力回归。

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/internal/instanceid"
)

// TestStandardInjectsStableGatewayNode —— 正控①。
func TestStandardInjectsStableGatewayNode(t *testing.T) {
	last := captureStandard(t, StandardOptions{})
	slog.Info("node label check")

	obj := last()
	got, ok := obj["gateway_node"]
	if !ok {
		t.Fatalf("缺 gateway_node 字段，实际字段=%v", obj)
	}
	s, _ := got.(string)
	if strings.TrimSpace(s) == "" {
		t.Fatal("gateway_node 不得为空")
	}
	if s != instanceid.ResolveNodeLabel() {
		t.Fatalf("gateway_node = %q，want %q（必须与指标侧同一份解析）",
			s, instanceid.ResolveNodeLabel())
	}
}

// TestStandardGatewayNodeIsStableAcrossInstanceID —— gateway_node 与 instance_id
// 正交：instance_id 每次重启都变（hostname-pid-启动时刻），gateway_node 不变。
func TestStandardGatewayNodeIsStableAcrossInstanceID(t *testing.T) {
	t.Setenv("GATEWAY_NODE_ID", "prod-east-1")

	a := captureStandard(t, StandardOptions{InstanceID: "host-1-100-1700000000"})
	slog.Info("first")
	first := a()["gateway_node"]

	b := captureStandard(t, StandardOptions{InstanceID: "host-1-999-1700009999"})
	slog.Info("second")
	second := b()["gateway_node"]

	if first != "prod-east-1" || second != "prod-east-1" {
		t.Fatalf("gateway_node 必须跨「重启」稳定：first=%v second=%v", first, second)
	}
}

// TestGatewayNodeIsReserved —— 正控②：业务同名 attr 被剥离 + 记进冲突 + 无重复键。
func TestGatewayNodeIsReserved(t *testing.T) {
	last := captureStandard(t, StandardOptions{})
	slog.Info("business tries to override", "gateway_node", "BUSINESS_VALUE")

	obj := last()
	if obj["gateway_node"] == "BUSINESS_VALUE" {
		t.Fatal("★ 业务 gateway_node 不得覆盖规范层注入的值")
	}
	conflicts, ok := obj["reserved_name_conflicts"]
	if !ok {
		t.Fatalf("被剥离的保留名必须记进 reserved_name_conflicts，实际字段=%v", obj)
	}
	if !strings.Contains(strings.ToLower(toString(conflicts)), "gateway_node") {
		t.Fatalf("reserved_name_conflicts = %v，want 含 gateway_node", conflicts)
	}
}

// TestNodeIDIsNotReserved —— ★★ 负控③：node_id 必须仍是**业务字段**。
func TestNodeIDIsNotReserved(t *testing.T) {
	last := captureStandard(t, StandardOptions{})
	slog.Warn("proxy node failed", "node_id", "PROXY_NODE_42", "error", "boom")

	obj := last()
	if obj["node_id"] != "PROXY_NODE_42" {
		t.Fatalf("★ node_id 必须作为业务字段保留（proxy/移动节点诊断依赖它），实得 %v", obj["node_id"])
	}
	if _, ok := obj["reserved_name_conflicts"]; ok {
		t.Fatalf("★ node_id 不得触发保留名冲突（否则 7 处既有诊断会被静默剥离），实得 %v",
			obj["reserved_name_conflicts"])
	}
}

// toString 把 conflicts（可能是 []any / []string）转成可检索的字符串。
func toString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		parts := make([]string, 0, len(t))
		for _, e := range t {
			parts = append(parts, toString(e))
		}
		return strings.Join(parts, ",")
	case []string:
		return strings.Join(t, ",")
	default:
		return ""
	}
}
