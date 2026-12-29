package infraproxy

// route_map_test.go — gateway ↔ memora 路由映射契约测试
//
// ★ 为什么必须有这个测试 ★：
//
// 2026-12-29 审计发现：gateway 的 infrastructure proxy 最初用**前缀替换**
// 把 /api/v1/infrastructure/* 改写成 /api/mcp/infrastructure/*。但两端的路径
// 命名并**不一致**：
//
//	gateway: /api/v1/infrastructure/server?identifier=211   （单数 + query）
//	memora:  /api/mcp/infrastructure/servers/:identifier     （复数 + 路径参数）
//
// 前缀替换会产出 /api/mcp/infrastructure/server —— memora 上**不存在**的路径
// ⇒ 404。而当时的日志只会说 "infrastructure proxy initialized"，
// token 也确实签发成功 ⇒ 故障被完全掩盖。
//
// 本测试把「gateway 的哪条路由映射到 memora 的哪条路径」钉成契约，
// 让任何一侧改名/改形态时**在本地就红**，而不是等生产 404。

import (
	"net/http/httptest"
	"testing"
)

func TestMapToMemoraPath(t *testing.T) {
	cases := []struct {
		name     string
		method   string
		gwPath   string
		gwQuery  string
		wantPath string
		wantOK   bool
	}{
		{
			name:     "query 语义搜索",
			method:   "POST",
			gwPath:   "/api/v1/infrastructure/query",
			gwQuery:  "",
			wantPath: "/api/mcp/infrastructure/query",
			wantOK:   true,
		},
		{
			name:     "server 单数+query → servers 复数+路径参数",
			method:   "GET",
			gwPath:   "/api/v1/infrastructure/server",
			gwQuery:  "identifier=211",
			wantPath: "/api/mcp/infrastructure/servers/211",
			wantOK:   true,
		},
		{
			name:     "server 按 IP 查询",
			method:   "GET",
			gwPath:   "/api/v1/infrastructure/server",
			gwQuery:  "identifier=192.168.31.211",
			wantPath: "/api/mcp/infrastructure/servers/192.168.31.211",
			wantOK:   true,
		},
		{
			name:     "service 单数+query → services 复数+路径参数",
			method:   "GET",
			gwPath:   "/api/v1/infrastructure/service",
			gwQuery:  "name=memora",
			wantPath: "/api/mcp/infrastructure/services/memora",
			wantOK:   true,
		},
		{
			name:     "database 路径同名，query 原样保留",
			method:   "GET",
			gwPath:   "/api/v1/infrastructure/database",
			gwQuery:  "server=211&type=postgresql",
			wantPath: "/api/mcp/infrastructure/databases",
			wantOK:   true,
		},
		{
			name:     "health",
			method:   "GET",
			gwPath:   "/api/v1/infrastructure/health",
			gwQuery:  "",
			wantPath: "/api/mcp/infrastructure/health",
			wantOK:   true,
		},
		{
			name:    "server 缺 identifier → 拒绝",
			method:  "GET",
			gwPath:  "/api/v1/infrastructure/server",
			gwQuery: "",
			wantOK:  false,
		},
		{
			name:    "service 缺 name → 拒绝",
			method:  "GET",
			gwPath:  "/api/v1/infrastructure/service",
			gwQuery: "",
			wantOK:  false,
		},
		{
			name:    "database 缺 server → 拒绝",
			method:  "GET",
			gwPath:  "/api/v1/infrastructure/database",
			gwQuery: "type=postgresql",
			wantOK:  false,
		},
		{
			name:    "未知子路径 → 拒绝",
			method:  "GET",
			gwPath:  "/api/v1/infrastructure/unknown",
			gwQuery: "",
			wantOK:  false,
		},
		{
			name:    "非 infrastructure 前缀 → 拒绝",
			method:  "GET",
			gwPath:  "/api/v1/other/server",
			gwQuery: "identifier=211",
			wantOK:  false,
		},
		{
			name:    "方法不匹配（GET /query）→ 拒绝",
			method:  "GET",
			gwPath:  "/api/v1/infrastructure/query",
			gwQuery: "",
			wantOK:  false,
		},
		{
			name:    "方法不匹配（POST /server）→ 拒绝",
			method:  "POST",
			gwPath:  "/api/v1/infrastructure/server",
			gwQuery: "identifier=211",
			wantOK:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target := tc.gwPath
			if tc.gwQuery != "" {
				target += "?" + tc.gwQuery
			}
			req := httptest.NewRequest(tc.method, target, nil)

			got, ok := mapToMemoraPath(req)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (path=%q query=%q)", ok, tc.wantOK, tc.gwPath, tc.gwQuery)
			}
			if !tc.wantOK {
				return
			}
			if got != tc.wantPath {
				t.Fatalf("mapped path = %q, want %q", got, tc.wantPath)
			}
		})
	}
}

// TestMapToMemoraPathEscapesIdentifier 钉住路径参数必须做 URL 转义 ——
// 否则带斜杠/空格的 identifier 会**注入**到 memora 的路由结构里。
func TestMapToMemoraPathEscapesIdentifier(t *testing.T) {
	req := httptest.NewRequest("GET", "/api/v1/infrastructure/server?identifier=a%2Fb", nil)

	got, ok := mapToMemoraPath(req)
	if !ok {
		t.Fatal("expected mapping to succeed")
	}
	if got != "/api/mcp/infrastructure/servers/a%2Fb" {
		t.Fatalf("identifier not escaped: %q", got)
	}
}
