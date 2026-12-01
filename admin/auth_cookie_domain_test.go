package admin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func unsetCookieDomainEnv(t *testing.T) {
	t.Helper()
	prev, had := os.LookupEnv("LLM_GATEWAY_COOKIE_DOMAIN")
	_ = os.Unsetenv("LLM_GATEWAY_COOKIE_DOMAIN")
	t.Cleanup(func() {
		if had {
			_ = os.Setenv("LLM_GATEWAY_COOKIE_DOMAIN", prev)
		} else {
			_ = os.Unsetenv("LLM_GATEWAY_COOKIE_DOMAIN")
		}
	})
}

func TestCookieDomain_EnvOverrideWins(t *testing.T) {
	t.Setenv("LLM_GATEWAY_COOKIE_DOMAIN", ".example.com")
	req := httptest.NewRequest(http.MethodGet, "https://llm.itestu.cn/", nil)
	req.Host = "llm.itestu.cn"
	if got := cookieDomain(req); got != ".example.com" {
		t.Fatalf("got %q want .example.com", got)
	}
}

func TestCookieDomain_EmptyEnvDisablesHeuristic(t *testing.T) {
	t.Setenv("LLM_GATEWAY_COOKIE_DOMAIN", "  ")
	req := httptest.NewRequest(http.MethodGet, "https://llm.itestu.cn/", nil)
	req.Host = "llm.itestu.cn"
	if got := cookieDomain(req); got != "" {
		t.Fatalf("blank override should disable, got %q", got)
	}
}

// ★★★ 2026-12-02（FreeLLM 入口域可配置化轮）：本测试**原名**
// TestCookieDomain_ItestuHeuristicWhenEnvAbsent，断言的是「cookie 域只认
// `.itestu.cn` 后缀」这条**已被废除的硬编码契约** ⇒ 断言整体重写。
//
// ★★ 但它原本要守的不变量**必须保留**（否则是「为了让测试过而改掉要守的
// ★★ 东西」⇒ 那是最坏的一种改法）★★：
//
//	★★ 原意图：★ cookie 域**不得**落到「看起来像它estu.cn 但其实不是」
//	★★   的域上 —— 旧实现靠 `strings.HasSuffix(h, ".itestu.cn")` 判定，
//	★★   而 "evil-itestu.cn" / "notitestu.cn" 这两个用例正是它的**反例**
//	★★   （它们以 itestu.cn 结尾但不是它的子域 ⇒ 必须退回 host-only）。
//
// ★★★ 改造后的形态（2026-12-02）：★★
//
//	★★★ 判据从「后缀白名单」换成「public suffix list 判注册域」⇒
//	★★★ ★ "evil-itestu.cn" 的注册域**就是 evil-itestu.cn** ⇒ 派生出
//	★★★ ★ ".evil-itestu.cn"（它自己家的域）⇒ ★★ 而**不是** ".itestu.cn"。
//	★★★ ★★ 这比旧行为**更正确**：★ 旧行为对这个 host 退成 host-only，
//	★★★ ★★ 而它自己的注册域完全可以共享 ⇒ ★★ 少一次重新登录。
//	★★★ ★★ 而「不许拿到 itestu.cn 的域」这条不变量**由本测试继续守** ——
//	★★★ ★★ 期望值从 "" 改成 ".evil-itestu.cn" ⇒ ★★ 若派生退化成
//	★★★ ★★ ".itestu.cn" ⇒ 本测试立刻红（★ 那才是真正的越权）。
func TestCookieDomain_ItestuHeuristicWhenEnvAbsent(t *testing.T) {
	unsetCookieDomainEnv(t)
	cases := []struct {
		host string
		want string
	}{
		{"llm.itestu.cn", ".itestu.cn"},
		{"freellm.itestu.cn", ".itestu.cn"},
		{"LLM.ITESTU.CN", ".itestu.cn"},
		{"llm.itestu.cn:443", ".itestu.cn"},
		{"itestu.cn", ".itestu.cn"},
		// ★ 这两条是本测试的**核心反例**：它们的名字以 itestu.cn 结尾，
		// 但**不是** itestu.cn 的子域 ⇒ 派生必须给出**它们自己的**注册域，
		// 绝不能是 ".itestu.cn"。
		{"evil-itestu.cn", ".evil-itestu.cn"},
		{"notitestu.cn", ".notitestu.cn"},
		// ★ 推不出注册域 ⇒ host-only（空）。
		{"localhost", ""},
		{"127.0.0.1:8781", ""},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "https://x/", nil)
		req.Host = tc.host
		if got := cookieDomain(req); got != tc.want {
			t.Fatalf("host=%q got %q want %q", tc.host, got, tc.want)
		}
	}
	if got := cookieDomain(nil); got != "" {
		t.Fatalf("nil request: got %q", got)
	}
}

// ★ 越权反例（独立成一条，让「不许拿到别人的域」这件事显式可见）：
// ★ 任何形如 "X-itestu.cn" 的 host，cookie 域都**不得**是 ".itestu.cn"。
func TestCookieDomain_NeverLeaksToSuffixLookalikes(t *testing.T) {
	unsetCookieDomainEnv(t)
	for _, host := range []string{"evil-itestu.cn", "notitestu.cn", "x-itestu.cn", "a.b-itestu.cn"} {
		req := httptest.NewRequest(http.MethodGet, "https://x/", nil)
		req.Host = host
		got := cookieDomain(req)
		if got == ".itestu.cn" {
			t.Fatalf("host=%q got %q ⇒ cookie 域泄漏到了 itestu.cn", host, got)
		}
	}
}

// domainAttrOK accepts Go net/http's RFC6265 serialization which strips a
// leading dot from Cookie.Domain while still scoping to the eTLD+1.
func domainAttrOK(cDomain, raw, wantWithDot string) bool {
	wantBare := strings.TrimPrefix(wantWithDot, ".")
	if cDomain == wantWithDot || cDomain == wantBare {
		return true
	}
	return strings.Contains(raw, "Domain="+wantWithDot) || strings.Contains(raw, "Domain="+wantBare)
}

func TestSetSessionCookie_SetsDomainAttribute(t *testing.T) {
	unsetCookieDomainEnv(t)
	t.Setenv("LLM_GATEWAY_COOKIE_SECURE", "true")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "https://llm.itestu.cn/api/auth/token", nil)
	req.Host = "llm.itestu.cn"
	setSessionCookie(rec, req, "jwt-token", time.Now().Add(time.Hour))
	raw := rec.Header().Get("Set-Cookie")
	c := rec.Result().Cookies()[0]
	if !domainAttrOK(c.Domain, raw, ".itestu.cn") {
		t.Fatalf("Domain=%q raw=%s", c.Domain, raw)
	}
}

func TestClearSessionCookie_SetsDomainAttribute(t *testing.T) {
	unsetCookieDomainEnv(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "https://llm.itestu.cn/api/auth/logout", nil)
	req.Host = "llm.itestu.cn"
	clearSessionCookie(rec, req)
	raw := rec.Header().Get("Set-Cookie")
	c := rec.Result().Cookies()[0]
	if c.MaxAge >= 0 && !strings.Contains(raw, "Max-Age=0") {
		// Go may surface MaxAge=0 for deletion in Result().Cookies().
	}
	if c.MaxAge != -1 && c.MaxAge != 0 {
		t.Fatalf("clear MaxAge=%d raw=%s", c.MaxAge, raw)
	}
	if !domainAttrOK(c.Domain, raw, ".itestu.cn") {
		t.Fatalf("clear Domain=%q raw=%s", c.Domain, raw)
	}
}

func TestSetSessionCookieRemember_SetsDomain(t *testing.T) {
	unsetCookieDomainEnv(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "https://llm.itestu.cn/api/auth/token", nil)
	req.Host = "llm.itestu.cn"
	setSessionCookieRemember(rec, req, "jwt-token", time.Now().Add(24*time.Hour), false)
	raw := rec.Header().Get("Set-Cookie")
	c := rec.Result().Cookies()[0]
	if !domainAttrOK(c.Domain, raw, ".itestu.cn") {
		t.Fatalf("remember=false Domain=%q raw=%s", c.Domain, raw)
	}
}
