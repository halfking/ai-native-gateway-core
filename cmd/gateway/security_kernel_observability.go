package main

import (
	"encoding/json"
	"net/http"

	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

// securityKernelObservabilityHandler 返回「内核实际配置 + 已注册插件清单」的
// 可观测端点。
//
// ★ 为什么放在**管理员鉴权**后面而不是塞进匿名的 /version：
//
//	完整清单里有租户名单与内置/外置插件 ID —— 这些是**部署姿态**，对匿名
//	披露等于告诉任何探测者「这台机器用了哪些安全组件、哪些租户在内核管辖
//	范围内」。而 /version 的定位本来就是「构建元数据」端点（preflight 只读
//	它的 version 字段）⇒ 内核姿态不混进去，保持原端点契约零变更。
//
// ★ 输出只有元数据：开关、模式、执行点、租户名单、插件 ID —— 绝不含正文、
//
//	Prompt、响应片段或任何 PII。
func securityKernelObservabilityHandler(k *seckernel.Kernel) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		snapshot := k.Observe()
		// 附加「哪些执行点有接线」——这是运维判断 POINTS=* 有没有生效的关键。
		payload := map[string]any{
			"security_kernel": snapshot,
			"wired_points":    wiredSecurityKernelPointNames(),
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(payload)
	})
}
