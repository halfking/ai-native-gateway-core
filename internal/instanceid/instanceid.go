// Package instanceid resolves the stable identity of a running gateway
// instance.
//
// The identity answers "which machine produced this row / owns this queue
// lease". Two very different layers need the same answer:
//
//   - cmd/gateway's dispatch wiring (queue backend, governor backend) —
//     package main, which no other package can import;
//   - domains/session/v2's turn writer, which stamps it into
//     session_turns.host (migration 885) so that "which machine wrote this
//     turn" is answerable from the row itself.
//
// Putting the resolution here (instead of duplicating it) is what keeps the
// two answers equal. The precedence is pinned by
// TestResolvePrefersExplicitEnvOverHostname.
//
// Resolution order (2026-10-20):
//
//  1. LLM_GATEWAY_INSTANCE_ID — explicit, operator-provided identity;
//  2. os.Hostname() — the machine;
//  3. "llm-gateway" — last resort, so the value is never empty.
package instanceid

import (
	"os"
	"strings"
)

// EnvInstanceID is the environment variable that overrides the identity.
const EnvInstanceID = "LLM_GATEWAY_INSTANCE_ID"

// Fallback is used when neither the environment nor the hostname yields a
// value. It is a constant (not a timestamp) on purpose: the identity must be
// stable across restarts, otherwise every restart would look like a new
// machine in the session family's host column.
const Fallback = "llm-gateway"

// EnvLegacyNodeID 是历史遗留的**观测标签**变量（零文档，REFACTORING_PROGRESS.md
// 待确认项 21 登记的静默分叉就是它）。
//
// ★ 它与 EnvInstanceID **不是**同一个概念：
//   - EnvInstanceID  → **身份**：必须每副本唯一，用于队列/围栏归属与
//     session_turns.host 行归因。
//   - EnvLegacyNodeID → **观测标签**：可读性优先，可能多副本同值。
//
// ★★ 为什么**不能**把它并进 Resolve()：
//
//	cmd/gateway/main_dispatch.go:56-58 自述「a hostname alone is shared by
//	sibling processes on one host and must not grant reclaim rights」⇒ 身份
//	必须唯一。GATEWAY_NODE_ID 零文档 ⇒ 语义未知，完全可能被设成**集群级**
//	名字；一旦并进 Resolve()，两个副本会拿到**同一个身份** ⇒ 围栏/归属
//	失效，且 session_turns.host 再也答不出「这行是哪台机器写的」。
//	⇒ 所以它只进**标签**解析，不进身份解析（★ TestResolveIgnoresLegacyNodeID
//	   钉死这一条，防止后来者「顺手合并」）。
const EnvLegacyNodeID = "GATEWAY_NODE_ID"

// ResolveNodeLabel 返回**观测用**的节点标签（指标 / 日志的 gateway_node）。
//
// 顺序：GATEWAY_NODE_ID → LLM_GATEWAY_INSTANCE_ID → hostname → Fallback
//
// ★ 为什么 GATEWAY_NODE_ID 排第一：它今天就是 `gateway_node` 标签的唯一来源
//
//	（internal/metricsstore/processor.go、cmd/gateway/main.go）⇒ 排第一
//	＝ 对已设该变量的部署**零行为变化**；两者都没设时仍回落 hostname
//	（与今天一致）。
//
// ★★ **绝不可**用于身份 / 归属 / 围栏 / 行归因 —— 那些必须用 Resolve()。
func ResolveNodeLabel() string {
	if legacy := strings.TrimSpace(os.Getenv(EnvLegacyNodeID)); legacy != "" {
		return legacy
	}
	return Resolve()
}

// Resolve returns the stable identity of this gateway instance.
func Resolve() string {
	if configured := strings.TrimSpace(os.Getenv(EnvInstanceID)); configured != "" {
		return configured
	}
	if hostname, err := os.Hostname(); err == nil {
		if trimmed := strings.TrimSpace(hostname); trimmed != "" {
			return trimmed
		}
	}
	return Fallback
}
