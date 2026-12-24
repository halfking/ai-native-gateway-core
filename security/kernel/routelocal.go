package kernel

import "net/http"

// RouteLocalModelHeader carries the kernel's route-local decision to the
// downstream v1 handler. It is metadata only (a model id, never content).
//
// NOTE: until a v1 handler consumes this header, an ActionRouteLocal verdict
// has no effect on the outgoing request — the decision must not be treated as
// enforced. Use RouteLocalModelFromRequest to read it.
//
// ★ 2026-12-24 审计轮（F1 死代码清理）：本文件此前与 adapters.go 同处一个
// 文件，adapters.go 里的 5 个适配器（InputSanitizer / OutputCompliance /
// ToolEgress / MCPAllowlist / ArmorObserve）**生产 0 引用**——真实接线已经在
// domains/streaming/security_kernel_wire.go（kernelSanitizeInput /
// kernelChainObserver）与 mcp/security_kernel.go 里完成 ⇒ 那 5 个适配器是
// 「第二套接线」，留着只会让读者以为它们在役 ⇒ 已删除，并把它们各自覆盖的
// 不变量改由 kernel.Execute / kernel.ObserveLegacy（生产真正调用的原语）
// 与 streaming 包的接线测试承担。
const RouteLocalModelHeader = "X-LLM-Gateway-Route-Local-Model"

// RouteLocalModelFromRequest returns the route-local model requested by the
// kernel for this request, or "" when no local reroute was requested.
func RouteLocalModelFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	return r.Header.Get(RouteLocalModelHeader)
}
