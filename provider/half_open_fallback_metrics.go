package provider

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// half_open_fallback_metrics.go —— 半开兜底「选择面」计数（2026-12-21 半开兜底遗留闭合轮 · R1）。
//
// 背景：
//   - L449 轮给半开兜底的**失败面**补了观测：
//     domains/dispatch/failover.go 的 dispatch_failover_total{kind="half_open_failed"}
//     ＋ 一条 slog（带 request_id / error_kind / http_status）。
//   - 但**选择面**没有计数 ⇒ 只能看到失败次数，算不出成功率 ⇒
//     「是否收窄瞬时原因词表」缺数据依据（R1）。
//
// 本指标按 unavailable_reason 记录「半开兜底候选被选中」的次数。
// 成功率 ≈ 1 − half_open_failed / llmgw_half_open_fallback_total
// （两条计数器分属两个进程内注册表但同一进程同一次启动周期，比值可比）。
// 注意：loadHalfOpenFallback 也被候选解析的所有调用方共享（真实请求解析、
// probe 的 plan lookup、admin resolve）⇒ 读比值时要意识到分母包含非请求路径；
// 2026-12-21 起 probe 侧只在决策真正会消费 planEmpty 时才查（见 bg/probe_gateway_plan.go）。
var halfOpenFallbackTotal = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "llmgw_half_open_fallback_total",
	Help: "Half-open fallback candidates selected when no routable candidate existed, by unavailable_reason.",
}, []string{"reason"})

// recordHalfOpenFallback 记录一次半开兜底选择。reason 取自半开查询返回的
// unavailable_reason（词表是固定集合 ⇒ 低基数）；空值归 "unknown"。
func recordHalfOpenFallback(reason string) {
	if reason == "" {
		reason = "unknown"
	}
	halfOpenFallbackTotal.WithLabelValues(reason).Inc()
}
