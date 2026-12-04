package admin

// app_entry_test.go —— 「后端落地面」端点的行为门（2026-12-02 FreeLLM 入口域
// 可配置化轮）。
//
// ★ 这道门守的是**换域之后免登还通不通**这件事：
//
//	浏览器 →（同源）网关 /api/auth/app-entry?app=freellmapi
//	       → 网关签一张 audience-scoped 票据
//	       → 302 到兄弟服务 <base>/sso?token=…
//
// ★ 三条不变量，每条都要**正反两面**：
//  ① 落点地址随**部署域**而变（不随编译期常量而变）；
//  ② 落点一定带票据（否则就是普通外链，免登断）；
//  ③ 票据的 audience 是**兄弟服务自己的**（不是网关的）—— 否则兄弟服务
//     会按「给别的服务签的票」拒收。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kaixuan/llm-gateway-go/pkg/identity"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// entryRequest builds a request to the landing endpoint with an auth context.
func entryRequest(t *testing.T, h *Handler, app string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/auth/app-entry?app="+app, nil)
	req = SetAuthContext(req, &AuthContext{
		UserID:   7,
		TenantID: "default",
		Username: "halfking",
		Role:     "super_admin",
		IsJWT:    true,
	})
	rec := httptest.NewRecorder()
	h.handleAppEntry(rec, req)
	return rec
}

// TestHandleAppEntry_RedirectsToDeploymentDerivedSibling proves the landing
// address follows the deployment, not a compiled-in constant.
func TestHandleAppEntry_RedirectsToDeploymentDerivedSibling(t *testing.T) {
	withMeshSecret(t)
	withSiteDomain(t, "kxpms.cn")
	t.Setenv("FREELLMAPI_PUBLIC_URL", "")

	h := &Handler{}
	rec := entryRequest(t, h, "freellmapi")
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302 (body %s)", rec.Code, rec.Body.String())
	}
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, "https://freellm.kxpms.cn/sso?token=") {
		t.Fatalf("Location = %q, want the kxpms.cn sibling", loc)
	}
}

// TestHandleAppEntry_ExplicitURLEnvWins proves the explicit per-service env
// still overrides the derived address.
func TestHandleAppEntry_ExplicitURLEnvWins(t *testing.T) {
	withMeshSecret(t)
	withSiteDomain(t, "kxpms.cn")
	t.Setenv("FREELLMAPI_PUBLIC_URL", "https://freellm.example.org")

	h := &Handler{}
	rec := entryRequest(t, h, "freellmapi")
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302 (body %s)", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "https://freellm.example.org/sso?token=") {
		t.Fatalf("Location = %q, want the explicitly configured host", loc)
	}
}

// TestHandleAppEntry_CarriesAudienceScopedTicket proves the redirect carries
// a ticket the peer will accept (audience = the peer's, not the gateway's).
func TestHandleAppEntry_CarriesAudienceScopedTicket(t *testing.T) {
	withMeshSecret(t)
	withSiteDomain(t, "kxpms.cn")
	t.Setenv("FREELLMAPI_PUBLIC_URL", "")

	h := &Handler{}
	rec := entryRequest(t, h, "freellmapi")
	loc := rec.Header().Get("Location")
	idx := strings.Index(loc, "token=")
	if idx < 0 {
		t.Fatalf("Location = %q, want a ticket in the query", loc)
	}
	token := loc[idx+len("token="):]
	claims := decodeClaims(t, token)
	if claims["aud"] != "freellmapi-api" {
		t.Fatalf("aud = %v, want freellmapi-api (the peer's audience, not the gateway's)", claims["aud"])
	}
	if claims["iss"] != "llm-gateway" {
		t.Fatalf("iss = %v, want llm-gateway", claims["iss"])
	}
	if claims["username"] != "halfking" {
		t.Fatalf("username = %v, want halfking", claims["username"])
	}
}

// TestHandleAppEntry_UnresolvableAddressIsNotGuessed proves the endpoint
// refuses to mint-and-redirect when the peer's address cannot be determined.
//
// ★ Why this matters: minting a ticket we then have nowhere to deliver is a
// ★ wasted credential and a misleading audit row; and redirecting to a
// ★ *guessed* address would hand the ticket to a third party.
//
// ★★ The scenario is not hypothetical: ★ a reverse proxy that does not
// ★★ forward the Host header leaves the request carrying a framework
// ★★ default ("example.com") ⇒ ⇒ deriving a landing address from it would
// ★★ point the browser at https://freellm.example.com ⇒ ⇒ **the ticket
// ★★ goes to whoever owns example.com**. ⇒ The endpoint must refuse.
func TestHandleAppEntry_UnresolvableAddressIsNotGuessed(t *testing.T) {
	withMeshSecret(t)
	withSiteDomain(t, "")
	t.Setenv("FREELLMAPI_PUBLIC_URL", "")

	h := &Handler{}
	// Host deliberately points at a domain that is NOT the deployment's:
	// this is the "reverse proxy did not forward Host" shape.
	req := httptest.NewRequest(http.MethodGet, "/api/auth/app-entry?app=freellmapi", nil)
	req.Host = "example.com"
	req = SetAuthContext(req, &AuthContext{UserID: 7, Username: "halfking", Role: "super_admin", IsJWT: true})
	rec := httptest.NewRecorder()
	h.handleAppEntry(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (body %s)", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Fatalf("Location = %q, want none (must not hand a ticket to a guessed third-party domain)", loc)
	}
}

// TestHandleAppEntry_UnknownAppIsRejected proves the endpoint only serves
// apps the gateway knows about.
func TestHandleAppEntry_UnknownAppIsRejected(t *testing.T) {
	withMeshSecret(t)
	h := &Handler{}
	rec := entryRequest(t, h, "not-an-app")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (body %s)", rec.Code, rec.Body.String())
	}
}

// TestHandleAppEntry_MissingAppIsRejected proves the app parameter is required.
func TestHandleAppEntry_MissingAppIsRejected(t *testing.T) {
	withMeshSecret(t)
	h := &Handler{}
	rec := entryRequest(t, h, "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
}

// TestHandleAppEntry_RequiresAuthentication proves the endpoint is behind the
// admin middleware (it must not mint tickets for anonymous visitors).
func TestHandleAppEntry_RequiresAuthentication(t *testing.T) {
	withMeshSecret(t)
	withSiteDomain(t, "kxpms.cn")
	h := &Handler{}
	req := httptest.NewRequest(http.MethodGet, "/api/auth/app-entry?app=freellmapi", nil)
	rec := httptest.NewRecorder()
	h.handleAppEntry(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 (body %s)", rec.Code, rec.Body.String())
	}
}

// TestHandleAppEntry_FailsClosedWithoutSharedSecret proves the endpoint does
// not mint tickets when the identity mesh is not configured.
func TestHandleAppEntry_FailsClosedWithoutSharedSecret(t *testing.T) {
	t.Setenv(identity.EnvSharedSecret, "")
	identity.ResetForTest()
	t.Cleanup(identity.ResetForTest)

	withSiteDomain(t, "kxpms.cn")
	h := &Handler{}
	rec := entryRequest(t, h, "freellmapi")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (body %s)", rec.Code, rec.Body.String())
	}
}

// TestHandleAppEntry_RejectsNonGET proves only navigation methods are served.
func TestHandleAppEntry_RejectsNonGET(t *testing.T) {
	withMeshSecret(t)
	h := &Handler{}
	req := httptest.NewRequest(http.MethodPost, "/api/auth/app-entry?app=freellmapi", nil)
	req = SetAuthContext(req, &AuthContext{UserID: 1, Username: "u"})
	rec := httptest.NewRecorder()
	h.handleAppEntry(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
}

// TestHandleAppEntry_MintsAuditRow proves the landing is audited like the
// JSON endpoint (a ticket is a credential either way).
func TestHandleAppEntry_MintsAuditRow(t *testing.T) {
	withMeshSecret(t)
	withSiteDomain(t, "kxpms.cn")
	t.Setenv("FREELLMAPI_PUBLIC_URL", "")

	var captured []settings.AuditEntry
	defer stubAppTokenAuditWriter(func(_ context.Context, _ *pgxpool.Pool, e settings.AuditEntry) {
		captured = append(captured, e)
	})()

	h := &Handler{}
	rec := entryRequest(t, h, "freellmapi")
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302 (body %s)", rec.Code, rec.Body.String())
	}
	if len(captured) != 1 {
		t.Fatalf("audit writes = %d, want exactly 1", len(captured))
	}
	if captured[0].SettingKey != "app_token:freellmapi-api" {
		t.Fatalf("setting_key = %q, want app_token:freellmapi-api", captured[0].SettingKey)
	}
}

// TestAppLandingURL_UsesDeclaredSiteDomain proves the JSON endpoint's `url`
// field also follows the deployment (it is consumed by scripts and by the
// nginx auth_request path).
//
// ★★ 2026-12-02：★ 它**只**跟「声明的站点域」★ —— **不从请求 Host 推导**
// ★★ （那一条 URL 带着票据 ⇒ 是凭据交付地址 ⇒ Host 客户端可控 ⇒ 猜错
// ★★ ⇒ 票据外泄）。
func TestAppLandingURL_UsesDeclaredSiteDomain(t *testing.T) {
	withSiteDomain(t, "kxpms.cn")
	t.Setenv("FREELLMAPI_PUBLIC_URL", "")
	app := appAudiences["freellmapi"]
	got := appLandingURL(reqWithHost("llm.kxpms.cn"), app, "TOKEN")
	if got != "https://freellm.kxpms.cn/sso?token=TOKEN" {
		t.Fatalf("got %q, want https://freellm.kxpms.cn/sso?token=TOKEN", got)
	}
}

// TestAppLandingURL_NeverDerivedFromHost is the negative leg: with nothing
// declared, the landing URL must be empty rather than guessed.
func TestAppLandingURL_NeverDerivedFromHost(t *testing.T) {
	withSiteDomain(t, "")
	t.Setenv("FREELLMAPI_PUBLIC_URL", "")
	app := appAudiences["freellmapi"]
	if got := appLandingURL(reqWithHost("llm.kxpms.cn"), app, "TOKEN"); got != "" {
		t.Fatalf("got %q, want empty (a ticket-bearing URL must never be derived from a client-controlled Host)", got)
	}
}

// TestSiblingServiceURL_EnvTrimmed proves the explicit env value is trimmed
// of trailing slashes (so the composed path never has "//").
func TestSiblingServiceURL_EnvTrimmed(t *testing.T) {
	withSiteDomain(t, "kxpms.cn")
	t.Setenv("FREELLMAPI_PUBLIC_URL", "https://freellm.example.org/")
	got := siblingServiceURL(reqWithHost("llm.kxpms.cn"), "FREELLMAPI_PUBLIC_URL", "freellm")
	if got != "https://freellm.example.org" {
		t.Fatalf("got %q, want no trailing slash", got)
	}
}

// TestEnvSiteDomainIsDocumentedInSample proves the new variable is published
// in the env sample (an env nobody can find is an env nobody can set).
func TestEnvSiteDomainIsDocumentedInSample(t *testing.T) {
	data, err := os.ReadFile("../envs.samples/01-gateway-core.env.sample")
	if err != nil {
		t.Fatalf("read env sample: %v", err)
	}
	if !strings.Contains(string(data), EnvSiteDomain) {
		t.Fatalf("env sample does not mention %s ⇒ 运维无从设置它", EnvSiteDomain)
	}
}

// TestHandleAppEntry_MalformedExplicitURLIsRejected proves a malformed
// explicit sibling base URL never reaches a Location header.
//
// ★ 2026-12-04 批判式审计轮：★ 显式 env 会被原样拼进 Location ⇒
// ★ `javascript:alert(1)` 这类值会让浏览器执行脚本 ⇒ 配置误操作即变成
// ★ 反射型 XSS ⇒ ⇒ 必须在**进入响应头之前**被拒 ⇒ 且失败形态是 503。
func TestHandleAppEntry_MalformedExplicitURLIsRejected(t *testing.T) {
	withMeshSecret(t)
	withSiteDomain(t, "") // nothing declared either ⇒ no fallback at all
	t.Setenv("FREELLMAPI_PUBLIC_URL", "javascript:alert(1)")

	h := &Handler{}
	rec := entryRequest(t, h, "freellmapi")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (a malformed sibling address must fail closed)", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Fatalf("Location = %q, want empty (a javascript: URL must never be handed to the browser)", loc)
	}
	if body := rec.Body.String(); strings.Contains(body, "javascript:") {
		t.Fatalf("body = %q, want no echo of the malformed address", body)
	}
}
