// cmd/gateway/bank_startup_guard.go — T-04（2026-12-25）Q4-b 启动装配闸。
//
// 口径来源：03 §五 Q4（**问卷超时自动选中推荐项，非 owner 显式确认；可随时改**）：
//
//	Q4-b：Bank Profile 下启动装配失败 ⇒ 拒绝启动（fail-closed）。
//
// T-04 的装配面＝管理面「正文查看分权与审计」闸：
//
//	① Bank 开关 env（LLM_GATEWAY_BANK_SECURITY_PROFILE /
//	   LLM_GATEWAY_BANK_SECURITY_TENANTS）解析失败 ⇒ 无法判定哪些租户按 Bank
//	   口径走 ⇒ **拒绝启动**（不能带着含糊画像继续跑：请求期虽然会按 Bank
//	   fail-closed，但启动期就必须把配置错误暴露给启动脚本/探针）。
//	② Bank 画像生效（全局或按租户任一）且管理面审计 sink（数据库）不可用 ⇒
//	   content_auditor 的正文访问审计写不进去 ⇒ **拒绝启动**（正文审计是
//	   Bank 下查看正文的前置条件，缺 sink 等于该面恒不可用，早失败优于
//	   启动后在请求期逐个 503）。
//
// default 画像（两个开关均未设置 / 关闭 / 全空）⇒ 恒 nil，既有启动行为零变更。
//
// 回滚：关闭 Bank 开关即恢复正常启动；或 revert 本文件与 main.go 的调用点。
package main

import (
	"errors"
	"fmt"

	seckernel "github.com/kaixuan/llm-gateway-go/security/kernel"
)

// bankContentAccessStartupError 判 T-04 装配面在启动期是否必须拒绝启动。
// 返回 error ⇒ 调用方（main）必须 slog.Error 后 os.Exit(1)。
//
// adminDBAvailable：管理面数据库连接池是否可用（admin handler 的审计 sink）。
func bankContentAccessStartupError(lookup func(string) (string, bool), adminDBAvailable bool) error {
	bankActive, err := seckernel.BankProfileActiveFromLookup(lookup)
	if err != nil {
		return fmt.Errorf("invalid bank security profile env: %w", err)
	}
	if !bankActive {
		return nil
	}
	if !adminDBAvailable {
		return errors.New("bank security profile is active but the admin database " +
			"(content-access audit sink) is unavailable; refusing to start with content auditing disabled")
	}
	return nil
}
