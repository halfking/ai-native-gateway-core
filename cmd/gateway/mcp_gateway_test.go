// Package main —— mcp_gateway_test.go
//
// 主网关上的 MCP 网关接线验证：路由确实挂上了，且三道门的语义正确。
package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/admin"
	"github.com/kaixuan/llm-gateway-go/domains/authentication"
)

// newMCPTestMux 起一个只挂了 MCP 网关的 mux（不牵动主流程的其它依赖）。
func newMCPTestMux(t *testing.T) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	registerMCPGateway(mux, logger, nil, nil)
	return mux
}

func TestRegisterMCPGatewayMountsRoutes(t *testing.T) {
	mux := newMCPTestMux(t)

	// 数据面：无凭证 ⇒ 401（不是 404，说明路由已挂载且鉴权生效）。
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("POST /mcp without credential = %d, want 401", rec.Code)
	}

	// 运营看板：可匿名打开（数据要令牌才可见）。
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/mcp/admin", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /mcp/admin = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "MCP 网关运营看板") {
		t.Fatalf("dashboard body unexpected")
	}

	// 控制面：**未配置管理令牌** ⇒ 503（控制面不可用，而不是「无鉴权开放」）。
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/mcp/control/tools", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /mcp/control/tools without admin token configured = %d, want 503", rec.Code)
	}

	// 探针端点：公开可读（供 k8s 探针使用）。
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/mcp/control/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /mcp/control/healthz = %d, want 200", rec.Code)
	}

	// RFC 9728 受保护资源元数据。
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /.well-known/oauth-protected-resource = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "\"resource\"") {
		t.Fatalf("protected resource metadata unexpected: %s", rec.Body.String())
	}
}

func TestRegisterMCPGatewayDisabledByEnv(t *testing.T) {
	t.Setenv("MCP_GATEWAY_ENABLED", "false")
	mux := http.NewServeMux()
	registerMCPGateway(mux, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil)

	// 关闭 ⇒ 路径不挂载 ⇒ 404（语义＝未部署该子系统）。
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST /mcp when disabled = %d, want 404", rec.Code)
	}
}

func TestRegisterMCPGatewayControlPlaneRejectsWrongToken(t *testing.T) {
	t.Setenv("MCP_GATEWAY_ADMIN_TOKEN", "right-token")
	mux := http.NewServeMux()
	registerMCPGateway(mux, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil)

	// 令牌不对 ⇒ 401。
	req := httptest.NewRequest(http.MethodGet, "/mcp/control/tools", nil)
	req.Header.Set("X-Admin-Token", "wrong-token")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /mcp/control/tools with wrong token = %d, want 401", rec.Code)
	}

	// 令牌正确 ⇒ 200。
	req = httptest.NewRequest(http.MethodGet, "/mcp/control/tools", nil)
	req.Header.Set("X-Admin-Token", "right-token")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /mcp/control/tools with right token = %d, want 200", rec.Code)
	}
}

func TestRegisterMCPGatewayAcceptsOptionalSharedVerifier(t *testing.T) {
	t.Setenv("MCP_GATEWAY_ENABLED", "false")
	mux := http.NewServeMux()
	// A nil verifier keeps the standalone/test path on the existing ledger
	// behavior while proving the production registration seam is optional.
	registerMCPGateway(mux, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil, (*authentication.KeyVerifier)(nil))
}

// TestMCPControlAdminProxyInjectsServerToken — /api/admin/mcp/* 转发到 MCP
// 控制面时由服务端注入管理令牌，并剥离浏览器自带的凭据头。
func TestMCPControlAdminProxyInjectsServerToken(t *testing.T) {
	t.Setenv("MCP_GATEWAY_ADMIN_TOKEN", "server-token")
	mux := http.NewServeMux()
	gw := registerMCPGateway(mux, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil)
	if gw == nil {
		t.Fatal("mcp gateway not mounted")
	}
	proxy := newMCPControlAdminProxy(gw, "server-token")

	// 客户端伪造 Authorization / X-Admin-Token 不得阻断或替换服务端令牌。
	req := httptest.NewRequest(http.MethodGet, "/api/admin/mcp/tools", nil)
	req.Header.Set("Authorization", "Bearer bogus")
	req.Header.Set("X-Admin-Token", "wrong-token")
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/admin/mcp/tools = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"tools"`) {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}

	// 空令牌 ⇒ fail closed 503（不转发无认证请求）。
	noToken := newMCPControlAdminProxy(gw, "")
	rec = httptest.NewRecorder()
	noToken.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/admin/mcp/tools", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("proxy without admin token = %d, want 503", rec.Code)
	}
}

// TestMCPControlAdminProxyWiredBehindSuperAdminSession — 菜单入口背后的
// /api/admin/mcp/* 需要 super_admin 会话（无会话 401、tenant_admin 403）。
func TestMCPControlAdminProxyWiredBehindSuperAdminSession(t *testing.T) {
	t.Setenv("MCP_GATEWAY_ADMIN_TOKEN", "server-token")
	mux := http.NewServeMux()
	adminHandler := admin.NewHandler(nil, "test-secret", nil, nil)
	if registerMCPGateway(mux, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, adminHandler) == nil {
		t.Fatal("mcp gateway not mounted")
	}

	// 无会话 ⇒ 401（路由已挂 + 会话闸门生效）。
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/admin/mcp/tools", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/admin/mcp/tools without session = %d, want 401", rec.Code)
	}

	// tenant_admin ⇒ 403。
	taToken, _, err := admin.SignToken(42, "default", "tenant-admin", "tenant_admin", "test-secret", false)
	if err != nil {
		t.Fatalf("SignToken tenant_admin: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/admin/mcp/tools", nil)
	req.Header.Set("Authorization", "Bearer "+taToken)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("tenant_admin GET /api/admin/mcp/tools = %d, want 403", rec.Code)
	}

	// super_admin ⇒ 200。
	saToken, _, err := admin.SignToken(1, "default", "admin", "super_admin", "test-secret", false)
	if err != nil {
		t.Fatalf("SignToken super_admin: %v", err)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/admin/mcp/tools", nil)
	req.Header.Set("Authorization", "Bearer "+saToken)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("super_admin GET /api/admin/mcp/tools = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}

// TestMCPControlAdminProxyAuditExportHEADPreflight — cookie 会话的审计导出
// 下载链会先发 HEAD /api/admin/mcp/audit/export 预检（200 才触发同源下载）。
// Go ServeMux 的 "GET" 路由模式同时匹配 HEAD ⇒ 预检必须 200、带 NDJSON
// Content-Type 且真实 HTTP 响应无 body；未认证 HEAD 仍 401（预检不能放水）。
func TestMCPControlAdminProxyAuditExportHEADPreflight(t *testing.T) {
	t.Setenv("MCP_GATEWAY_ADMIN_TOKEN", "server-token")
	mux := http.NewServeMux()
	adminHandler := admin.NewHandler(nil, "test-secret", nil, nil)
	if registerMCPGateway(mux, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, adminHandler) == nil {
		t.Fatal("mcp gateway not mounted")
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// 无会话 HEAD ⇒ 401。
	resp, err := http.Head(srv.URL + "/api/admin/mcp/audit/export")
	if err != nil {
		t.Fatalf("unauth HEAD: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth HEAD audit/export = %d, want 401", resp.StatusCode)
	}

	saToken, _, err := admin.SignToken(1, "default", "admin", "super_admin", "test-secret", false)
	if err != nil {
		t.Fatalf("SignToken super_admin: %v", err)
	}

	// 会话 HEAD ⇒ 200、无 body、NDJSON Content-Type。
	req, _ := http.NewRequest(http.MethodHead, srv.URL+"/api/admin/mcp/audit/export", nil)
	req.Header.Set("Authorization", "Bearer "+saToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("HEAD audit/export: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HEAD audit/export = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/x-ndjson") {
		t.Fatalf("HEAD audit/export Content-Type = %q, want application/x-ndjson", ct)
	}
	if len(body) != 0 {
		t.Fatalf("HEAD audit/export returned %d body bytes, want 0", len(body))
	}

	// GET 同路径 ⇒ 200 + NDJSON（导出本体仍走 GET）。
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/api/admin/mcp/audit/export", nil)
	req.Header.Set("Authorization", "Bearer "+saToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET audit/export: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET audit/export = %d, want 200", resp.StatusCode)
	}
}
