package main

// must_change_password_echo_test.go — Echo 侧 MustChangePassword 闸判据。
//
// 覆盖：
//   ① must_change_password=true 访问 /api/admin/*（POST/GET）与 /api/tenant/*
//      ⇒ 403、扁平 JSON {"error": admin.PasswordChangeRequiredMessage}、handler
//      不执行、范围复核不执行（闸先于复核）；
//   ② 白名单三条精确路径（me / change-password / logout）放行（测试自行注册，
//      生产这些路由由 ServeMux 提供）；
//   ③ 白名单前缀变体（/api/auth/me/extra）不放行（精确匹配）；
//   ④ must=false 行为不变（放行并照常复核）；
//   ⑤ 源码合同门：改密闸位于吊销探测之后、范围复核之前，且使用共享谓词与文案。

import (
	"context"
	"encoding/json"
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

const mustChangeEchoSecret = "echo-must-change-test-secret"

func mustChangeStubDeps(t *testing.T, scopeCalls *int) {
	t.Helper()
	oldRev := jwtRevocationProbe
	jwtRevocationProbe = func(context.Context, *pgxpool.Pool, int, time.Time) bool { return false }
	t.Cleanup(func() { jwtRevocationProbe = oldRev })
	oldScope := jwtScopeActorRecheck
	jwtScopeActorRecheck = func(context.Context, *pgxpool.Pool, *admin.AuthContext, string, string) error {
		*scopeCalls++
		return nil
	}
	t.Cleanup(func() { jwtScopeActorRecheck = oldScope })
}

func mustChangeEchoToken(t *testing.T, role string, must bool) string {
	t.Helper()
	issuedAt := time.Now().Add(-time.Minute)
	claims := admin.JWTClaims{
		UserID:             42,
		TenantID:           "acme",
		Username:           "alice",
		Role:               role,
		Roles:              []string{role},
		MustChangePassword: must,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(issuedAt.Add(24 * time.Hour)),
			IssuedAt:  jwt.NewNumericDate(issuedAt),
			Issuer:    "llm-gateway",
			Audience:  jwt.ClaimStrings{admin.AudienceName},
		},
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(mustChangeEchoSecret))
	if err != nil {
		t.Fatalf("签 token 失败: %v", err)
	}
	return signed
}

func mustChangeEcho(reached *int) *echo.Echo {
	e := echo.New()
	e.Use(newJWTMiddleware(mustChangeEchoSecret, nil))
	ok := func(c *echo.Context) error {
		*reached++
		return c.JSON(http.StatusOK, map[string]string{"ok": "yes"})
	}
	e.POST("/api/admin/licenses", ok)
	e.GET("/api/admin/licenses", ok)
	e.GET("/api/tenant/license/status", ok)
	e.GET("/api/auth/me", ok)
	e.POST("/api/auth/change-password", ok)
	e.POST("/api/auth/logout", ok)
	return e
}

func mustChangeServe(e *echo.Echo, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func TestEchoJWTMustChangePasswordBlocksNonWhitelisted(t *testing.T) {
	var scopeCalls int
	mustChangeStubDeps(t, &scopeCalls)
	var reached int
	e := mustChangeEcho(&reached)
	adminToken := mustChangeEchoToken(t, "super_admin", true)
	tenantToken := mustChangeEchoToken(t, "tenant_admin", true)
	for _, tc := range []struct {
		name, method, path, token string
	}{
		{"admin POST", http.MethodPost, "/api/admin/licenses", adminToken},
		{"admin GET", http.MethodGet, "/api/admin/licenses", adminToken},
		{"tenant GET", http.MethodGet, "/api/tenant/license/status", tenantToken},
	} {
		reached, scopeCalls = 0, 0
		rec := mustChangeServe(e, tc.method, tc.path, tc.token)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: status=%d want 403 body=%s", tc.name, rec.Code, rec.Body.String())
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Errorf("%s: body is not flat JSON error: %s", tc.name, rec.Body.String())
		} else if body["error"] != admin.PasswordChangeRequiredMessage {
			t.Errorf("%s: error=%q want %q", tc.name, body["error"], admin.PasswordChangeRequiredMessage)
		}
		if reached != 0 {
			t.Errorf("%s: handler must not run", tc.name)
		}
		if scopeCalls != 0 {
			t.Errorf("%s: scope recheck must not run after must-change gate (calls=%d)", tc.name, scopeCalls)
		}
	}
}

func TestEchoJWTMustChangePasswordAllowsWhitelistExactPaths(t *testing.T) {
	var scopeCalls int
	mustChangeStubDeps(t, &scopeCalls)
	var reached int
	e := mustChangeEcho(&reached)
	token := mustChangeEchoToken(t, "super_admin", true)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/auth/me"},
		{http.MethodPost, "/api/auth/change-password"},
		{http.MethodPost, "/api/auth/logout"},
	} {
		reached, scopeCalls = 0, 0
		rec := mustChangeServe(e, tc.method, tc.path, token)
		if rec.Code != http.StatusOK || reached != 1 {
			t.Errorf("%s %s: status=%d reached=%d want 200/1 body=%s", tc.method, tc.path, rec.Code, reached, rec.Body.String())
		}
		if scopeCalls != 1 {
			t.Errorf("%s %s: scope recheck calls=%d want 1", tc.method, tc.path, scopeCalls)
		}
	}
}

func TestEchoJWTMustChangePasswordRejectsPrefixVariant(t *testing.T) {
	var scopeCalls int
	mustChangeStubDeps(t, &scopeCalls)
	var reached int
	e := mustChangeEcho(&reached)
	// Register the prefix variant so a non-exact match would hit a handler.
	e.GET("/api/auth/me/extra", func(c *echo.Context) error {
		reached++
		return c.JSON(http.StatusOK, map[string]string{"ok": "yes"})
	})
	rec := mustChangeServe(e, http.MethodGet, "/api/auth/me/extra", mustChangeEchoToken(t, "super_admin", true))
	if rec.Code != http.StatusForbidden || reached != 0 || scopeCalls != 0 {
		t.Fatalf("prefix variant must be blocked: status=%d reached=%d scopeCalls=%d body=%s",
			rec.Code, reached, scopeCalls, rec.Body.String())
	}
}

func TestEchoJWTMustChangePasswordFalseUnchanged(t *testing.T) {
	var scopeCalls int
	mustChangeStubDeps(t, &scopeCalls)
	var reached int
	e := mustChangeEcho(&reached)
	adminToken := mustChangeEchoToken(t, "super_admin", false)
	tenantToken := mustChangeEchoToken(t, "tenant_admin", false)
	for _, tc := range []struct{ method, path, token string }{
		{http.MethodPost, "/api/admin/licenses", adminToken},
		{http.MethodGet, "/api/tenant/license/status", tenantToken},
	} {
		reached, scopeCalls = 0, 0
		rec := mustChangeServe(e, tc.method, tc.path, tc.token)
		if rec.Code != http.StatusOK || reached != 1 || scopeCalls != 1 {
			t.Errorf("%s %s: status=%d reached=%d scopeCalls=%d want 200/1/1", tc.method, tc.path, rec.Code, reached, scopeCalls)
		}
	}
}

func TestEchoMustChangePasswordGateSourceOrder(t *testing.T) {
	src, err := os.ReadFile("main_jwt_middleware.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	start := strings.Index(s, "func newJWTMiddleware(")
	if start < 0 {
		t.Fatal("newJWTMiddleware not found")
	}
	rest := s[start+len("func newJWTMiddleware("):]
	next := strings.Index(rest, "\nfunc newRequireSuperAdminMiddleware(")
	body := s[start:]
	if next >= 0 {
		body = s[start : start+len("func newJWTMiddleware(")+next]
	}
	gateIdx := strings.Index(body, "admin.MustChangePasswordForbidden(claims, c.Request().URL.Path)")
	revIdx := strings.Index(body, "jwtRevocationProbe(")
	scopeIdx := strings.Index(body, "jwtScopeActorRecheck(")
	if gateIdx < 0 {
		t.Fatal("Echo JWT middleware missing MustChangePassword gate call")
	}
	if revIdx < 0 || scopeIdx < 0 {
		t.Fatalf("middleware markers missing: rev=%d scope=%d", revIdx, scopeIdx)
	}
	if !(revIdx < gateIdx && gateIdx < scopeIdx) {
		t.Errorf("must-change gate must sit between revocation and scope recheck (rev=%d gate=%d scope=%d)", revIdx, gateIdx, scopeIdx)
	}
	if !strings.Contains(body, "admin.PasswordChangeRequiredMessage") {
		t.Error("gate must answer with the shared PasswordChangeRequiredMessage")
	}
}
