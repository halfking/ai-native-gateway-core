package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/pkg/identity"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// Application single sign-on.
//
// The gateway is the identity source for the whole product line: a user who
// signed in here must be able to open a sibling service (FreeLLM API, and
// later the other apps in the mesh) without a second login. This endpoint
// mints the short-lived, audience-scoped token that sibling service verifies.
//
// Why a minted token instead of sharing the session cookie:
//   - the audience is the resource-server boundary. A token minted for
//     `freellmapi-api` is refused by every other service, and vice versa;
//   - the sibling service never learns the gateway's session-signing secret,
//     so a leak there cannot be replayed as a gateway session;
//   - the token is short-lived (default 5 minutes) and single-purpose, so it
//     is useless if it leaks into a browser history or a proxy log.
//
// The minting path is the shared identity contract (pkg/identity), the same
// one RedClaw / openpocket / memora / acc already use.

// appAudience is one sibling service the gateway can hand out a ticket for.
//
// The table is static on purpose: the audience a service accepts is part of
// that service's security boundary, so it must not be configurable per
// request or per tenant. Adding a service = adding a row here.
type appAudience struct {
	Code     string // query parameter value: ?app=freellmapi
	Audience string // aud claim the sibling service accepts
	Label    string // human-readable name for the UI
	// URLEnv names the env var holding the service's public base URL. When
	// it is set, the response also carries a ready-to-open landing URL.
	URLEnv string
	// HostLabel is the sibling's host label under the site's registrable
	// domain: registrable domain "kxpms.cn" + label "freellm" ⇒
	// "freellm.kxpms.cn".
	//
	// ★ 为什么需要它（而不是在代码里写死整条 URL）：
	//	兄弟服务的地址是**部署方的事实** —— 网关跑在 llm.kxpms.cn 时，
	//	免费节点就该在 freellm.kxpms.cn；跑在 llm.itestu.cn 时就该在
	//	freellm.itestu.cn。⇒ 代码只认「标签」，域由部署期的站点域决定。
	HostLabel string
}

// EnvFreellmPublicURL is the env var holding the FreeLLM sibling's public
// base URL (an explicit override for the site-domain derivation).
//
// ★ Exported so the startup self-check (cmd/gateway/main.go) and the table
// below share **one** source of truth for the name.
const EnvFreellmPublicURL = "FREELLMAPI_PUBLIC_URL"

var appAudiences = map[string]appAudience{
	"freellmapi": {
		Code:      "freellmapi",
		Audience:  "freellmapi-api",
		Label:     "FreeLLM API",
		URLEnv:    EnvFreellmPublicURL,
		HostLabel: "freellm",
	},
}

// appTokenTTL is how long a minted app ticket stays usable. Five minutes is
// long enough for a browser to complete a redirect chain, short enough that a
// leaked URL is worthless almost immediately.
const appTokenTTL = 5 * time.Minute

// handleAppToken mints a single sign-on ticket for a sibling service.
//
// GET /api/auth/app-token?app=freellmapi
//
// Response:
//
//	{"app":"freellmapi","audience":"freellmapi-api","token":"<jwt>",
//	 "expires_at":"...","url":"https://freellm.itestu.cn/sso?token=<jwt>"}
//
// The token is ALSO returned in the `X-LLMGW-App-Token` response header so an
// nginx auth_request can capture it without parsing a JSON body — that is
// what makes a fully automatic "open the app, land inside it" flow possible
// without a front-end round trip.
func (h *Handler) handleAppToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	auth := GetAuthContext(r)
	if auth == nil {
		respPkg.WriteJSONError(w, http.StatusUnauthorized, "not authenticated", nil)
		return
	}

	appCode := strings.TrimSpace(r.URL.Query().Get("app"))
	if appCode == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "app is required", nil)
		return
	}
	app, ok := appAudiences[appCode]
	if !ok {
		respPkg.WriteJSONError(w, http.StatusNotFound, "unknown app: "+appCode, nil)
		return
	}

	token, expiresAt, err := h.mintAppToken(r, auth, app)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, err.Error(), nil)
		return
	}

	// A minted ticket is a credential the sibling service will exchange for
	// an identity, so every successful issuance leaves a settings_audit row
	// (F-6). The failure paths above are read-only rejections and are not
	// recorded. Best-effort, like every settings.WriteAudit caller: an audit
	// failure must never block the sign-on it is describing.
	appTokenAuditWriter(r.Context(), h.db, appTokenAuditEntry(r, auth, app))

	payload := map[string]any{
		"app":        app.Code,
		"label":      app.Label,
		"audience":   app.Audience,
		"token":      token,
		"expires_at": expiresAt.UTC().Format(time.RFC3339),
	}
	if landing := appLandingURL(app, token); landing != "" {
		payload["url"] = landing
	}

	// Header copy for the nginx auth_request path.
	w.Header().Set("X-LLMGW-App-Token", token)
	w.Header().Set("X-LLMGW-App-Audience", app.Audience)
	respPkg.WriteJSON(w, http.StatusOK, payload)
}

// mintAppToken signs the audience-scoped ticket for one sibling service.
//
// It is the shared core of the two entry points: the JSON API
// (/api/auth/app-token) and the browser landing (/api/auth/app-entry).
func (h *Handler) mintAppToken(r *http.Request, auth *AuthContext, app appAudience) (string, time.Time, error) {
	// Fail closed: without the shared secret this gateway is not a member of
	// the identity mesh, so it must not pretend to be able to mint a ticket.
	// There is no fallback to the legacy single-issuer path here — a sibling
	// service verifies the multi-issuer contract, so a legacy token would be
	// rejected by the peer anyway.
	if !identity.HasSharedSecret() {
		return "", time.Time{}, errors.New("single sign-on is not configured: " + identity.EnvSharedSecret + " is unset")
	}

	// The email is what the sibling service maps onto a local account, so it
	// is worth one extra read. A missing email is not fatal: the peer falls
	// back to a synthetic address derived from the username.
	email := h.userEmail(r.Context(), auth.UserID)

	extra := map[string]any{
		"username": auth.Username,
		"role":     auth.Role,
	}
	if email != "" {
		extra["email"] = email
	}

	userID := strconv.Itoa(auth.UserID)
	subject := userID
	if auth.CanonicalUserID != "" {
		// A cross-project principal already carries a canonical id; using it
		// as the subject keeps the same person recognisable across services.
		subject = auth.CanonicalUserID
	}

	roles := []string{}
	if auth.Role != "" {
		roles = append(roles, auth.Role)
	}

	token, err := identity.MintCrossIssuerToken(identity.MintSpec{
		Subject:  subject,
		UserID:   userID,
		TenantID: auth.TenantID,
		Roles:    roles,
		Scope:    app.Audience,
		Audience: app.Audience,
		TTL:      appTokenTTL,
		Extra:    extra,
	})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("could not mint application token: %w", err)
	}
	return token, time.Now().Add(appTokenTTL), nil
}

// appLandingURL builds the ready-to-open landing URL for a sibling service.
//
// Precedence (★ 2026-12-04 批判式审计轮订正：★ 此前这里列了「3. 请求 Host
// 的注册域」，★ 而实现里从来只有两级 ★）：
//  1. the service's explicit base URL env (FREELLMAPI_PUBLIC_URL)
//     ★ 必须先过 URL 形态校验（http/https + 合法 host）★
//  2. the deployment's site domain (LLM_GATEWAY_SITE_DOMAIN)
//     ★ 没有第三级：★ 请求 Host 客户端可控、★ 而这个地址**带着票据** ⇒
//     ★ 它是凭据交付地址、★ 只能信部署方的声明 ★
//
// Returns "" when nothing can be determined — the caller must then not
// offer a link (a wrong link is worse than no link, and a wrong *landing*
// link leaks a credential).
func appLandingURL(app appAudience, token string) string {
	base := siblingServiceURL(app.URLEnv, app.HostLabel)
	if base == "" {
		return ""
	}
	return base + "/sso?token=" + token
}

// handleAppEntry is the **browser landing** for a sibling service.
//
// GET /api/auth/app-entry?app=freellmapi
//
// It mints the same audience-scoped ticket as /api/auth/app-token and then
// redirects the browser to the sibling's /sso endpoint with that ticket.
//
// ★ 为什么要有这个端点（2026-12-02 FreeLLM 入口域可配置化轮）：
//
//	原来的菜单项是一个**编译期写死的绝对 URL**（https://freellm.itestu.cn）
//	⇒ ① 换域必须改前端源码并重新构建；② 免登靠浏览器先拿到会话 cookie，
//	再由兄弟服务的 nginx auth_request 反查网关 —— 而共享 cookie 要求两者
//	同属一个注册域 ⇒ 部署到用户自己的域（kxpms.cn）时，那条共享前提不成立。
//
//	★ 现在这条链路是**自洽**的：
//	浏览器 →（同源）网关 /api/auth/app-entry → 网关签票 → 302 到
//	兄弟服务 /sso?token=… → 兄弟服务用共享密钥验票 → 落本地会话。
//	⇒ 兄弟服务的地址由**部署期配置**决定，不再由前端编译期写死；
//	⇒ 而且这条路径**不依赖共享 cookie**，所以两边的域不必相同注册域。
func (h *Handler) handleAppEntry(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	appCode := strings.TrimSpace(r.URL.Query().Get("app"))
	if appCode == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "app is required", nil)
		return
	}
	app, ok := appAudiences[appCode]
	if !ok {
		respPkg.WriteJSONError(w, http.StatusNotFound, "unknown app: "+appCode, nil)
		return
	}

	auth := GetAuthContext(r)
	if auth == nil {
		respPkg.WriteJSONError(w, http.StatusUnauthorized, "not authenticated", nil)
		return
	}

	// The sibling's address must be resolvable **before** minting a ticket:
	// minting a ticket we then have nowhere to deliver is a wasted credential
	// and a misleading audit row.
	base := siblingServiceURL(app.URLEnv, app.HostLabel)
	if base == "" {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable,
			"sibling service address is not configured: set "+app.URLEnv+" or "+EnvSiteDomain, nil)
		return
	}

	token, _, err := h.mintAppToken(r, auth, app)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, err.Error(), nil)
		return
	}

	appTokenAuditWriter(r.Context(), h.db, appTokenAuditEntry(r, auth, app))

	// 302 (not 307/308): the landing is a GET page, and a 302 keeps the
	// method GET for the redirect target even if a client used HEAD.
	http.Redirect(w, r, base+"/sso?token="+token, http.StatusFound)
}

// appTokenAuditWriter is the test seam for mint audit rows; production uses
// settings.WriteAudit. (Unit tests cannot inject a *pgxpool.Pool into
// Handler.db, same reason authRevocationProbe is a seam.)
var appTokenAuditWriter = settings.WriteAudit

// appTokenAuditEntry builds the settings_audit row for one successful mint:
// the actor lands in the operator columns, the target app in setting_key
// (the audience is the security boundary), tenant in tenant_id, and the
// numeric user_id in new_value JSON. Action "mint" is new vocabulary for the
// free-text action column (settings-kv uses update/rollback/delete).
func appTokenAuditEntry(r *http.Request, auth *AuthContext, app appAudience) settings.AuditEntry {
	user, role, ip := authIdentity(r)
	detail, err := json.Marshal(map[string]any{"user_id": auth.UserID})
	if err != nil {
		detail = nil
	}
	return settings.AuditEntry{
		SettingKey:   "app_token:" + app.Audience,
		TenantID:     auth.TenantID,
		Action:       "mint",
		NewValue:     detail,
		OperatorUser: user,
		OperatorRole: role,
		ClientIP:     ip,
	}
}

// userEmail reads the authenticated user's email. A read failure is not
// fatal — the peer can fall back to a synthetic address — so the error is
// swallowed and the email is simply left empty.
func (h *Handler) userEmail(ctx context.Context, userID int) string {
	if h.db == nil || userID <= 0 {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var email string
	if err := h.db.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, userID).Scan(&email); err != nil {
		return ""
	}
	return strings.TrimSpace(email)
}
