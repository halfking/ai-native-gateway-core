package admin

// auth_client_ip_test.go —— 「登录限流／验证码闸门用的客户端 IP」的**钉测**
// （★ 2026-12-06 L361 轮 ★）。
//
// ★★ 为什么需要这组钉测（★ 一条真缺陷 ★★）★★
//
//	★ `clientIPFromRequest` 原先**无条件**信 X-Forwarded-For 的**左most** ★
//	★ 而 nginx 用 ★ `$proxy_add_x_forwarded_for` ★ ⇒ **左most 由客户端控制** ★
//	★ ⇒ ★ 实测（★ 245／154 两台 ★）：★ 每次换伪造 XFF 连错 ⇒ **连错 6 次全是 401** ★
//	★ ⇒ ⇒ **验证码闸门可被完全绕过** ★
//
// ★★ 而【正确的判定仓内早就有】★★：★ `middleware.OriginMiddleware#resolveClientIP`
// ★ ——「仅当直接 TCP 对端在 trusted-proxy allowlist 内才信 XFF」★
//
// ★★ 本组钉测守的是【三层】★★
//	① 伪造 XFF **不能**改变计数桶（★ 修复的核心 ★）
//	② 修复后**优先**用中间件的判定（★ 而非自己再解析一遍 ★）
//	③ 中间件不可用时回落到 RemoteAddr（★ **绝不**无条件信 XFF ★）

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestClientIPFromRequest_IgnoresSpoofedXFF 守住「伪造 XFF 不能改变计数桶」。
//
// ★ 而这是本轮缺陷的核心形态 ★
func TestClientIPFromRequest_IgnoresSpoofedXFF(t *testing.T) {
	cases := []struct {
		name string
		xff  string
		xri  string
	}{
		{"XFF 左most 伪造", "203.0.113.77", ""},
		{"XFF 单值伪造", "198.51.100.9", ""},
		{"X-Real-IP 伪造", "", "203.0.113.88"},
		{"XFF 与 X-Real-IP 都伪造", "203.0.113.77", "203.0.113.88"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/auth/token", nil)
			r.RemoteAddr = "10.0.0.7:54321"
			if tc.xff != "" {
				r.Header.Set("X-Forwarded-For", tc.xff)
			}
			if tc.xri != "" {
				r.Header.Set("X-Real-IP", tc.xri)
			}

			got := clientIPFromRequest(r)
			// ★ 未经中间件判定时 ⇒ 必须回落到直接对端、★ 而不是伪造的头 ★
			if got != "10.0.0.7" {
				t.Fatalf("clientIPFromRequest = %q, want the peer address 10.0.0.7 "+
					"(a spoofed XFF/X-Real-IP must not change the bucket)", got)
			}
		})
	}
}

// TestClientIPFromRequest_PrefersMiddlewareVerdict 守住
// 「优先用中间件的 trusted-proxy 判定」。
func TestClientIPFromRequest_PrefersMiddlewareVerdict(t *testing.T) {
	// ★ 构造一个带 origin.client_ip 的请求（★ 模拟中间件已解析出结果 ★）
	r := httptest.NewRequest(http.MethodPost, "/api/auth/token", nil)
	r.RemoteAddr = "10.0.0.7:54321"
	r.Header.Set("X-Forwarded-For", "203.0.113.77")
	// ★ 中间件的 ctx key 是字符串 "origin.client_ip"（★ middleware/origin_mw.go ★）
	// ★ 这里用**同一个 key** 造出「中间件已解析出结果」的形态 ★
	ctx := context.WithValue(r.Context(), "origin.client_ip", "198.51.100.5")
	r = r.WithContext(ctx)

	got := clientIPFromRequest(r)
	if got != "198.51.100.5" {
		t.Fatalf("clientIPFromRequest = %q, want the middleware-resolved 198.51.100.5", got)
	}
}

// TestClientIPFromRequest_FallsBackToRemoteAddr 守住「中间件没结论 ⇒ RemoteAddr」。
func TestClientIPFromRequest_FallsBackToRemoteAddr(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/auth/token", nil)
	r.RemoteAddr = "10.0.0.7:54321"

	got := clientIPFromRequest(r)
	if got != "10.0.0.7" {
		t.Fatalf("clientIPFromRequest = %q, want 10.0.0.7", got)
	}
}

// TestClientIPFromRequest_NilRequest 守住「nil 请求不炸」。
func TestClientIPFromRequest_NilRequest(t *testing.T) {
	if got := clientIPFromRequest(nil); got != "" {
		t.Fatalf("clientIPFromRequest(nil) = %q, want empty", got)
	}
}
