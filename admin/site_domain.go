package admin

// site_domain.go —— 「本站属于哪个域」的单一事实源。
//
// ★ 为什么这个文件存在（2026-12-02 FreeLLM 入口域可配置化轮）：
//
//	仓里原本把 `itestu.cn` 硬编码在**两处**互不相干的地方：
//	  ① admin/auth_cookie_helpers.go 的 cookieDomain() —— 只认 `.itestu.cn`
//	     后缀，否则退回 host-only；
//	  ② web/src/config/appNav.ts 的菜单项 path —— 编译期写死
//	     `https://freellm.itestu.cn`。
//
//	⇒ 换到用户自己的域（llm.kxpms.cn ⇒ freellm.kxpms.cn）时：① 免登断
//	（兄弟服务读不到网关会话 cookie）、② 菜单指到**别人家**的节点。
//	⇒ 而「itestu.cn」不是代码能替你决定的事实 —— 它是**部署方的事实**。
//	★ 所以形态是：**部署方声明站点域，代码只消费声明值**。
//
// ★ 三层优先级（与 cookieDomain() 原有语义一致，逐层收窄）：
//
//	① 显式覆盖 env（各服务各自的 URL env）—— 最高，运维说了算；
//	② LLM_GATEWAY_SITE_DOMAIN —— 站点主域（如 `kxpms.cn`）；
//	③ 请求 Host 推导 —— 运行期兜底，让「不配也能跑」。
//
// ★ 为什么要保留 ③（Host 推导）：
//	「部署方声明」需要改 env 并重启；而同一套镜像可能被换域名重部署。
//	⇒ Host 推导让免登在这种场景下**开箱即通**，而 ①/② 仍可覆盖它。
//	★ 但 Host 推导必须**认得出 eTLD+1**（注册域）才能算对兄弟子域：
//	`llm.kxpms.cn` ⇒ 注册域 `kxpms.cn` ⇒ 兄弟 `freellm.kxpms.cn`。
//	★ 而「取最后两段」在 `llm.example.co.uk` 上会算错（`co.uk` 是公共后缀，
//	不是注册域）⇒ ⇒ 这里用 public suffix list 判定（golang.org/x/net/publicsuffix）。

import (
	"net/http"
	"os"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// EnvSiteDomain 是部署方声明「本站主域」的环境变量。
//
// 取值形态：裸主域（`kxpms.cn`）或带前导点的 cookie 域形态（`.kxpms.cn`）。
// ★ 不含 scheme、不含路径 —— 它是**域**，不是 URL。
const EnvSiteDomain = "LLM_GATEWAY_SITE_DOMAIN"

// siteDomain returns the deployment's declared site domain, normalised.
//
// Normalisation rules (all of them are "make the value safe to paste into a
// Host or a cookie Domain attribute"):
//   - lowercase
//   - strip a leading "."
//   - strip a trailing "."
//   - strip a port if one was pasted in ("kxpms.cn:443")
//   - reject anything that is not a plain DNS name
//
// Returns "" when the deployment declared nothing — the caller then falls
// back to request-Host derivation **where that is safe** (see below).
func siteDomain() string {
	v, ok := os.LookupEnv(EnvSiteDomain)
	if !ok {
		return ""
	}
	return normalizeSiteDomain(v)
}

// normalizeSiteDomain cleans and validates a declared site domain.
func normalizeSiteDomain(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return ""
	}
	// A declared site domain is a bare domain; refuse anything that carries a
	// scheme or a path — pasting a URL here is a config mistake, and silently
	// accepting it would produce nonsense Host values.
	if strings.Contains(v, "://") || strings.Contains(v, "/") {
		return ""
	}
	// Strip a port. "kxpms.cn:443" is a common paste mistake.
	if i := strings.LastIndex(v, ":"); i >= 0 {
		if _, err := parsePort(v[i+1:]); err == nil {
			v = v[:i]
		}
	}
	v = strings.TrimPrefix(v, ".")
	v = strings.TrimSuffix(v, ".")
	if v == "" || !isPlainDNSName(v) {
		return ""
	}
	return v
}

// isPlainDNSName reports whether v looks like a DNS name made of LDH labels.
func isPlainDNSName(v string) bool {
	if len(v) == 0 || len(v) > 253 {
		return false
	}
	for _, label := range strings.Split(v, ".") {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			switch {
			case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			case c == '-' && i != 0 && i != len(label)-1:
			default:
				return false
			}
		}
	}
	return true
}

// parsePort is a tiny helper so normalizeSiteDomain can tell "host:port"
// apart from "host:something-else" without pulling in net/url.
func parsePort(s string) (int, error) {
	if s == "" {
		return 0, os.ErrInvalid
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, os.ErrInvalid
		}
		n = n*10 + int(s[i]-'0')
		if n > 65535 {
			return 0, os.ErrInvalid
		}
	}
	return n, nil
}

// requestHost returns the request's hostname (no port), lowercased.
func requestHost(r *http.Request) string {
	if r == nil {
		return ""
	}
	host := r.Host
	if host == "" {
		host = r.URL.Host
	}
	if host == "" {
		return ""
	}
	if h, _, err := splitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSpace(host))
	host = strings.TrimSuffix(host, ".")
	if host == "" || !isPlainDNSName(host) {
		return ""
	}
	return host
}

// splitHostPort splits "host:port", tolerating a bare host (no port).
func splitHostPort(hostport string) (string, string, error) {
	i := strings.LastIndex(hostport, ":")
	if i < 0 {
		return hostport, "", nil
	}
	h := hostport[:i]
	p := hostport[i+1:]
	if _, err := parsePort(p); err != nil {
		return hostport, "", err
	}
	return h, p, nil
}

// registrableDomain returns the eTLD+1 (the "registrable domain") of host.
//
// ★ 为什么要 public suffix list 而不是「取最后两段」：
//
//	`llm.example.co.uk` 的最后两段是 `co.uk` —— 那是**公共后缀**，不是注册域。
//	把它当注册域 ⇒ 推导出的兄弟域是 `freellm.co.uk`（错的），而且 cookie 域
//	写成 `.co.uk` 会被浏览器直接拒绝（公共后缀不能作 cookie 域）。
//	⇒ 这里用 golang.org/x/net/publicsuffix 的 EffectiveTLDPlusOne。
//
// ★ 诚实边界：publicsuffix 判定「这个 host 归谁管」，但**不判断**这个 host
//
//	是不是本站 —— 本站判断由「显式 env / 请求 Host 是不是自由子域」承担。
func registrableDomain(host string) string {
	if host == "" {
		return ""
	}
	// publicsuffix 对 IP 字面量会返回错误 ⇒ 直接判空。
	if looksLikeIP(host) {
		return ""
	}
	reg, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return ""
	}
	return reg
}

// looksLikeIP is a cheap guard so an IP-literal Host never reaches the
// public-suffix logic (which would treat "127.0.0.1" as a domain name).
func looksLikeIP(host string) bool {
	for _, part := range strings.Split(host, ".") {
		if part == "" {
			return false
		}
		for i := 0; i < len(part); i++ {
			if part[i] < '0' || part[i] > '9' {
				return false
			}
		}
	}
	return true
}

// siblingHost builds the sibling service host for a given label.
//
// Given the registrable domain `kxpms.cn` and the label `freellm`, the
// result is `freellm.kxpms.cn`.
//
// ★ 为什么是「注册域 + 兄弟标签」而不是「取 Host 的第一段换掉」：
//
//	请求 Host 可能是 `llm.kxpms.cn`、也可能是 `llmgw.kxpms.cn`、也可能是
//	直接 `kxpms.cn` ⇒ 「换第一段」对后者会得到 `freellm.cn`（错的）。
//	⇒ 锚在**注册域**上，形态与第一段无关 ⇒ 三种输入都得到 `freellm.kxpms.cn`。
func siblingHost(regDomain, label string) string {
	if regDomain == "" || label == "" {
		return ""
	}
	return label + "." + regDomain
}

// siblingServiceURL returns the public base URL of a sibling service.
//
// ★★★ Precedence — and **why the third rung is missing** ★★★
//
//  1. explicit env override for that service (e.g. FREELLMAPI_PUBLIC_URL)
//     ⇒ 运维说了算，最优先。
//  2. the deployment's declared site domain (LLM_GATEWAY_SITE_DOMAIN)
//     ⇒ 「本站属于哪个域」也是部署方的事实。
//  3. ★★ **没有第三级** ★★
//
// ★★ 为什么重定向目标**不从请求 Host 推导** ★★
//
//	★ 这条 URL 会**带着票据**出现在 302 的 Location 里 ⇒ ⇒ 它是一个
//	★ **凭据交付地址** ⇒ ⇒ 猜错的代价是「把票据送到别人家的域名」。
//	★ 而 Host 是**客户端可控**的：★ 反代不透传 Host（透传 upstream 地址、
//	★ 框架默认值 example.com 等）⇒ Host 推导会得到
//	★ https://freellm.example.com ⇒ ⇒ **票据外泄**。
//	★ ⇒ 与 cookie 域不同（cookie 域由浏览器强制 domain-match，猜错无害），
//	★ ⇒ **凭据交付地址必须只信部署方声明**。
//
// ★★ 而「部署方声明」本就该是**一次**声明：★ LLM_GATEWAY_SITE_DOMAIN
// ★★ 一个值同时决定 cookie 域与兄弟域 ⇒ ⇒ 两处不会各自漂移。
//
// Returns "" when nothing can be determined — the caller must then NOT
// render a link (a wrong link is worse than no link, and a wrong *landing*
// link leaks a credential).
func siblingServiceURL(r *http.Request, envName, label string) string {
	if envName != "" {
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			return strings.TrimRight(v, "/")
		}
	}
	if sd := siteDomain(); sd != "" {
		if h := siblingHost(sd, label); h != "" {
			return "https://" + h
		}
	}
	return ""
}

// cookieSiteDomain returns the domain attribute to use for the session
// cookie, derived from the deployment's site domain.
//
// ★ 语义：兄弟服务（freellm）与网关（llm）必须**共享同一把会话 cookie**
//
//	⇒ cookie 的 Domain 必须覆盖两者的公共父域（注册域）。
//	⇒ 例如 llm.kxpms.cn + freellm.kxpms.cn ⇒ Domain=.kxpms.cn。
//
// ★ 空的注册域 ⇒ 返回 ""（host-only）—— 这是**安全默认**：宁可让免登
//
//	退化成一次重新登录，也不要把 cookie 摊到一个错误的、更宽的域上。
//
// ★★ 为什么这里**可以**从 Host 推导（而 siblingServiceURL 不行）★★
//
//	★ cookie 的 Domain 属性由**浏览器**裁决：★ 浏览器只接受与请求 URL
//	★ 同域或父域的 Domain ⇒ ⇒ 猜错的后果是「cookie 没被接受」（退回
//	★ host-only），**不是**「cookie 被送到第三方」。
//	★ ⇒ 与「凭据交付地址」相反 ⇒ 这里 Host 推导是安全的、且能免去配置。
//
// ★★ 而跨注册域的共享（例如网关 llm.kxpms.cn、兄弟 freellm.other.com）
// ★★ **必须**由部署方显式配置 LLM_GATEWAY_COOKIE_DOMAIN ⇒ 那是部署方的事实，
// ★★ 不由代码猜。
func cookieSiteDomain(r *http.Request) string {
	if sd := siteDomain(); sd != "" {
		return "." + sd
	}
	if reg := registrableDomain(requestHost(r)); reg != "" {
		return "." + reg
	}
	return ""
}
