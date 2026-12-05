// Package main — freellm_visibility_init.go
//
// FreeLLM 兄弟服务可达性启动期可见性输出（2026-12-05 L356 轮）。
//
// # 为什么需要这个文件
//
// ★ 245 生产事故（2026-12-04）：★ 站点域声明为 `itestu.cn`，而公网域是
// ★ `llmgo.kxpms.cn` ⇒ ★ 派生出的兄弟域 `freellm.kxpms.cn` **解析到 252**
// ★ （252 无此 vhost ⇒ curl 000）⇒ ⇒ 兄弟服务实际在 `freellm.itestu.cn`
// ★ ⇒ ⇒ **派生链是死链** ⇒ ⇒ 免登静默失效。
//
// ★ 而**配置错误在启动时不可见**：网关只在**请求到来时**才解析兄弟域 ⇒
// ★ 运维改完配置、重启网关、看日志没报错 ⇒ 以为改对了 ⇒ 实际派生出死链。
//
// # 本文件做什么
//
// ★ 启动时主动输出**有效的兄弟服务落点**（显式 / 派生来源都写清楚）：
//
//	INFO freellm landing: https://freellm.itestu.cn (derived from LLM_GATEWAY_SITE_DOMAIN=itestu.cn)
//	INFO freellm landing: https://freellm.example.org (explicit FREELLMAPI_PUBLIC_URL)
//	WARN freellm landing: not configured (neither FREELLMAPI_PUBLIC_URL nor LLM_GATEWAY_SITE_DOMAIN is set) — the FreeLLM entry will fail closed
//
// ★ 运维重启后**立刻看到**配置是否生效、落点是否对 ⇒ 派生错了当场可见。
//
// # 契约
//
// ★ ① 本文件**只输出、不改行为**（读配置 + 写日志，零副作用）；
// ★ ② 输出逻辑与 `admin/site_domain.go#siblingServiceURL` **逐字同构**
//
//	（优先级 / 回落逻辑 / 判空逻辑完全一致）⇒ 输出的落点**就是**请求时用的那个；
//
// ★ ③ 在 `main()` 里、**路由注册之前**调用（配置一加载完就输出）。
package main

import (
	"log/slog"
	"os"
	"strings"
)

// logFreeLLMLanding 在启动时输出 FreeLLM 兄弟服务的有效落点地址（显式 / 派生来源）。
//
// ★ 为什么不直接调 admin.SiblingServiceURL：
//
//	① 它需要 *http.Request（请求 Host 是第三级回落源）⇒ 启动期没有请求；
//	② 本文件只关心**前两级**（显式 env / 站点域派生）⇒ 不需要请求上下文。
//
// ★ 两级优先级（与 admin/site_domain.go#siblingServiceURL 前两级逐字同构）：
//
//	① FREELLMAPI_PUBLIC_URL（显式覆盖，运维说了算）；
//	② LLM_GATEWAY_SITE_DOMAIN（声明的站点域 + "freellm" 子域）；
//	③ **没有第三级**（请求 Host 不参与启动期输出）⇒ 两级都空 ⇒ WARN。
func logFreeLLMLanding() {
	const (
		envKey     = "FREELLMAPI_PUBLIC_URL"
		siteKey    = "LLM_GATEWAY_SITE_DOMAIN"
		hostLabel  = "freellm"
		appName    = "freellm"
		notConfigW = "not configured (neither FREELLMAPI_PUBLIC_URL nor LLM_GATEWAY_SITE_DOMAIN is set) — the FreeLLM entry will fail closed"
	)

	// ① 显式 env 最高优先级（运维说了算）。
	if explicit, ok := os.LookupEnv(envKey); ok {
		trimmed := strings.TrimSpace(explicit)
		if trimmed != "" {
			slog.Info(appName+" landing", "url", trimmed, "source", "explicit "+envKey)
			return
		}
	}

	// ② 站点域派生（换部署域不必改前端，也不必改每个服务的 env）。
	siteDomain := strings.TrimSpace(os.Getenv(siteKey))
	if siteDomain != "" {
		derived := "https://" + hostLabel + "." + siteDomain
		slog.Info(appName+" landing", "url", derived, "source", "derived from "+siteKey+"="+siteDomain)
		return
	}

	// ③ 两级都空 ⇒ WARN（免登会失败，运维必须看到）。
	slog.Warn(appName + " landing: " + notConfigW)
}
