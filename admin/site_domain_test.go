package admin

// site_domain_test.go —— 「站点域」派生的判据门（2026-12-02 FreeLLM 入口域
// 可配置化轮）。
//
// ★ 这道门守的是什么：
//
//	仓里原本把 `itestu.cn` 硬编码在两处（前端菜单 path + 后端 cookie 域
//	启发式）⇒ 部署到用户自己的域（llm.kxpms.cn）时：菜单指到**别人家**的
//	节点、免登因 cookie 不共享而断链。
//	⇒ 现在改成「**部署方声明站点域，代码只消费声明值**」，而声明值到
//	注册域 / 兄弟域 / cookie 域的**派生规则**必须正确 —— 这道门钉住那三条
//	派生规则。
//
// ★ 门的设计原则（本轮沿用既有纪律）：
//	★ 每条规则都要**正反两面**：✔ 派生出正确值 ／ ✘ 不该派生出时必须为空；
//	★ 「推不出」必须真的推不出（返回 ""），而不是悄悄退化成某个更宽的域 ——
//	★ 因为 cookie 域推错的后果是「把会话摊到错误的域上」。

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

// withSiteDomain sets the declared site domain for one test.
func withSiteDomain(t *testing.T, v string) {
	t.Helper()
	prev, had := os.LookupEnv(EnvSiteDomain)
	if v == "" {
		_ = os.Unsetenv(EnvSiteDomain)
	} else {
		_ = os.Setenv(EnvSiteDomain, v)
	}
	t.Cleanup(func() {
		if had {
			_ = os.Setenv(EnvSiteDomain, prev)
		} else {
			_ = os.Unsetenv(EnvSiteDomain)
		}
	})
}

// reqWithHost builds a request whose Host is the given value.
//
// ★ The URL is built from a fixed valid base and the Host is assigned
// separately — because httptest.NewRequest parses the URL and a malformed
// host (e.g. "not a host") would panic before we ever reach the code under
// test. ⇒ The point of the "not a host" case is to prove requestHost
// *rejects* it, so the request must survive construction.
func reqWithHost(host string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "https://placeholder.invalid/", nil)
	if host != "" {
		req.Host = host
	} else {
		// ★ 空 host 的用例要表达的是「请求没有 Host」⇒ 必须把 httptest
		// ★ 填的默认值**清掉** ⇒ 否则测的是 helper 的默认值而不是被测代码。
		req.Host = ""
		req.URL.Host = ""
	}
	return req
}

// ── ① 声明值的规范化 ────────────────────────────────────────────────

func TestNormalizeSiteDomain(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"kxpms.cn", "kxpms.cn"},
		{"KXPMS.CN", "kxpms.cn"},
		{".kxpms.cn", "kxpms.cn"},
		{"kxpms.cn.", "kxpms.cn"},
		{"  kxpms.cn  ", "kxpms.cn"},
		{"kxpms.cn:443", "kxpms.cn"},
		// ★ 形态错误必须是**拒绝**而不是「尽力而为」：
		// ★ 带 scheme 的是 URL、不是域 ⇒ 粘进来说明运维抄错了 ⇒ 宁可当成
		// 「没声明」也不要拿它去拼 Host。
		{"https://kxpms.cn", ""},
		{"//kxpms.cn", ""},
		{"kxpms.cn/path", ""},
		{"", ""},
		{"   ", ""},
		{"not a domain", ""},
		{"-bad.kxpms.cn", ""},
		{"bad-.kxpms.cn", ""},
	}
	for _, tc := range cases {
		if got := normalizeSiteDomain(tc.in); got != tc.want {
			t.Errorf("normalizeSiteDomain(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// ── ② 注册域推导（public suffix list）───────────────────────────────

func TestRegistrableDomain(t *testing.T) {
	cases := []struct {
		host string
		want string
	}{
		{"llm.kxpms.cn", "kxpms.cn"},
		{"llm.itestu.cn", "itestu.cn"},
		{"freellm.kxpms.cn", "kxpms.cn"},
		// ★ 多段公共后缀：`llm.example.co.uk` 的注册域是 `example.co.uk`
		// ★ 而不是 `co.uk`（后者是公共后缀，浏览器会拒绝把它当 cookie 域）。
		{"llm.example.co.uk", "example.co.uk"},
		// ★ 推不出 ⇒ 空（不是"猜一个"）。
		{"localhost", ""},
		{"127.0.0.1", ""},
	}
	for _, tc := range cases {
		if got := registrableDomain(tc.host); got != tc.want {
			t.Errorf("registrableDomain(%q) = %q, want %q", tc.host, got, tc.want)
		}
	}
}

// ── ③ 兄弟域派生：与第一段无关，只锚注册域 ──────────────────────────

func TestSiblingHost(t *testing.T) {
	cases := []struct {
		reg   string
		label string
		want  string
	}{
		{"kxpms.cn", "freellm", "freellm.kxpms.cn"},
		{"itestu.cn", "freellm", "freellm.itestu.cn"},
		{"example.co.uk", "freellm", "freellm.example.co.uk"},
		// ★ 空注册域 ⇒ 空（不拼出 "freellm." 这种半截域名）。
		{"", "freellm", ""},
		{"kxpms.cn", "", ""},
	}
	for _, tc := range cases {
		if got := siblingHost(tc.reg, tc.label); got != tc.want {
			t.Errorf("siblingHost(%q, %q) = %q, want %q", tc.reg, tc.label, got, tc.want)
		}
	}
}

// ── ④ 兄弟服务 URL 的两级优先级（★ 2026-12-04 订正：★ 此前写「三级」★）──

func TestSiblingServiceURL_Precedence(t *testing.T) {
	// ★ ① 显式 env 最高：运维说了算。
	t.Run("explicit env wins", func(t *testing.T) {
		withSiteDomain(t, "kxpms.cn")
		t.Setenv("FREELLMAPI_PUBLIC_URL", "https://freellm.example.org/")
		got := siblingServiceURL(reqWithHost("llm.kxpms.cn"), "FREELLMAPI_PUBLIC_URL", "freellm")
		if got != "https://freellm.example.org" {
			t.Fatalf("got %q, want https://freellm.example.org (trailing slash trimmed)", got)
		}
	})

	// ★ ② 声明的站点域次之：换部署域不必改前端，也不必改每个服务的 env。
	t.Run("declared site domain", func(t *testing.T) {
		withSiteDomain(t, "kxpms.cn")
		t.Setenv("FREELLMAPI_PUBLIC_URL", "")
		got := siblingServiceURL(reqWithHost("llm.kxpms.cn"), "FREELLMAPI_PUBLIC_URL", "freellm")
		if got != "https://freellm.kxpms.cn" {
			t.Fatalf("got %q, want https://freellm.kxpms.cn", got)
		}
	})

	// ★ ③ **没有第三级**（2026-12-02 安全修正）：★ 重定向目标**带着票据** ⇒
	// ★ ⇒ 它是「凭据交付地址」⇒ ⇒ **绝不从请求 Host 推导**（Host 客户端
	// ★ ⇒ 可控）⇒ 没配就是没配 ⇒ 返回空。
	t.Run("never derived from request host", func(t *testing.T) {
		withSiteDomain(t, "")
		t.Setenv("FREELLMAPI_PUBLIC_URL", "")
		got := siblingServiceURL(reqWithHost("llm.kxpms.cn"), "FREELLMAPI_PUBLIC_URL", "freellm")
		if got != "" {
			t.Fatalf("got %q, want empty (a credential-bearing landing address must never be derived from a client-controlled Host)", got)
		}
	})

	// ★ ④ 反代不透传 Host 的事故形态：Host 是框架默认值 example.com ⇒
	// ★ ⇒ 绝不能推成 freellm.example.com（那是**别人家的域**）。
	t.Run("spoofed host never becomes a landing address", func(t *testing.T) {
		withSiteDomain(t, "")
		t.Setenv("FREELLMAPI_PUBLIC_URL", "")
		got := siblingServiceURL(reqWithHost("example.com"), "FREELLMAPI_PUBLIC_URL", "freellm")
		if got != "" {
			t.Fatalf("got %q, want empty (must not hand a ticket to a guessed third-party domain)", got)
		}
	})
}

// ── ⑤ cookie 域派生 ────────────────────────────────────────────────

func TestCookieSiteDomain(t *testing.T) {
	t.Run("declared site domain", func(t *testing.T) {
		withSiteDomain(t, "kxpms.cn")
		if got := cookieSiteDomain(reqWithHost("llm.kxpms.cn")); got != ".kxpms.cn" {
			t.Fatalf("got %q, want .kxpms.cn", got)
		}
	})

	t.Run("derived from request host", func(t *testing.T) {
		withSiteDomain(t, "")
		if got := cookieSiteDomain(reqWithHost("llm.kxpms.cn")); got != ".kxpms.cn" {
			t.Fatalf("got %q, want .kxpms.cn", got)
		}
	})

	// ★ 安全边界：本地 / IP ⇒ host-only（空），**不是**某个更宽的域。
	t.Run("localhost stays host-only", func(t *testing.T) {
		withSiteDomain(t, "")
		if got := cookieSiteDomain(reqWithHost("localhost:8781")); got != "" {
			t.Fatalf("got %q, want empty (host-only)", got)
		}
	})

	t.Run("ip literal stays host-only", func(t *testing.T) {
		withSiteDomain(t, "")
		if got := cookieSiteDomain(reqWithHost("127.0.0.1:8781")); got != "" {
			t.Fatalf("got %q, want empty (host-only)", got)
		}
	})

	t.Run("nil request stays host-only", func(t *testing.T) {
		withSiteDomain(t, "")
		if got := cookieSiteDomain(nil); got != "" {
			t.Fatalf("got %q, want empty (host-only)", got)
		}
	})
}

// ── ⑥ cookieDomain 的 env 覆盖优先级（既有契约不许回归）─────────────

func TestCookieDomain_EnvOverrideStillWins(t *testing.T) {
	// ★ 2026-12-05（L347 轮）：覆盖值与站点域**互换了角色**。
	//   ★ 本测试要守的是「**显式 env 覆盖优先于派生**」⇒ 派生层给出
	//   ★ ".example.com"（SITE_DOMAIN）、覆盖层给出 ".kxpms.cn" ⇒
	//   ★ 期望值仍是覆盖层的值 ⇒ 意图不变。
	//   ★ 为什么必须换：cookie 的 Domain 必须是请求 Host 的父域，
	//   ★ 而 ".example.com" 不是 "llm.kxpms.cn" 的父域 ⇒ 浏览器**直接拒收**
	//   ★ ⇒ 原断言守的是一个**送不回来的会话**（245 生产事故同型）。
	withSiteDomain(t, "example.com")
	t.Setenv("LLM_GATEWAY_COOKIE_DOMAIN", ".kxpms.cn")
	if got := cookieDomain(reqWithHost("llm.kxpms.cn")); got != ".kxpms.cn" {
		t.Fatalf("got %q, want .kxpms.cn (explicit env must win over derivation)", got)
	}
}

// ★★ 2026-12-05（L347 轮·245 生产事故复盘）：显式覆盖**也不能**覆盖成
// ★★ 浏览器拒收的域 —— 不匹配的 Domain ⇒ 降级 host-only。
func TestCookieDomain_MismatchedOverrideDegradesToHostOnly(t *testing.T) {
	withSiteDomain(t, "kxpms.cn")
	t.Setenv("LLM_GATEWAY_COOKIE_DOMAIN", ".example.com")
	if got := cookieDomain(reqWithHost("llm.kxpms.cn")); got != "" {
		t.Fatalf("got %q, want empty (a Domain the browser rejects must not be signed)", got)
	}
}

func TestCookieDomain_BlankEnvDisablesDerivation(t *testing.T) {
	withSiteDomain(t, "kxpms.cn")
	t.Setenv("LLM_GATEWAY_COOKIE_DOMAIN", "  ")
	if got := cookieDomain(reqWithHost("llm.kxpms.cn")); got != "" {
		t.Fatalf("got %q, want empty (blank env disables the domain scope)", got)
	}
}

// ── ⑦ 旧行为的回归证明：itestu.cn 部署仍然拿到 .itestu.cn ──────────
//
// ★ 这一条是**兼容性证明**：改掉硬编码不等于把现有部署改坏。
// ★ 旧实现对 llm.itestu.cn 返回 ".itestu.cn"；★ 新实现在「未声明站点域」
// ★ 时从 Host 推导出**同一个值** ⇒ ⇒ 211 现行部署不需要改任何配置。

func TestCookieDomain_ItestuDeploymentUnchanged(t *testing.T) {
	withSiteDomain(t, "")
	cases := map[string]string{
		"llm.itestu.cn":     ".itestu.cn",
		"freellm.itestu.cn": ".itestu.cn",
		"LLM.ITESTU.CN":     ".itestu.cn",
		"llm.itestu.cn:443": ".itestu.cn",
	}
	for host, want := range cases {
		if got := cookieDomain(reqWithHost(host)); got != want {
			t.Errorf("host=%q got %q want %q", host, got, want)
		}
	}
}

// ── ⑧ requestHost 的清洗 ───────────────────────────────────────────

func TestRequestHost(t *testing.T) {
	cases := []struct {
		host string
		want string
	}{
		{"llm.kxpms.cn", "llm.kxpms.cn"},
		{"LLM.KXPMS.CN", "llm.kxpms.cn"},
		{"llm.kxpms.cn:443", "llm.kxpms.cn"},
		{"llm.kxpms.cn.", "llm.kxpms.cn"},
		{"localhost:8781", "localhost"},
		{"", ""},
		{"not a host", ""},
	}
	for _, tc := range cases {
		if got := requestHost(reqWithHost(tc.host)); got != tc.want {
			t.Errorf("requestHost(%q) = %q, want %q", tc.host, got, tc.want)
		}
	}
}

// ── ⑥ 显式 env 的 URL 形态校验（2026-12-04 批判式审计轮）──────────────

// ★ 为什么这组负控存在：
//
//	显式 env（FREELLMAPI_PUBLIC_URL）会被原样拼进 302 的 Location ⇒
//	⇒ 它是【凭据交付地址】的一部分 ⇒ ⇒ 任何非 http/https 的形态都必须被拒。
//	★ 特别是 `javascript:` ⇒ 浏览器会执行 ⇒ 「配置误操作」直接升级成
//	★ 反射型 XSS ⇒ ⇒ 必须在**进入 Location 之前**就被拦下。
func TestSiblingServiceURL_RejectsMalformedEnv(t *testing.T) {
	malformed := []struct {
		name string
		raw  string
	}{
		{"javascript scheme", "javascript:alert(1)"},
		{"protocol relative", "//evil.example"},
		{"userinfo", "https://user:pass@freellm.example.org"},
		{"no scheme", "freellm.example.org"},
		{"crlf injection", "https://freellm.example.org\r\nX-Injected: 1"},
		{"not a url", "not a url"},
		{"file scheme", "file:///etc/passwd"},
	}

	// ★ ① 站点域也没声明时 ⇒ 非法 env 必须整体被忽略、结果为空（fail-closed）。
	for _, tc := range malformed {
		t.Run("rejected/"+tc.name, func(t *testing.T) {
			withSiteDomain(t, "")
			t.Setenv("FREELLMAPI_PUBLIC_URL", tc.raw)
			got := siblingServiceURL(reqWithHost("llm.kxpms.cn"), "FREELLMAPI_PUBLIC_URL", "freellm")
			if got != "" {
				t.Fatalf("got %q, want empty (a malformed explicit base URL must never become a landing address)", got)
			}
		})
	}

	// ★ ② 站点域合法时 ⇒ 非法 env 必须被【忽略】而不是被采用 ⇒ 结果是站点域
	// ★ 派生值（不是那个非法值）。
	t.Run("malformed env falls back to the declared site domain", func(t *testing.T) {
		withSiteDomain(t, "kxpms.cn")
		t.Setenv("FREELLMAPI_PUBLIC_URL", "javascript:alert(1)")
		got := siblingServiceURL(reqWithHost("llm.kxpms.cn"), "FREELLMAPI_PUBLIC_URL", "freellm")
		if got != "https://freellm.kxpms.cn" {
			t.Fatalf("got %q, want https://freellm.kxpms.cn (the malformed env must be ignored, not adopted)", got)
		}
	})
}
