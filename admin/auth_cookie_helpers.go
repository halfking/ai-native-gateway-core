// Package admin — auth cookie helpers (rule 20 §6.1 HttpOnly cookie support).
//
// Provides the cookie-backed JWT session functions that allow the frontend
// to authenticate without holding a JS-accessible token in localStorage.
// Cookie name `llmgw_session` must match web/src/api/_core.ts expectations.
package admin

import (
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"
)

// cookieSecure returns the Secure flag for the session cookie.
func cookieSecure(r *http.Request) bool {
	if v := os.Getenv("LLM_GATEWAY_COOKIE_SECURE"); v != "" {
		low := strings.ToLower(strings.TrimSpace(v))
		return low == "1" || low == "true" || low == "yes" || low == "on"
	}
	if r == nil {
		return true
	}
	if r.TLS == nil {
		if host := r.Host; host != "" {
			h := strings.SplitN(host, ":", 2)[0]
			if h == "localhost" || h == "127.0.0.1" || h == "::1" {
				return false
			}
		}
	}
	return true
}

// cookieDomain returns the Domain attribute for the session cookie so that
// sibling hosts under the same eTLD+1 (e.g. freellm.kxpms.cn auth_request
// against llm.kxpms.cn session) can share llmgw_session.
//
// ★ 2026-12-02（FreeLLM 入口域可配置化轮）：本函数原先**只认 `.itestu.cn`
//
//	后缀**，其余一律退回 host-only。⇒ 部署到用户自己的域（llm.kxpms.cn）
//	时，会话 cookie 变成 host-only ⇒ 兄弟服务读不到 ⇒ 免登断链。
//	⇒ 现在改为**三层**：
//	  1. LLM_GATEWAY_COOKIE_DOMAIN env（显式覆盖；空字符串禁用）
//	  2. LLM_GATEWAY_SITE_DOMAIN（部署方声明的站点主域）
//	  3. 请求 Host 的注册域（eTLD+1）—— 运行期兜底
//
// ★ 为什么第 3 层要用 public suffix list 而不是「取最后两段」：
//
//	`llm.example.co.uk` 的最后两段是 `co.uk`（公共后缀，不是注册域）
//	⇒ 浏览器会拒绝把 `.co.uk` 当 cookie 域 ⇒ 免登静默失效。
//
// ★ 安全边界：注册域推不出结果时（localhost / IP 字面量 / 非法 Host）
//
//	⇒ 返回 ""（host-only）—— 宁可让共享退化成一次重新登录，
//	也不要把 cookie 摊到一个错误的、更宽的域上。
//
// ★★ 2026-12-05（L347 轮）：**再加一条不变量** —— 解析出的域必须是请求 Host
//
//	的**父域**，否则降级 host-only（见 cookieDomain 的注释）。
//	理由：浏览器对非父域的 Domain **直接拒收** ⇒ 那等于签发了一个无效会话。
//	（245 生产事故：SITE_DOMAIN=itestu.cn 撞上公网域 llmgo.kxpms.cn。）
func cookieDomain(r *http.Request) string {
	domain := cookieDomainRaw(r)
	if domain == "" {
		return ""
	}
	host := requestHost(r)
	if host == "" {
		// 拿不到 Host ⇒ 无从判断域是否覆盖 ⇒ 退回 host-only（安全默认）。
		return ""
	}
	if !cookieDomainCoversHost(domain, host) {
		// ★★ 2026-12-05（L347 轮·245 生产事故复盘）：**浏览器只接受与请求 URL
		// 同域或父域的 Domain** ⇒ 不匹配的 Domain **必然被丢弃**
		// ⇒ 服务端签发它 = 签发了一个**永远送不回来的会话**。
		//
		// 245 生产实证（本轮实测，非推演）：
		//   env 的 LLM_GATEWAY_SITE_DOMAIN=itestu.cn（2026-12-05 01:32 由本任务
		//   前一轮写入，而**改前该变量根本不存在**）＋ 公网域 llmgo.kxpms.cn
		//   ⇒ Set-Cookie: llmgw_session=…; Domain=itestu.cn
		//   ⇒ 浏览器拒收 ⇒ /api/auth/me 恒 401
		//   ⇒ 整页重载即成访客 ⇒ 前端把用户弹到运维台 ⇒ 运维台也无会话
		//   ⇒ 用户看到「登录没生效」（245 上 Maestro 全量 flow 集体红在此）。
		//
		// ⇒ 降级为 host-only（""）：**只会变好、不会变坏**——
		//   host-only 一定被浏览器接受；而「跨注册域共享」本来就不可能靠
		//   Domain 属性实现（浏览器同样拒收非父域）⇒ 这条降级不牺牲任何
		//   **本来就成立**的能力。
		slog.Warn("admin session cookie: 解析出的 cookie 域不覆盖请求 Host ⇒ 降级 host-only",
			"cookie_domain", domain, "host", host,
			"hint", "检查 LLM_GATEWAY_COOKIE_DOMAIN / LLM_GATEWAY_SITE_DOMAIN 是否为该部署的真实域名")
		return ""
	}
	return domain
}

// cookieDomainRaw 返回**未经不变量校验**的 cookie 域（三层推导的原始结果）。
func cookieDomainRaw(r *http.Request) string {
	if v, ok := os.LookupEnv("LLM_GATEWAY_COOKIE_DOMAIN"); ok {
		return strings.TrimSpace(v)
	}
	return cookieSiteDomain(r)
}

// cookieDomainCoversHost 判断 cookie 的 Domain 是否覆盖 host
// （host == domain，或 host 以 "."+domain 结尾）。
//
// ★ 这不是策略，是**浏览器的事实**：cookie 的 Domain 属性若不是请求 Host 的
// 父域，浏览器直接拒收该 cookie ⇒ 服务端签发它等于没签发。
func cookieDomainCoversHost(domain, host string) bool {
	d := strings.ToLower(strings.TrimSpace(domain))
	d = strings.TrimPrefix(d, ".")
	h := strings.ToLower(strings.TrimSpace(host))
	if d == "" || h == "" {
		return false
	}
	return h == d || strings.HasSuffix(h, "."+d)
}

// clearSessionCookie expires the session cookie (MaxAge=-1) on the client.
//
// ★★ 2026-11-03（12h 审计 C9）：**必须同时清「域作用域」与「host-only 作用域」两份**。
//
//	★ 背景：本仓把 `llmgw_session` 的作用域从 **host-only**（domain=llm.itestu.cn）
//	★ 改成了 **domain cookie**（Domain=.itestu.cn）⇒ ⇒ 而 cookie 的身份键是
//	★ **name + domain + path** ⇒ ⇒ 两种作用域是 cookie jar 里的**两个不同的键**
//	★ ⇒ ⇒ 升级前签发的 **host-only** 那条**不受**只带 `Domain=.itestu.cn` 的删除
//	★ 指令影响 ⇒ ⇒ 用户点了「退出登录」之后，`r.Cookie("llmgw_session")`
//	★ **仍能取到旧 token** ⇒ ⇒ **会话未失效**。
//	★ ⇒ 修法：**两条删除指令都发**（一条带 Domain、一条不带 Domain）。
//	★ ★ 诚实边界：host-only 那条**只在升级前签发过的会话里存在** ⇒ ⇒ 本条是
//	★ **升级期的一次性兼容**；新签发的 cookie 一律带 Domain ⇒ ⇒ 只发一条即可。
//	★ 但两条都发是**幂等且零成本**的 ⇒ ⇒ 没有理由只发一条。
func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	domain := cookieDomain(r)
	base := http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   cookieSecure(r),
		SameSite: http.SameSiteStrictMode,
	}
	// ① 域作用域（★ 仅当本部署**确实在用**域作用域时才发 ⇒ 否则它与②是同一条，
	//    发两条等价的删除指令只是噪音）。
	if domain != "" {
		withDomain := base
		withDomain.Domain = domain
		http.SetCookie(w, &withDomain)
	}
	// ② host-only 作用域（★ 升级前签发的存量会话用的就是这一把钥匙 ⇒ 必须清）。
	http.SetCookie(w, &base)
}

// setSessionCookie writes the JWT as an HttpOnly+Secure+SameSite=Strict cookie.
// Persistent variant: Max-Age follows the token expiry (default 7d — see
// auth_params.go CookieMaxAge; 2026-10-13 changed from 24h).
func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expiresAt time.Time) {
	maxAge := int(CookieMaxAge.Seconds())
	if !expiresAt.IsZero() {
		if remaining := time.Until(expiresAt); remaining > 0 {
			maxAge = int(remaining.Seconds())
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     CookiePath,
		Domain:   cookieDomain(r),
		MaxAge:   maxAge,
		Expires:  expiresAt,
		HttpOnly: true,
		Secure:   cookieSecure(r),
		SameSite: http.SameSiteStrictMode,
	})
}

// setSessionCookieRemember is the login-path entry point honouring 「保持登录」
// (2026-10-10).
//
//	remember=true  → 与 setSessionCookie 完全一致：持久 cookie，Max-Age 取 JWT 剩余时长。
//	remember=false → **会话级** cookie：MaxAge=0 且不写 Expires，
//	                 浏览器/WebView 会话一结束就丢弃。
//
// ⚠️ 这里刻意**不**缩短 JWT 本身的有效期。JWT 的 TTL 由 jwtExpiry() 统一管
// （auth_params.go §5：改 cookie 时长不得与 JWT TTL 脱钩），而「保持登录」的语义
// 是「关掉 App/浏览器后是否要保持登录态」，由 cookie 的存活期表达就足够了。
// 若把未勾选时的 JWT 也签短，会与 rule 20 §5 的单一 TTL 事实源打架。
//
// ⚠️ 会话级 cookie 依赖 Go 的一个反直觉语义：Cookie.MaxAge==0 表示
// 「不输出 Max-Age 属性」（MaxAge<0 才会输出 `Max-Age=0`，那是删除语义）。
// 配合同样保持零值的 Expires，两者都不输出 = 会话级 cookie。
// 见 TestSetSessionCookieRemember_FalseIsSessionScoped。
func setSessionCookieRemember(w http.ResponseWriter, r *http.Request, token string, expiresAt time.Time, remember bool) {
	if remember {
		setSessionCookie(w, r, token, expiresAt)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:   CookieName,
		Value:  token,
		Path:   CookiePath,
		Domain: cookieDomain(r),
		// MaxAge=0 → 不输出 Max-Age 属性；Expires 保持零值 → 不输出 Expires。
		// 两者都没有 = 会话级 cookie，浏览器退出即失效。
		HttpOnly: true,
		Secure:   cookieSecure(r),
		SameSite: http.SameSiteStrictMode,
	})
}

// ExtractBearerOrCookieToken returns the JWT candidate from the request.
// Exported for use in domains/streaming/handler.go health check.
func ExtractBearerOrCookieToken(r *http.Request) (string, bool) {
	if auth := r.Header.Get("Authorization"); auth != "" {
		const prefix = "Bearer "
		if len(auth) > len(prefix) && strings.EqualFold(auth[:len(prefix)], prefix) {
			return auth[len(prefix):], true
		}
	}
	if c, err := r.Cookie(CookieName); err == nil && c.Value != "" {
		return c.Value, true
	}
	return "", false
}

// extractBearerOrCookieToken is the internal alias for backward compatibility.
func extractBearerOrCookieToken(r *http.Request) (string, bool) {
	return ExtractBearerOrCookieToken(r)
}
