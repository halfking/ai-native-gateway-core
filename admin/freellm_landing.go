package admin

// freellm_landing.go —— 「FreeLLM 兄弟服务有效落点」的**单一真源**（★ 2026-12-06 L361 轮 ★）。
//
// ★★ 为什么要有这个文件（★ L361 轮实测坐实的一个真缺陷 ★★）：
//
//	上一轮（L357）加了启动期可见性 `cmd/gateway/freellm_visibility_init.go#logFreeLLMLanding`，
//	★ 而那份实现**自己手写了一套解析**（★ 直接读 env、★ 直接拼 "https://" + label + "." + site ★）
//	★⇒ ★ **它与请求期真正用的那条路径不是同一套逻辑** ★
//
//	★ 实测（★ 六种形态逐条对拍 ★，★ 详见本仓台账 L361 块 ★）：
//
//		形态                              启动日志打印的 请求期真正用的
//		javascript:alert(1)              javascript:alert(1)       回落站点域 / 未配置
//		https://x/sso?token=1        带 query 的原样       query 被丢弃
//		LLM_GATEWAY_SITE_DOMAIN=KXPMS.CN       freellm.KXPMS.CN        归一化成小写
//		LLM_GATEWAY_SITE_DOMAIN=kxpms.cn:443      freellm.kxpms.cn:443   端口被剥掉
//		LLM_GATEWAY_SITE_DOMAIN=https://kxpms.cn    freellm.https://kxpms.cn  整条声明作废
//
//	★⇒ ⇒ **启动日志说的落点 ≠ 请求会去的落点** ★⇒ ⇒ **这恰恰废掉了这轮
//	★可见性改造的目的**（★ 运维看到日志以为改对了、★ 实际请求去的是别处 ★）。
//
// ★★ 本文件的义务 ★★
//
//	① 把「显式 env → 站点域派生 → 未配置」这条**两级链**放在**一个**函数里；
//	② 请求期（`siblingServiceURL`）与启动期（`cmd/gateway` 的启动日志）**共用它**;
//	③ 返回值**带来源标记**（★ 显式 / 派生 / 未配置 ★）⇒ ★ 启动日志能写清「这个落点从哪来」
//	   —— 而这正是 L357 那条日志本来要提供的价值。
//
// ★★ 为什么不直接把 `siblingServiceURL` 导出给 cmd/gateway 用 ★★：
//
//	★ 它需要 *http.Request（★ 请求 Host 是第三级回落源 ★）⇒ 启动期没有请求
//	⇒ ⇒ 而那条第三级**只用于 cookie 域**（★ 见 cookieSiteDomain ★）、★ 绝不用于凭据交付地址
//	⇒ ⇒ 启动期与请求期在「凭据交付地址」这件事上**本来就是同一条两级链** ★
//	⇒ ⇒ 所以这里抽的是「**不带请求的两级链**」、★ 而不是把请求期那个函数硬拽过来 ★。

import (
	"os"
	"strings"
)

// LandingSource 标识一个兄弟服务落点的**来源**（★ 供启动日志写清出处 ★）。
type LandingSource string

const (
	// LandingSourceExplicit 表示落点来自显式 env（★ 运维说了算、★ 最高优先级 ★）。
	LandingSourceExplicit LandingSource = "explicit"

	// LandingSourceDerived 表示落点来自声明的站点域 + 兄弟标签派生。
	LandingSourceDerived LandingSource = "derived"

	// LandingSourceUnset 表示两级都空 ⇒ 入口会 fail-closed（★ 503 ★）。
	LandingSourceUnset LandingSource = "unset"
)

// SiblingLanding 是「某个兄弟服务在公网上的有效基址」及其来源。
type SiblingLanding struct {
	// URL 是有效的基址（★ 形如 `https://freellm.itestu.cn` ★）。
	// ★ Unset 时为空串 ★。
	URL string

	// Source 说明 URL 从哪来（★ 显式 / 派生 / 未配置 ★）。
	Source LandingSource

	// EnvName 是显式 env 的名字（★ 仅当 Source == LandingSourceExplicit 时有意义 ★）。
	EnvName string

	// SiteDomain 是声明的站点域（★ 仅当 Source == LandingSourceDerived 时有意义 ★）。
	SiteDomain string

	// ★★ InvalidExplicitEnv 标记「显式 env 被声明了、★ 但形态非法而未被采纳」★★
	//
	//	★ 这**不改变落点**（★ 落点仍按请求期同款逻辑回落或未配置 ★），
	//	★ 只用于让启动日志**额外告诉运维**：★ 「你写了声明、★ 但它没生效」★
	//	★ ⇒ ⇒ 否则运维只会看到「未配置」、★ 从而误以为「我没写」⇒ ⇒ 找不到病根 ★。
	InvalidExplicitEnv bool
}

// SiteDomainDeclared reports whether the operator declared a site domain **at all**,
// regardless of whether the declared value is usable.
//
// ★★ Why this exists (★ L361 轮实测抓到的一处真缺陷 ★★):
//
//	★ 启动期可见性日志在「显式声明非法」时会告警 ★
//	★ ⇒ ★ 而它需要区分两种**不同**的站点域情形 ★
//
//		① 站点域**压根没声明** ⇒ ⇒ 运维的问题是「我没写」
//		② 站点域**声明了、但形态非法**（★ 如 `https://kxpms.cn` ★）
//		   ⇒ ⇒ 运维的问题是「我写了、★ 但写错了」
//
//	★ ⇒ ⇒ **两者绝不能合并成同一句文案**（★ 否则「写错」会被说成「没写」★）
//	★ ⇒ ⇒ 而 `siteDomain()` 归一化后**两种都返回空** ⇒ ⇒ 判不出来 ★
//	★ ⇒ ⇒ 所以这里单独判**原始声明是否存在** ★
//
// ★ 返回 true 只表示「声明过」；★ 是否**可用**由 siteDomain() 决定 ★。
func SiteDomainDeclared() bool {
	v, ok := os.LookupEnv(EnvSiteDomain)
	return ok && strings.TrimSpace(v) != ""
}

// SiblingLandingForStartup 解析某个兄弟服务的**有效公网基址**（★ 启动期用 ★）。
//
// ★ 这条两级链与请求期 `siblingServiceURL` 的前两级**逐字同构** ★：
//
//	① 显式 env（★ 如 FREELLMAPI_PUBLIC_URL ★）—— ★ 必须先过 normalizeSiblingBaseURL
//	   形态校验（★ 非法 ⇒ 视为【未配置】、★ 不再作为显式值、★ 继续往下走 ★）；
//	② 声明的站点域（★ LLM_GATEWAY_SITE_DOMAIN ★）+ 兄弟标签派生 —— ★ 站点域先过
//	   normalizeSiteDomain 归一化（★ 小写 / 剥端口 / 剥前后点 / 拒非法形态 ★）；
//	③ 都没有 ⇒ LandingSourceUnset。
//
// ★★ 为什么显式 env 校验不过时**继续往下走**而不是直接返回未配置 ★★：
//
//	★ 请求期一直就是这个行为（★ 校验不过 ⇒ 跳过显式、★ 继续看站点域 ★）
//	★ ⇒ ⇒ 这里必须**一模一样**、★ 否则就把「同构」修成了「另一种不一致」★
//
//	★★ 而「显式声明非法」这件事**本身**要留给调用方（★ 见 InvalidExplicitEnv ★）
//	★ ⇒ 因为它是**运维能修**的唯一线索、★ 而「未配置」不是。
func SiblingLandingForStartup(envName, label string) SiblingLanding {
	out := SiblingLanding{Source: LandingSourceUnset}

	// ① 显式 env（★ 运维说了算、★ 最高优先级 ★）。
	if envName != "" {
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			if base, ok := normalizeSiblingBaseURL(v); ok {
				return SiblingLanding{
					URL:     base,
					Source:  LandingSourceExplicit,
					EnvName: envName,
				}
			}
			// ★ 显式声明形态非法 ⇒ ★ 请求期会把它当【未配置】并继续往下走
			// ⇒ ⇒ 这里也继续往下走（★ 保持同构 ★）、★ 但把「非法」这件事带给调用方
			// ⇒ ⇒ 调用方（启动日志）能告诉运维「你的显式声明没生效」。
			out.InvalidExplicitEnv = true
			out.EnvName = envName
		}
	}

	// ② 站点域派生（★ 换部署域不必改前端、★ 也不必改每个服务的 env ★）。
	if sd := siteDomain(); sd != "" {
		if h := siblingHost(sd, label); h != "" {
			out.URL = "https://" + h
			out.Source = LandingSourceDerived
			out.SiteDomain = sd
			return out
		}
	}

	// ③ 两级都空 ⇒ 未配置（★ 入口 fail-closed、★ 503 ★）。
	return out
}
