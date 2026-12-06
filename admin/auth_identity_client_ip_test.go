package admin

// auth_identity_client_ip_test.go —— 「审计条目里的 client_ip」的**钉测**
// （★ 2026-12-06 L361 轮 ★）。
//
// ★★ 为什么需要这组钉测（★ 一条真机实测坐实的既有缺陷 ★★）★★
//
//	★ 原实现 ★ `admin/settings.go:486#authIdentity` ★ 取 ★ `ip = r.RemoteAddr` ★
//	★ ⇒ ★ 而 nginx 与网关【同机】⇒ ★ 审计里记下的永远是【nginx 的地址】★
//	★ ⇒ ★ 而且它【带临时端口】⇒ ★ 同一个人每次操作都产生一个新值 ★
//	★ ⇒ ★ ⇒ ★ 【⇒ 按 IP 聚合审计彻底不可用、★ 且看到的是反代、不是人】 ★
//
// ★ 而【真实客户端 IP 是拿得到的】★：★ `middleware.OriginMiddleware` 已按
// ★ trusted-proxy 策略解析出真实客户端 IP 并放进 ctx（★ `origin.client_ip` ★）★
//
// ★★ 本组钉测守三件事 ★★
//	① 优先用中间件算出的真实客户端 IP（★ 而不是 RemoteAddr ★）
//	② 中间件没结论时【回落】RemoteAddr（★ 保持旧行为、★ 不留空 ★）
//	③ 回落时【保留旧形态】（★ 含端口 ★）—— ★ 这是与 ① 的**刻意区别** ★
//	   （★ 因为 ① 的值已是【纯 IP】、★ 而 RemoteAddr 带端口 ★）

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestAuthIdentity_PrefersMiddlewareClientIP 守住「优先用中间件的真实客户端 IP」。
func TestAuthIdentity_PrefersMiddlewareClientIP(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/admin/settings", nil)
	r.RemoteAddr = "172.21.0.1:40050" // ★ nginx/网桥地址（★ 旧实现会记这个 ★）
	// ★ 模拟中间件已解析出真实客户端 IP（★ 与 middleware 的 ctx key 同名 ★）
	ctx := context.WithValue(r.Context(), "origin.client_ip", "100.106.190.139")
	r = r.WithContext(ctx)

	_, _, ip := authIdentity(r)
	if ip != "100.106.190.139" {
		t.Fatalf("client_ip = %q, want the middleware-resolved 100.106.190.139 "+
			"(the peer address is the reverse proxy, not the person)", ip)
	}
}

// TestAuthIdentity_FallsBackToRemoteAddr 守住「中间件没结论 ⇒ 回落 RemoteAddr」。
func TestAuthIdentity_FallsBackToRemoteAddr(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/admin/settings", nil)
	r.RemoteAddr = "203.0.113.9:51234"

	_, _, ip := authIdentity(r)
	if ip != "203.0.113.9:51234" {
		t.Fatalf("client_ip = %q, want the RemoteAddr fallback (must never be empty)", ip)
	}
}

// TestAuthIdentity_MiddlewareValueHasNoPort 守住「中间件那条路的值是【纯 IP】」。
//
// ★ 而这不是洁癖：★ RemoteAddr 带临时端口、★ 同一人每次都不同；
// ★ 而中间件解析出的值是纯 IP ⇒ ★ 【按 IP 聚合才有意义】★
func TestAuthIdentity_MiddlewareValueHasNoPort(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/admin/settings", nil)
	r.RemoteAddr = "172.21.0.1:40050"
	ctx := context.WithValue(r.Context(), "origin.client_ip", "100.106.190.139")
	r = r.WithContext(ctx)

	_, _, ip := authIdentity(r)
	if ip == "172.21.0.1:40050" {
		t.Fatalf("client_ip = %q, want the middleware value (the peer address carries a "+
			"changing ephemeral port, which breaks per-IP aggregation)", ip)
	}
	if len(ip) == 0 || ip[len(ip)-1] == ':' {
		t.Fatalf("client_ip = %q, want a bare IP without a port suffix", ip)
	}
}

// TestAuthIdentity_EmptyMiddlewareValueFallsBack 守住「中间件值为空 ⇒ 回落」。
func TestAuthIdentity_EmptyMiddlewareValueFallsBack(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/admin/settings", nil)
	r.RemoteAddr = "203.0.113.9:51234"
	ctx := context.WithValue(r.Context(), "origin.client_ip", "")
	r = r.WithContext(ctx)

	_, _, ip := authIdentity(r)
	if ip != "203.0.113.9:51234" {
		t.Fatalf("client_ip = %q, want the RemoteAddr fallback", ip)
	}
}
