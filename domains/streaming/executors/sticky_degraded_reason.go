package executors

// sticky_degraded_reason.go —— L461／第 330 轮「路由记忆与回切」轮：
// **降级记忆的原因文案**（日志与运维视图用）。
//
// ★ 口径说明（并行车道合流后的现状）★：
//
//	「失败后是否保留原节点记忆」这条**判定**已由并行车道 6f081114cd 落地：
//	`stickyPreserveBinding` 只看「本请求有 sticky 钉扎，且实际服务节点 ≠
//	钉扎节点」⇒ 无论钉扎节点是瞬时失败、致命失败（auth/quota），还是被
//	可用性门过滤而未被尝试，**一律保留原节点记忆**（⇒ 原节点恢复可用后由
//	`prioritizeSticky` 置顶自动切回）。
//
//	本文件因此**不再持有判定**，只解释「这一次为什么没有迁到降级目标上」：
//	错误类别只用于**解释与观测**，不参与「记不记」的决策。

import (
	"github.com/kaixuan/llm-gateway-go/errorsx"
)

// StickyMemoryReason 给出降级记忆的原因文案（用于日志与指标标签）。
//
// 它**不参与判定**（判定见 stickyPreserveBinding），只解释「为什么这一次的
// 会话没有迁到降级目标上」。
//
//   - nodeAttempted=false ⇒ 原节点**没被尝试**（被可用性门/健康门过滤掉，
//     例如余额用尽、熔断打开、并发满槽）⇒ 原因 = "node_not_routable"；
//   - 否则 ⇒ 原因 = 这次的真实错误类别（余额用尽 / 临时错误 / 永久停止 /
//     并发限制 …）。
func StickyMemoryReason(kind errorsx.ErrorKind, nodeAttempted bool) string {
	if !nodeAttempted {
		return "node_not_routable"
	}
	if kind == "" {
		return "node_not_routable"
	}
	return string(kind)
}
