package main

import (
	"github.com/kaixuan/llm-gateway-go/domains/sessionaudit" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

// sessionAuditTimeoutActionFor 解析 session_audit.timeout_action 的**生效动作**。
//
// 返回 (生效动作, 生效口径标签, 画像判定错误)。
//
// ★ 2026-12-27（12 小时内修订审计 F3-3；Q4-b ⑮）★：Bank 画像下
// 「超时自动批准」等于**绕过人工审批闸**（人没响应 ⇒ 系统替他批）
// ⇒ ⇒ Bank 下 auto_approve 必须 fail-closed。
//
//	★ 为什么是**运行期**执法而不是启动期拒启：
//	  timeout_action 的 spec 声明 HotReload:true ⇒ 每轮 sweep 都重读
//	  ⇒ ⇒ 启动期取到的值**盖不住**运行期被改成 auto_approve 的那一刀
//	  ⇒ ⇒ 执法点必须落在**消费点**（本函数）⇒ 每次 sweep 都重新判定。
//
//	★ 口径：Bank 下 auto_approve 视同**非法值** ⇒ 沿用既有的
//	  「未知值 ⇒ reject fail-safe」路径（**不新增动作档**）⇒
//	  default 画像零变更（仍按配置自动批准）。
//
//	★ Bank env 解析失败 ⇒ 无法判定画像 ⇒ 按 Bank 处理（fail-closed）
//	  ⇒ 返回 reject ＋ 画像判定错误（调用方负责落 ERROR 日志）。
func sessionAuditTimeoutActionFor(
	configured string,
	lookup func(string) (string, bool),
) (sessionaudit.TimeoutAction, string, error) {
	switch configured {
	case "auto_approve":
		bankActive, bankErr := seckernel.BankProfileActiveFromLookup(lookup)
		if bankErr != nil {
			return sessionaudit.TimeoutActionReject, "bank_profile_invalid", bankErr
		}
		if bankActive {
			return sessionaudit.TimeoutActionReject, "bank_forced_reject", nil
		}
		return sessionaudit.TimeoutActionApprove, configured, nil
	case "deny", "escalate", "":
		return sessionaudit.TimeoutActionReject, configured, nil
	default:
		return sessionaudit.TimeoutActionReject, "unknown:" + configured, nil
	}
}
