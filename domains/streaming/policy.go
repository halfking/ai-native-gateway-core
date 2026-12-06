package streaming

// policy.go — tenant model policy enforcement for the relay hot path.
//
// Round 48 (2026-06-21): per-tenant model denylist.  Default
// behaviour (table empty) is "all models allowed for all tenants".
// super_admin can configure a denylist via
// /api/admin/tenants/{code}/model-policies.
//
// Decision audit (see docs/llm-gateway-go/2026-06-21-tenant-model-policy.md):
//   - Insertion point: BEFORE auto_route + GetCandidates, so a denied
//     request never reaches the upstream provider.
//   - model="auto" is exempt on the FIRST pass (user decision:
//     "auto 不纳入管理").  But because auto_route rewrites
//     reqBody.Model to the resolved model, we re-check AFTER auto_route
//     rewrites the model — this prevents using auto as a bypass
//     vector.  See enforceTenantModelPolicyAfterAuto().
//   - canonical_name comes from resolve.Resolver, which already
//     applies NormalizeRouteKeyAliases.  The Checker matches by
//     exact equality on the lowercased canonical.
//   - Fail-open: a governance DB outage must not become an
//     availability outage.  Checker.IsForbidden returns false on
//     any error.

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/kaixuan/llm-gateway-go/domains/authentication" //nolint:depguard // historical violation, B1 routing.go CQRS will fix
	"github.com/kaixuan/llm-gateway-go/internal/modelpolicy"
	"github.com/kaixuan/llm-gateway-go/resolve"
)

// enforceTenantModelPolicy checks whether the requested model is
// forbidden for the caller's tenant.  Returns (denied, canonical,
// tenantID) where:
//
//   - denied: true → caller must reject with 403
//   - canonical: the resolved canonical model name (empty when
//     resolver is unavailable or model has no canonical entry)
//   - tenantID: the tenant whose policy was checked (useful for
//     request_log diagnostics; never echoed to the client)
//
// preAutoModel is the model as the client requested it.  When the
// caller is the auto-route path, this is "auto" and we skip the
// first check (the post-rewrite check is performed separately
// after auto_route resolves the model).
//
// 2026-11-27 三级配额制轮：本函数同时执行组织/用户级检查（租户→组织→
// 用户逐级 AND）。租户级先判（既有语义零变化），命中即返回；org/user
// 级经 Checker.ResolveOwner 解析（ownerUser → users.id/org_id，带缓存、
// fail-open），任一级禁用即 denied。层级写入 ctx 供日志（key:
// modelPolicyDenyScope：tenant/org/user）。
func enforceTenantModelPolicy(
	ctx context.Context,
	preAutoModel string,
	keyInfo *authentication.KeyInfo,
	mp *modelpolicy.Checker,
	resolver *resolve.Resolver,
	profile string,
) (denied bool, canonical string, tenantID string) {
	tenantID = "default"
	if mp == nil || keyInfo == nil {
		return false, "", tenantID
	}
	if keyInfo.TenantID != "" {
		tenantID = keyInfo.TenantID
	}
	// Skip pre-auto check when client asked for "auto" — user
	// decision: model="auto" is exempt on the first pass.  The
	// post-rewrite check (enforceTenantModelPolicyAfterAuto)
	// re-evaluates with the rewritten canonical model.
	if preAutoModel == autoRequestMagic {
		return false, "", tenantID
	}

	canonical = resolveCanonical(ctx, preAutoModel, resolver, profile)
	if canonical == "" {
		return false, "", tenantID
	}
	return canonicalModelForbidden(ctx, keyInfo, mp, tenantID, canonical), canonical, tenantID
}

func canonicalModelForbidden(ctx context.Context, keyInfo *authentication.KeyInfo, mp *modelpolicy.Checker, tenantID, canonical string) bool {
	// Level 1: tenant policy (legacy semantics, byte-for-byte).
	if mp.IsForbidden(ctx, tenantID, canonical) {
		return true
	}

	// Levels 2+3: org and user policies (2026-11-27).  Resolution is
	// by OwnerUser; internal/loopback keys without an owner resolve to
	// (0,0) and both checks skip.  Any level's deny ⇒ 403.
	if owner := ownerUserOf(keyInfo); owner != "" {
		userID, orgID, ok := mp.ResolveOwner(ctx, owner)
		if ok {
			if orgID > 0 && mp.IsForbiddenForOrg(ctx, orgID, canonical) {
				return true
			}
			if userID > 0 && mp.IsForbiddenForUser(ctx, userID, canonical) {
				return true
			}
		}
	}

	// Level 4: application (Key) allowlist (2026-11-28 L144 轮死列激活).
	// KeyInfo carries ApplicationID directly — no owner resolution
	// needed.  NULL / empty allowed_models_json ⇒ not engaged
	// (fail-open) ⇒ 存量 NULL 列的 keys 行为零变化；appID<=0（无归属
	// application 的 key）⇒ skip。任一级 deny ⇒ 403（与 org/user 同链）。
	return keyInfo.ApplicationID > 0 && mp.IsForbiddenForApplication(ctx, int64(keyInfo.ApplicationID), canonical)
}

func (h *ChatHandler) autoFallbackModelAllowed(ctx context.Context, model string, keyInfo *authentication.KeyInfo, profile string) bool {
	if h.modelPolicy == nil || keyInfo == nil {
		return true
	}
	canonical := resolveCanonical(ctx, model, h.resolver, profile)
	if canonical == "" {
		// The alternate was already selected by canonical name by autoroute.
		canonical = strings.TrimSpace(model)
	}
	return !canonicalModelForbidden(ctx, keyInfo, h.modelPolicy, tenant(keyInfo), canonical)
}

func (h *ChatHandler) autoFallbackModelPolicy(enabled bool, keyInfo *authentication.KeyInfo, profile string) func(context.Context, string) bool {
	if !enabled || h.modelPolicy == nil || keyInfo == nil {
		return nil
	}
	return func(ctx context.Context, model string) bool {
		return h.autoFallbackModelAllowed(ctx, model, keyInfo, profile)
	}
}

// ownerUserOf extracts the key's owner username (nil-safe).
func ownerUserOf(keyInfo *authentication.KeyInfo) string {
	if keyInfo == nil || keyInfo.OwnerUser == nil {
		return ""
	}
	return *keyInfo.OwnerUser
}

// enforceTenantModelPolicyAfterAuto re-checks the policy after
// auto_route has rewritten reqBody.Model from "auto" to the
// chosen canonical model.  Without this, a tenant could
// effectively bypass the denylist by always sending model="auto"
// because the first check sees "auto" and short-circuits.
//
// preAutoModel is the original request model ("auto" expected);
// postAutoModel is what reqBody.Model is now (may be the same
// as preAutoModel if auto_route failed to rewrite).
func enforceTenantModelPolicyAfterAuto(
	ctx context.Context,
	preAutoModel, postAutoModel string,
	keyInfo *authentication.KeyInfo,
	mp *modelpolicy.Checker,
	resolver *resolve.Resolver,
	profile string,
) (denied bool, canonical string, tenantID string) {
	// Only run if the request was an auto request AND the model
	// was actually rewritten to something different.
	if preAutoModel != autoRequestMagic || postAutoModel == autoRequestMagic {
		return false, "", ""
	}
	if postAutoModel == "" || postAutoModel == preAutoModel {
		return false, "", ""
	}
	return enforceTenantModelPolicy(ctx, postAutoModel, keyInfo, mp, resolver, profile)
}

// resolveCanonical uses the resolve.Resolver to map a client model
// name to its canonical form.  Falls back to "" when the resolver
// is unavailable (e.g. no DB), which causes enforceTenantModelPolicy
// to return denied=false (no policy enforcement possible).
func resolveCanonical(
	ctx context.Context,
	clientModel string,
	resolver *resolve.Resolver,
	profile string,
) string {
	if clientModel == "" {
		return ""
	}
	if resolver == nil {
		return ""
	}
	res := resolver.Resolve(ctx, clientModel, profile)
	if res == nil || res.CanonicalName == nil {
		return ""
	}
	return *res.CanonicalName
}

// writeModelForbiddenError writes the standard 403 response when a
// request is rejected by the policy checker.  The message
// deliberately does NOT echo tenant_id to the client (privacy —
// see docs/.../tenant-model-policy.md §3.2).
func writeModelForbiddenError(w http.ResponseWriter, requestID, canonical string) { //nolint:unused
	msg := fmt.Sprintf("Model '%s' is not available for your account", canonical)
	writeErrorJSON(w, http.StatusForbidden, requestID, msg, "permission_error", "model_forbidden")
}
