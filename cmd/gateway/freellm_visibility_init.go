// Package main — freellm_visibility_init.go
//
// FreeLLM 兄弟服务可达性启动期可见性输出（2026-12-05 L357 轮；★ 2026-12-06 L361 轮订正 ★）。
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
// # ★★ L361 轮订正（★ 一条真缺陷 ★★）
//
// ★ L357 轮的本文件**自己手写了一套解析**（★ 直接读 env、★ 直接拼 URL ★），
// ★ 而请求期真正走的是 `admin/site_domain.go#siblingServiceURL`（★ 带形态校验 ★）
// ★ ⇒ ⇒ **两套解析** ⇒ ⇒ 六种形态实测**全部分歧**（★ 详见台账 L361 块 ★）：
//
//	★ 显式 env 写成 `javascript:alert(1)` ⇒ 启动日志照抄打印、★ 而请求期视为未配置
//	★ 显式 env 带 query ⇒ 启动日志原样打印、★ 而请求期丢弃 query
//	★ 站点域大写 / 带端口 / 粘了 scheme ⇒ 启动日志原样打印、★ 而请求期已归一化
//
// ★ ⇒ ⇒ **启动日志说的落点 ≠ 请求会去的落点** ⇒ ⇒ 这废掉了这轮改造的目的
// ★ ⇒ ⇒ **运维看到日志以为改对了、★ 实际请求去的是别处** ⇒ ⇒ **比没有日志更坏**
//
// ★★ 修法（★ 同构由构造保证 ★★）：
//
//	★ 落点解析**收敛到 admin 包的一个函数**（★ `admin.SiblingLandingForStartup` ★）
//	★ ⇒ 请求期（★ `siblingServiceURL` ★）与启动期（★ 本文件 ★）**共用同一份实现**
//	★ ⇒ ⇒ **不再有两套解析可比对** ⇒ ⇒ 同构是【构造性质】而非【人工纪律】★
package main

import (
	"fmt"
	"log/slog"

	"github.com/kaixuan/llm-gateway-go/admin"
)

// logFreeLLMLanding 在启动时输出 FreeLLM 兄弟服务的有效落点地址（显式 / 派生来源）。
//
// ★★★ 与请求期的关系（★ L361 轮的核心 ★★★）
//
//	★ 本函数**不自己解析** ★⇒ ★ 它调用 `admin.SiblingLandingForStartup`
//	★ ⇒ 而那个函数**就是**请求期 `admin#siblingServiceURL` 的实现体
//	★ ⇒ ⇒ **启动日志打印的落点 ＝ 请求真正会去的落点** ★
//
//	★ 两级优先级（与请求期逐字同构、★ 由同一实现保证 ★）：
//
//	① FREELLMAPI_PUBLIC_URL（显式覆盖，运维说了算）；
//	② LLM_GATEWAY_SITE_DOMAIN（声明的站点域 + "freellm" 子域）；
//	③ **没有第三级**（请求 Host 不参与启动期输出）⇒ 两级都空 ⇒ WARN。
func logFreeLLMLanding() {
	const (
		appName = "freellm"
	)

	// ★ 落点解析的唯一真源在 admin 包（★ 与请求期共用 ★）。
	landing := admin.SiblingLandingForStartup(admin.EnvFreellmPublicURL, appName)

	// ★★ 「显式声明非法」的告警**必须独立于落点来源** ★★
	//
	// ★ 为什么不能只在「未配置」分支里报（★ L361 轮自己的第一版就是这么写的 ★）：
	//
	//	★ 显式声明非法时、★ 请求期会**回落到站点域** ⇒ ⇒ 落点**照样能用**
	//	★ ⇒ ⇒ 若告警只在 Unset 分支、★ **回落成功的情形就静默了** ★
	//	★ ⇒ ⇒ 运维看到「derived from ...」⇒ ⇒ 他以为自己的显式声明生效了
	//	★ ⇒ ⇒ **实际请求去的是派生那个** ⇒ ⇒ 而这正是本轮要修的那类分歧 ★
	//	★ ⇒ ⇒ 所以这条告警必须在**每个**分支之前独立发出 ★
	if landing.InvalidExplicitEnv {
		// ★★ 文案必须**按落点来源分情况** ★★（★ 顾问复核当场抓到的第二版缺陷 ★）
		//
		// ★ 派生成功时 ⇒ 说「你的声明被忽略、落点是从站点域派生的」★
		// ★ 而**没有任何落点**时 ⇒ 压根不存在派生这回事 ⇒ 说「派生」是**假话** ★
		// ★ ⇒ ⇒ 这条文案必须按 `landing.Source` 分支、★ 不能一句话套所有情形 ★
		//
		// ★★★ 而「没有任何落点」这件事**本身**还要再分两种（★ L361 轮第三处假话 ★★★）：
		//
		//	★ ① 站点域**压根没声明** ⇒ ⇒ 运维的问题是「我没写」
		//	★ ② 站点域**声明了、但形态非法**（★ 如 `https://kxpms.cn` ★）
		//	   ⇒ ⇒ 运维的问题是「我写了、★ 但写错了」
		//
		//	★ ⇒ ⇒ 两者**绝不能**合并成同一句（★ 否则「写错」会被说成「没写」★）
		//	★ ⇒ ⇒ 而 `siteDomain()` 归一化后两种都返回空 ⇒ ⇒ 必须单独判「声明过没有」★
		switch {
		case landing.Source == admin.LandingSourceDerived:
			slog.Warn(fmt.Sprintf(
				"%s landing: %s is set but its value is not a valid http(s) URL — IGNORED (the landing below was derived from %s instead)",
				appName, landing.EnvName, admin.EnvSiteDomain))
		case admin.SiteDomainDeclared():
			slog.Warn(fmt.Sprintf(
				"%s landing: %s is set but its value is not a valid http(s) URL — IGNORED (and %s is set but is not a valid bare domain ⇒ no landing at all)",
				appName, landing.EnvName, admin.EnvSiteDomain))
		default:
			slog.Warn(fmt.Sprintf(
				"%s landing: %s is set but its value is not a valid http(s) URL — IGNORED (and %s is not set either ⇒ no landing at all)",
				appName, landing.EnvName, admin.EnvSiteDomain))
		}
	}

	switch landing.Source {
	case admin.LandingSourceExplicit:
		slog.Info(fmt.Sprintf("%s landing", appName), "url", landing.URL,
			"source", fmt.Sprintf("explicit %s", landing.EnvName))

	case admin.LandingSourceDerived:
		slog.Info(fmt.Sprintf("%s landing", appName), "url", landing.URL,
			"source", fmt.Sprintf("derived from %s=%s", admin.EnvSiteDomain, landing.SiteDomain))

	case admin.LandingSourceUnset:
		// ★ 两级都空 ⇒ 入口 fail-closed（★ 503 ★）⇒ ★ 运维必须看到 ★
		//
		// ★★ 而「显式声明非法」的情形**不再补发**这条笼统告警 ★★
		// ★ ⇒ 因为上面那条已经**具体**说清了「你的声明非法、被忽略」★
		// ★ ⇒ ⇒ 再补一条「not configured」⇒ ★ **会误导运维以为「我没写」** ★
		// ★ ⇒ ★ 而那正是本条告警最初要避免的误读 ★
		if landing.InvalidExplicitEnv {
			return
		}
		slog.Warn(fmt.Sprintf(
			"%s landing: not configured (neither %s nor %s is set) — the FreeLLM entry will fail closed",
			appName, admin.EnvFreellmPublicURL, admin.EnvSiteDomain))
	}
}
