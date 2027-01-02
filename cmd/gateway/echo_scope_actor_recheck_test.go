package main

// echo_scope_actor_recheck_test.go —— Echo 侧请求期本地授权复核（main_jwt_middleware.go）的判据。
//
// 钉住语义：
//   ① Echo 中间件把 (ctx, db, AuthContext, method, path) 交给共享入口
//      admin.RecheckActorForRequest（与 ServeMux 侧 currentScopeActor 同一条尺子）；
//   ② admin.ErrScopeActorDenied（含 %w 包装）⇒ 403 且文案逐字与 ServeMux 一致；
//   ③ 其它错误 ⇒ 500（不向客户端泄漏底层错误），handler 不执行；
//   ④ 改密吊销 401 先于复核（既有策略不被降级）；
//   ⑤ 源码合同门钉住「确实接的是 admin 入口、且顺序没被改回」。

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/labstack/echo/v5"

	"github.com/kaixuan/llm-gateway-go/admin"
)

type echoScopeCall struct {
	method string
	path   string
	auth   *admin.AuthContext
}

func echoScopeStub(t *testing.T, fn func(ctx context.Context, db *pgxpool.Pool, a *admin.AuthContext, method, path string) error) {
	t.Helper()
	old := jwtScopeActorRecheck
	jwtScopeActorRecheck = fn
	t.Cleanup(func() { jwtScopeActorRecheck = old })
}

func echoScopeToken(t *testing.T, role string, roles []string) string {
	t.Helper()
	issuedAt := time.Now().Add(-time.Minute)
	claims := admin.JWTClaims{
		UserID:   42,
		TenantID: "acme",
		Username: "alice",
		Role:     role,
		Roles:    roles,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(issuedAt.Add(24 * time.Hour)),
			IssuedAt:  jwt.NewNumericDate(issuedAt),
			Issuer:    "llm-gateway",
			Audience:  jwt.ClaimStrings{admin.AudienceName},
		},
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(r1039JWTSecret))
	if err != nil {
		t.Fatalf("签 token 失败: %v", err)
	}
	return signed
}

func echoScopeEcho(db *pgxpool.Pool, reached *bool) *echo.Echo {
	e := echo.New()
	e.Use(newJWTMiddleware(r1039JWTSecret, db))
	ok := func(c *echo.Context) error {
		*reached = true
		return c.JSON(http.StatusOK, map[string]string{"ok": "yes"})
	}
	e.POST("/api/admin/licenses", ok)
	e.GET("/api/admin/licenses", ok)
	e.POST("/api/tenant/anything", ok)
	return e
}

func TestEchoScopeRecheckAllowsAndForwardsActor(t *testing.T) {
	var calls []echoScopeCall
	echoScopeStub(t, func(_ context.Context, _ *pgxpool.Pool, a *admin.AuthContext, method, path string) error {
		calls = append(calls, echoScopeCall{method: method, path: path, auth: a})
		return nil
	})
	reached := false
	e := echoScopeEcho(nil, &reached)
	req := httptest.NewRequest(http.MethodPost, "/api/admin/licenses", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+echoScopeToken(t, "super_admin", []string{"super_admin", "tenant_admin"}))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || !reached {
		t.Fatalf("复核放行应到达 handler，实际 HTTP %d reached=%v", rec.Code, reached)
	}
	if len(calls) != 1 {
		t.Fatalf("复核入口应被调用 1 次，实际 %d", len(calls))
	}
	c := calls[0]
	if c.method != http.MethodPost || c.path != "/api/admin/licenses" {
		t.Fatalf("传给复核入口的方法/路径不对：%s %s", c.method, c.path)
	}
	if c.auth == nil {
		t.Fatal("传给复核入口的 AuthContext 为 nil")
	}
	if c.auth.UserID != 42 || c.auth.TenantID != "acme" || c.auth.Username != "alice" ||
		c.auth.Role != "super_admin" || !c.auth.IsJWT {
		t.Fatalf("AuthContext 字段不对：%+v", c.auth)
	}
	if strings.Join(c.auth.Roles, ",") != "super_admin,tenant_admin" {
		t.Fatalf("多角色有效集未透传：%v", c.auth.Roles)
	}
}

func TestEchoScopeRecheckDeniedReturns403(t *testing.T) {
	echoScopeStub(t, func(context.Context, *pgxpool.Pool, *admin.AuthContext, string, string) error {
		return fmt.Errorf("demoted locally: %w", admin.ErrScopeActorDenied)
	})
	reached := false
	e := echoScopeEcho(nil, &reached)
	req := httptest.NewRequest(http.MethodPost, "/api/admin/licenses", nil)
	req.Header.Set("Authorization", "Bearer "+echoScopeToken(t, "super_admin", nil))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("复核拒绝必须 403，实际 HTTP %d：%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "account or permissions changed; please sign in again") {
		t.Fatalf("403 文案必须与 ServeMux 一致，实际：%s", rec.Body.String())
	}
	if reached {
		t.Fatal("复核拒绝的请求不得到达 handler")
	}
}

func TestEchoScopeRecheckBackendErrorReturns500WithoutLeak(t *testing.T) {
	echoScopeStub(t, func(context.Context, *pgxpool.Pool, *admin.AuthContext, string, string) error {
		return errors.New("db down secret dsn detail")
	})
	reached := false
	e := echoScopeEcho(nil, &reached)
	req := httptest.NewRequest(http.MethodPost, "/api/tenant/anything", nil)
	req.Header.Set("Authorization", "Bearer "+echoScopeToken(t, "super_admin", nil))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("后端错误必须 500，实际 HTTP %d：%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "failed to verify current account") {
		t.Fatalf("500 正文应给出通用错误，实际：%s", body)
	}
	if strings.Contains(body, "secret dsn detail") {
		t.Fatalf("500 正文泄漏了底层错误：%s", body)
	}
	if reached {
		t.Fatal("复核失败的请求不得到达 handler")
	}
}

func TestEchoScopeRecheckSkippedWhenRevoked(t *testing.T) {
	r1039RevocationStub(t, func(context.Context, *pgxpool.Pool, int, time.Time) bool { return true })
	scopeCalls := 0
	echoScopeStub(t, func(context.Context, *pgxpool.Pool, *admin.AuthContext, string, string) error {
		scopeCalls++
		return nil
	})
	reached := false
	e := echoScopeEcho(nil, &reached)
	req := httptest.NewRequest(http.MethodPost, "/api/admin/licenses", nil)
	req.Header.Set("Authorization", "Bearer "+echoScopeToken(t, "super_admin", nil))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("已吊销会话必须 401，实际 HTTP %d：%s", rec.Code, rec.Body.String())
	}
	if scopeCalls != 0 {
		t.Fatalf("吊销先于复核：吊销命中时不应再调复核入口（调用 %d 次）", scopeCalls)
	}
	if reached {
		t.Fatal("已吊销会话不得到达 handler")
	}
}

func TestEchoScopeRecheckSafeReadStillDelegates(t *testing.T) {
	var gotMethod, gotPath string
	echoScopeStub(t, func(_ context.Context, _ *pgxpool.Pool, _ *admin.AuthContext, method, path string) error {
		gotMethod, gotPath = method, path
		return nil
	})
	reached := false
	e := echoScopeEcho(nil, &reached)
	req := httptest.NewRequest(http.MethodGet, "/api/admin/licenses", nil)
	req.Header.Set("Authorization", "Bearer "+echoScopeToken(t, "super_admin", nil))
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || !reached {
		t.Fatalf("GET 应到达 handler，实际 HTTP %d reached=%v", rec.Code, reached)
	}
	if gotMethod != http.MethodGet || gotPath != "/api/admin/licenses" {
		t.Fatalf("安全方法的 method/path 也应原样交给共享谓词入口：%s %s", gotMethod, gotPath)
	}
}

// TestEchoScopeRecheckWiringSourceGate 是源码合同门：行为测试用桩替换了入口，
// 若中间件把接线删除/改回只看 claim，桩测试仍可能通过——这里同时钉住
// 「生产绑定是 admin.RecheckActorForRequest」与「复核在改密吊销之后」。
func TestEchoScopeRecheckWiringSourceGate(t *testing.T) {
	raw, err := os.ReadFile("main_jwt_middleware.go")
	if err != nil {
		t.Fatalf("read main_jwt_middleware.go: %v", err)
	}
	src := string(raw)
	const binding = "var jwtScopeActorRecheck = admin.RecheckActorForRequest"
	if !strings.Contains(src, binding) {
		t.Fatalf("main_jwt_middleware.go 缺少生产绑定: %s", binding)
	}
	const call = "jwtScopeActorRecheck(c.Request().Context(), db, authCtx, c.Request().Method, c.Request().URL.Path)"
	ci := strings.Index(src, call)
	if ci < 0 {
		t.Fatalf("main_jwt_middleware.go 未调用共享复核入口: %s", call)
	}
	if !strings.Contains(src, "errors.Is(err, admin.ErrScopeActorDenied)") {
		t.Fatal("main_jwt_middleware.go 未把 admin.ErrScopeActorDenied 映射为 403")
	}
	ri := strings.Index(src, "jwtRevocationProbe(c.Request().Context(), db, claims.UserID, issuedAt)")
	if ri < 0 {
		t.Fatal("main_jwt_middleware.go 缺少改密吊销探测调用")
	}
	if ri > ci {
		t.Fatal("顺序错误：改密吊销探测必须在请求期复核之前（否则已吊销会话会先走复核）")
	}
}
