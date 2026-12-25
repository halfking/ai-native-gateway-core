package streaming

// 三级模型过滤判定语义判据（2026-11-27 三级配额制轮）。
//
// team_budget_gate / domains/tenant/policy.go 教训：判定体写好但零调用点
// ⇒ 门静默失效。本判据钉两点：
//   ① enforceTenantModelPolicy（四面共用判定体）内部真实执行 org/user 级
//      检查（使用 PostgreSQL 临时表验证账号状态、组织归属与缓存）；
//   ② 三面 pre-auto 调用点 + post-auto 调用点全部走这一个判定体
//      （源码锚点判据：call-site 计数）。

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/kaixuan/llm-gateway-go/domains/authentication"
	"github.com/kaixuan/llm-gateway-go/internal/modelpolicy"
)

// Exercise the same cached checker across tenants, fallback routes and both
// catalog formats. The shared last-good snapshot includes the auto entry.
func testOwnerAccess(t *testing.T, ctx context.Context, checker *modelpolicy.Checker) {
	t.Helper()
	for _, tc := range []struct {
		tenant, owner      string
		blocked, orgDenied bool
	}{
		{"other", "review-owner", true, true},
		{"review-tenant", "review-owner", false, true},
		{"review-tenant", "suspended", true, true},
		{"review-tenant", "fallback", false, true},
		{"review-tenant", "wrong-org", true, true},
		{"", "default-disabled", true, true},
		{"other", "suspended", false, false}, // only a foreign tenant knows this name
		{"review-tenant", "legacy-owner", false, false},
	} {
		t.Run(tc.tenant+"/"+tc.owner, func(t *testing.T) {
			// The application allows "allowed" and "org-denied", but does
			// not explicitly list auto. Active owners must still see auto.
			key := &authentication.KeyInfo{TenantID: tc.tenant, OwnerUser: &tc.owner, ApplicationID: 6}
			h := &ChatHandler{modelPolicy: checker}
			for _, name := range []string{"allowed", autoRequestMagic} {
				denied, _, _ := enforceTenantModelPolicy(ctx, name, key, checker, nil, "openai")
				if denied != tc.blocked {
					t.Errorf("%s first pass denied=%v, want %v", name, denied, tc.blocked)
				}
			}
			if h.autoFallbackModelAllowed(ctx, "allowed", key, "openai") == tc.blocked {
				t.Errorf("fallback allowed despite blocked=%v", tc.blocked)
			}
			if got := canonicalModelForbidden(ctx, key, checker, tc.tenant, "org-denied"); got != tc.orgDenied {
				t.Errorf("org policy denied=%v, want %v", got, tc.orgDenied)
			}
			if !canonicalModelForbidden(ctx, key, checker, tc.tenant, "app-denied") {
				t.Error("application restrictions still apply to legacy owners")
			}
			catalog := newModelsHandlerForAuth(catalogPolicyVerifier{&modelsAuthStub{enabled: true}, key})
			catalog.SetModelPolicy(checker)
			catalog.rememberGoodEntries(modelsScopeAll, []modelEntry{{ID: autoRequestMagic}, {ID: "allowed"}})
			for _, serve := range []func(http.ResponseWriter, *http.Request){catalog.ServeHTTP, catalog.ServeGeminiModels} {
				w := httptest.NewRecorder()
				r := httptest.NewRequest("GET", "/v1/models?scope=all", nil)
				r.Header.Set("Authorization", "Bearer synthetic")
				serve(w, r)
				if w.Code != 200 || strings.Contains(w.Body.String(), "allowed") == tc.blocked ||
					strings.Contains(w.Body.String(), autoRequestMagic) == tc.blocked {
					t.Errorf("blocked=%v catalog status=%d body=%s", tc.blocked, w.Code, w.Body.String())
				}
			}
		})
	}
}

// Check the shared call chain even when no PostgreSQL test URL is configured.
func TestThreeTierModelPolicy_JudgementBodyHasOrgUserChecks(t *testing.T) {
	src := policyJudgementBodySource(t)

	for _, anchor := range []string{
		"mp.IsForbidden(ctx, tenantID, canonical)",              // 租户级（既有）
		"mp.IsForbiddenForOrg(ctx, orgID, canonical)",           // 组织级
		"mp.IsForbiddenForUser(ctx, userID, canonical)",         // 用户级
		"access := mp.ResolveTenantOwner(ctx, tenantID, owner)", // owner 必须绑定租户
		"if access.Blocked {",
		"userID, orgID := access.UserID, access.OrgID",
		// 第四级（2026-11-28 L144 轮死列激活）：application（Key）allowlist
		// —— KeyInfo.ApplicationID 直达，无 owner 解析。
		"mp.IsForbiddenForApplication(ctx, int64(keyInfo.ApplicationID), canonical)",
	} {
		if !strings.Contains(src, anchor) {
			t.Errorf("three-tier judgement body missing anchor %q — org/user checks were removed from the shared enforcement body (team_budget_gate regression shape)", anchor)
		}
	}
	if strings.Contains(src, "mp.ResolveOwner(") {
		t.Error("model policy must not resolve a key owner without a tenant")
	}
	if strings.Index(src, "if access.Blocked {") > strings.Index(src, "mp.IsForbiddenForOrg(ctx, orgID, canonical)") {
		t.Error("suspension must be checked before org/user model restrictions")
	}
	// 顺序契约：租户级先于 org/user 级（先判既有语义，再判新层级）。
	if strings.Index(src, "mp.IsForbidden(ctx, tenantID, canonical)") > strings.Index(src, "mp.IsForbiddenForOrg(ctx, orgID, canonical)") {
		t.Error("tenant check must run before org/user checks in the shared enforcement body")
	}
	// 顺序契约：application 级在 org/user 级之后（第四级兜底）。
	if strings.Index(src, "mp.IsForbiddenForUser(ctx, userID, canonical)") > strings.Index(src, "mp.IsForbiddenForApplication(ctx, int64(keyInfo.ApplicationID), canonical)") {
		t.Error("application (Key) check must run after org/user checks in the shared enforcement body")
	}
}

// TestThreeTierModelPolicy_TenantOnlyStillWorks：org/user 解析不可用时
// （owner 为空），判定退化为纯租户级——既有行为零变化。
func TestThreeTierModelPolicy_TenantOnlyStillWorks(t *testing.T) {
	mp := modelpolicy.New(nil)
	keyInfo := &authentication.KeyInfo{TenantID: "acme"} // no OwnerUser

	// nil resolver ⇒ canonical="" ⇒ 整个判定跳过（fail-open，既有口径）。
	denied, canonical, tenantID := enforceTenantModelPolicy(
		context.Background(), "glm-5.1", keyInfo, mp, nil, "openai")
	if denied || canonical != "" || tenantID != "acme" {
		t.Errorf("no-resolver path must fail-open with tenantID carried: got denied=%v canonical=%q tenantID=%q", denied, canonical, tenantID)
	}
}

// TestThreeTierModelPolicy_AutoExempt：model=auto 首查豁免（既有口径）。
func TestThreeTierModelPolicy_AutoExempt(t *testing.T) {
	mp := modelpolicy.New(nil)
	keyInfo := &authentication.KeyInfo{TenantID: "acme"}
	denied, _, tenantID := enforceTenantModelPolicy(
		context.Background(), autoRequestMagic, keyInfo, mp, nil, "openai")
	if denied {
		t.Error("model=auto must be exempt on the first pass")
	}
	if tenantID != "acme" {
		t.Errorf("tenantID must still be carried for auto requests: %q", tenantID)
	}
}

// TestThreeTierModelPolicy_CallSitesAllUseSharedBody：三面 pre-auto
// 调用点（handler/messages/responses）+ post-auto 调用点必须全部经过
// enforceTenantModelPolicy（共用判定体）。源码锚点判据。
func TestThreeTierModelPolicy_CallSitesAllUseSharedBody(t *testing.T) {
	sites := map[string]string{
		"handler.go":   "domains/streaming/handler.go",
		"messages.go":  "domains/streaming/messages.go",
		"responses.go": "domains/streaming/responses.go",
	}
	for name, path := range sites {
		src := readFileSource(t, path)
		if !strings.Contains(src, "enforceTenantModelPolicy(") {
			t.Errorf("%s: pre-auto call site missing — surface no longer enforces model policy", name)
		}
	}
	// post-auto 复查（防 auto 绕过）只在 chat 面（既有形状）。
	handlerSrc := readFileSource(t, "domains/streaming/handler.go")
	if !strings.Contains(handlerSrc, "enforceTenantModelPolicyAfterAuto(") {
		t.Error("handler.go: post-auto recheck missing — auto becomes a bypass vector")
	}
	catalog := readFileSource(t, "domains/streaming/models.go")
	if !strings.Contains(catalog, "if !canonicalModelForbidden(ctx, key, h.modelPolicy, tenant, entry.ID) {") {
		t.Error("catalog must check every model, including auto, with the caller's tenant and key")
	}
}

// policyJudgementBodySource reads policy.go source for anchor checks.
func policyJudgementBodySource(t *testing.T) string {
	t.Helper()
	return readFileSource(t, "domains/streaming/policy.go")
}

// readFileSource reads a source file relative to the package dir.
// Tests run with the package dir as CWD, so paths are relative to
// domains/streaming/.  Accepts both package-relative ("policy.go")
// and repo-relative ("domains/streaming/policy.go") spellings used
// at call sites, normalising to the basename.
func readFileSource(t *testing.T, relPath string) string {
	t.Helper()
	base := relPath
	if idx := strings.LastIndex(relPath, "/"); idx >= 0 {
		base = relPath[idx+1:]
	}
	data, err := os.ReadFile(base)
	if err != nil {
		t.Fatalf("read %s: %v", base, err)
	}
	return string(data)
}
