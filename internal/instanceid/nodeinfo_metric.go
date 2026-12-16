package instanceid

// nodeinfo_metric.go —— 节点身份 info 指标（★ 2026-12-17 P1-2）。
//
// ★ 为什么是 info 指标而不是给所有指标加常量标签：
//
//	仓内指标全部由 `promauto.New*` 在**包 init** 阶段注册到
//	`prometheus.DefaultRegisterer`，而 `/metrics` 走
//	`middleware.MetricsHandler()`（= DefaultGatherer）⇒ 事后**无法**给已注册
//	指标注入 const label，除非把几十个包的注册调用逐个改成
//	`promauto.With(wrappedRegisterer)`（回归面极大）。
//	⇒ Prometheus 的标准替代做法就是 **info 指标**：一个恒为 1 的 gauge，
//	身份放在标签上，抓取侧用 `on(gateway_node) group_left()` 做 join。
//	⇒ 零回归面：不动任何既有指标。
//
// ★ 标签名为什么是 `gateway_node` 而不是 `node_id`：
//
//	`node_id` 在仓内是**业务字段**且语义完全不同 —— proxy 节点的数据库主键
//	（proxy/manager.go 6 处 slog）与移动节点 ID（admin/mobile_node.go）。
//	用它做标签会把两套语义混在一起。`gateway_node` 正是
//	cmd/gateway 与 internal/metricsstore 今天已经在用的标签名。

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// nodeInfoGauge 恒为 1，身份在 gateway_node 标签上。
var nodeInfoGauge = promauto.NewGaugeVec(prometheus.GaugeOpts{
	Name: "llmgw_node_info",
	Help: "Gateway node identity (info metric; value is always 1). " +
		"Join on gateway_node to attribute any other series to a node. " +
		"Label source: GATEWAY_NODE_ID -> LLM_GATEWAY_INSTANCE_ID -> hostname -> \"llm-gateway\".",
}, []string{"gateway_node"})

// NodeInfoGauge 暴露给门测试与运维自检。
func NodeInfoGauge() *prometheus.GaugeVec { return nodeInfoGauge }

func init() {
	// ★ 进程启动即置 1 ⇒ 第一次抓取就有序列（不必等任何业务路径打点）。
	//   与仓内既有范式一致（provider/credential_decrypt_metrics.go 的
	//   init 注册 + 注释「importing provider is sufficient for /metrics」）。
	nodeInfoGauge.WithLabelValues(ResolveNodeLabel()).Set(1)
}
