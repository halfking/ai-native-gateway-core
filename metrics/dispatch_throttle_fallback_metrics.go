// Package metrics - 限流路由兜底（D-3）事件计数.
//
// 背景（2026-12-23 L465 轮 · 设计 D-3）：executor 的正常路由规划返
// 回空集时，会把处于**本进程限流窗**内的候选交回 dispatch 排队
// （throttledFallbackRefs）。本计数器只记录「实际交回了几次候选」，
// 无 label（单标量事件计数，不引入任何高基数维度），用于在 211 上
// 区分「路由空集来自限流窗」与「真正的无可用节点」。
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// DispatchThrottledFallbackTotal counts empty-route rounds where
// rate-limit-windowed candidates were offered back to the dispatcher.
var DispatchThrottledFallbackTotal = promauto.NewCounter(prometheus.CounterOpts{
	Name: "llmgw_dispatch_throttled_fallback_total",
	Help: "Empty-route rounds where rate-limit-windowed candidates were offered back to the dispatcher.",
})

// RecordDispatchThrottledFallback adds n offered candidates to the counter
// (no-op for n <= 0).
func RecordDispatchThrottledFallback(n int) {
	if n <= 0 {
		return
	}
	DispatchThrottledFallbackTotal.Add(float64(n))
}
