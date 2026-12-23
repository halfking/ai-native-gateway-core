// Package main —— mcp_gateway.go
//
// 把 llm-gateway-go 内置的 MCP 服务网关挂到主网关上。
//
// 挂载点：
//
//	POST /mcp                     MCP 数据面（JSON-RPC over HTTP）
//	GET  /mcp/admin               运营看板（自包含 HTML）
//	/mcp/control/*                控制面（适配器/工具/智能体/技能/凭证/审批/审计）
//	GET  /.well-known/oauth-protected-resource   RFC 9728 受保护资源元数据
//
// 鉴权分层（与既有子系统的做法一致）：
//   - 全局 API key 门（middleware/auth_mw.go）把 /mcp 前缀列入 bypass：
//     MCP 客户端用自己的凭证（网关注发或外部账本签发），不再叠加网关主 key。
//   - 数据面自己校验 MCP 凭证；控制面自己校验管理令牌；两者互不复用。
//
// 开关：MCP_GATEWAY_ENABLED（默认 true）。关闭时整块不挂载 ⇒ 路径落 404，
// 语义与「未部署该子系统」一致。
package main

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/kaixuan/llm-gateway-go/domains/authentication"
	"github.com/kaixuan/llm-gateway-go/mcp"
)

// registerMCPGateway 在主 mux 上挂载 MCP 网关。
//
// 失败时只记日志、不阻断主进程启动：MCP 网关是附加能力，不能因为它的
// 装配问题把模型网关拖下线。
//
// ★ 返回装配好的网关实例（未装配时返回 nil）：主网关的 /metrics 端点
//
//	需要它来挂「抓取前刷新抓取时刻求值指标」的包装
//	（mcp_gateway_uptime_seconds 只有抓取时刻才有意义）。
//	★ 而它必须在 /metrics 注册**之前**被调用，否则拿不到实例。★★
//
// ★ localTools 是网关**本地**工具注册表（可为 nil）：把「按步取回明细」
//
//	「语义召回长期记忆」暴露成 MCP 数据面可列出、可调用的工具。
//	nil ⇒ 没有任何本地工具 ⇒ 行为与引入该参数前完全一致。
func registerMCPGateway(mux *http.ServeMux, logger *slog.Logger, localTools *mcp.LocalToolRegistry, keyVerifiers ...*authentication.KeyVerifier) *mcp.Gateway {
	if logger == nil {
		logger = slog.Default()
	}
	envCfg, err := mcp.LoadEnvConfig()
	if err != nil {
		logger.Error("mcp gateway: config invalid, gateway not mounted", "error", err)
		return nil
	}
	if !envCfg.Enabled {
		logger.Info("mcp gateway: disabled by MCP_GATEWAY_ENABLED=false")
		return nil
	}
	envCfg.LocalTools = localTools

	gateway, err := envCfg.Build()
	if err != nil {
		logger.Error("mcp gateway: init failed, gateway not mounted", "error", err)
		return nil
	}
	// A KeyVerifier object is constructed in lite deployments too, but it is
	// unusable until a secret plus DB/snapshot is configured. Keep the MCP
	// gateway's local ledger path in that mode instead of injecting a verifier
	// that rejects every request.
	//
	// ★ 2026-12-23（12h 审计轮 M-01 口径订正）★：**「verifier 不可用」并不是
	//   注入共享 verifier 后的失败模式** —— 注入之后业务 key 拿到的
	//   `Scopes` 恒为空 ⇒ `identityFromSharedCredential` 走**空 scope 拒绝**
	//   ⇒ 同样 401。真实原因是**两套能力词表不相交**：
	//   `mcpScopesFromCapabilities` 只认 `mcp.ControlScopes()` 的 7 个 `mcp.*`，
	//   而 `api_keys.capabilities` 的写入路径一律先过
	//   `capability.NewRegistry().ValidateSet`（`admin/keys.go:479`/`:1227`），
	//   只能写 `internal/capability` 的 6 个会话能力 ID ——
	//   而该包头注明写「两者词表不相交是设计」。
	//   ⇒ 运维读这段注释会得出「verifier Enabled ⇒ MCP 可用」的错误前提。
	//   ⇒ 能力映射源的方案见本轮审计报告 §7.3（需 owner 裁决）。
	if len(keyVerifiers) > 0 && keyVerifiers[0] != nil && keyVerifiers[0].Enabled() {
		gateway.SetSharedCredentialVerifier(newMCPSharedCredentialVerifier(keyVerifiers[0]))
		logger.Info("mcp gateway shared API-key verifier enabled")
	}

	mount := mcp.NewMount(gateway)
	handler := mount.Handler()
	mux.Handle("/mcp", handler)
	mux.Handle("/mcp/", handler)
	mux.Handle("/.well-known/oauth-protected-resource", handler)
	mux.Handle("/.well-known/oauth-protected-resource/mcp", handler)

	// registry 联邦同步器驱动（ADR 2026-11-27 §3）：enabled 时后台轮询；
	// 同步失败只退避重试+记状态，绝不影响数据面与主进程。
	if syncer := gateway.RegistrySyncer(); syncer != nil {
		go syncer.Run(context.Background())
	}

	logger.Info("mcp gateway mounted",
		"data_plane", "/mcp",
		"control_plane", "/mcp/control",
		"dashboard", "/mcp/admin",
		"version", mcp.Version,
		"admin_token_configured", envCfg.AdminToken != "",
		"store_file", envCfg.StoreFile,
		"audit_file", envCfg.AuditFile,
		"external_ledger", envCfg.LedgerURL != "",
	)
	return gateway
}
