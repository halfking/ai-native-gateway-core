package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/domains/dispatch"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/middleware"
	"github.com/kaixuan/llm-gateway-go/ratelimit"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// registerSettingsRoutes installs the 4 platform endpoints under
// /api/admin/settings and the 4 tenant endpoints under
// /api/admin/tenant-settings/{tid}/{key}[/history|/rollback].
// IMPORTANT: tenant settings uses its OWN URL prefix to avoid
// shadowing the existing /api/admin/tenants/ routes used by handleTenants.
func (h *Handler) registerSettingsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/admin/settings", h.admin(h.settingsList))
	mux.HandleFunc("/api/admin/settings/", h.admin(h.settingsRouter))
	mux.HandleFunc("/api/admin/tenant-settings/", h.admin(h.tenantSettingsRouter))

	// Convenience: the fingerprint-slot policy is read from 5 separate
	// settings_kv keys (migration 041). Admin UI prefers a single
	// object that joins all of them, so we expose the policy view directly.
	mux.HandleFunc("/api/admin/fp-slot-policy", h.admin(h.getFpSlotPolicy))
	mux.HandleFunc("/api/admin/fp-slot-policy/", h.admin(h.fpSlotPolicyRouter))
}

// getFpSlotPolicy returns the unified policy view as a single JSON
// object — easier for the admin UI to render than 5 separate keys.
//
// GET /api/admin/fp-slot-policy
func (h *Handler) getFpSlotPolicy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	var enabled bool
	var maxPerCred int
	var defaultRatio float64
	var clientTTLDays int
	var maxTotalClients int
	row := h.db.QueryRow(ctx, `SELECT enabled, max_per_credential, default_ratio, client_ttl_days, max_total_clients FROM v_fp_slot_policy`)
	if err := row.Scan(&enabled, &maxPerCred, &defaultRatio, &clientTTLDays, &maxTotalClients); err != nil {
		writeInternalErr(w, "failed to load fp_slot policy", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"enabled":            enabled,
		"max_per_credential": maxPerCred,
		"default_ratio":      defaultRatio,
		"client_ttl_days":    clientTTLDays,
		"max_total_clients":  maxTotalClients,
		// Convenience: derived values the UI typically shows.
		"derived": map[string]any{
			"max_per_credential_human": fmt.Sprintf("%d distinct virtual users per credential", maxPerCred),
			"default_ratio_human":      fmt.Sprintf("fp_slot_limit = concurrency_limit × %.2f", defaultRatio),
			"client_ttl_human":         fmt.Sprintf("client fingerprint retained for %d days after last contact", clientTTLDays),
			"max_total_clients_human":  fmt.Sprintf("global cap of %d distinct client fingerprints (LRU recycle)", maxTotalClients),
		},
	})
}

// fpSlotPolicyRouter dispatches /api/admin/fp-slot-policy/{key}.
//
// PUT /api/admin/fp-slot-policy/{key}  — update one setting, value in body.
// GET /api/admin/fp-slot-policy/{key}  — read one setting (delegated to
//
//	the existing settingsList / settingsGet path).
func (h *Handler) fpSlotPolicyRouter(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/admin/fp-slot-policy/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" {
		respPkg.WriteJSONError(w, http.StatusNotFound, "unknown fp-slot-policy endpoint", nil)
		return
	}
	key := "llmgw_" + parts[0] // normalize: UI sends "fp_slot_enabled" → "llmgw_fp_slot_enabled"
	switch r.Method {
	case http.MethodGet:
		h.settingsGet(w, r, key, false, "")
	case http.MethodPut:
		h.settingsPut(w, r, key, false, "")
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

// settingsRouter dispatches /api/admin/settings/{key}[/history|/rollback].
func (h *Handler) settingsRouter(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/admin/settings/")
	parts := strings.Split(rest, "/")
	key := parts[0]
	sub := ""
	if len(parts) > 1 {
		sub = parts[1]
	}
	switch {
	case r.Method == http.MethodGet && sub == "":
		h.settingsGet(w, r, key, false, "")
	case r.Method == http.MethodPut && sub == "":
		h.settingsPut(w, r, key, false, "")
	case r.Method == http.MethodGet && sub == "history":
		h.settingsHistory(w, r, key, "")
	case r.Method == http.MethodPost && sub == "rollback":
		h.settingsRollback(w, r, key, false, "")
	default:
		respPkg.WriteJSONError(w, http.StatusNotFound, "unknown settings endpoint", nil)
	}
}

// tenantSettingsRouter handles
//
//	/api/admin/tenant-settings/{tid}/{key}[/history|/rollback]
func (h *Handler) tenantSettingsRouter(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/admin/tenant-settings/")
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		respPkg.WriteJSONError(w, http.StatusNotFound, "unknown tenant settings endpoint", nil)
		return
	}
	tid := parts[0]
	key := parts[1]
	sub := ""
	if len(parts) > 2 {
		sub = parts[2]
	}
	// Tenant settings require super_admin (Q3).
	if !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "super_admin required for tenant settings", nil)
		return
	}
	switch {
	case r.Method == http.MethodGet && sub == "":
		h.settingsGet(w, r, key, true, tid)
	case r.Method == http.MethodPut && sub == "":
		h.settingsPut(w, r, key, true, tid)
	case r.Method == http.MethodGet && sub == "history":
		h.settingsHistory(w, r, key, tid)
	case r.Method == http.MethodPost && sub == "rollback":
		h.settingsRollback(w, r, key, true, tid)
	default:
		respPkg.WriteJSONError(w, http.StatusNotFound, "unknown tenant settings endpoint", nil)
	}
}

// settingsSpecView is the single wire shape for a settings.Spec on the admin
// API. ★ Why this exists (2026-12-21 R3 真机发现的契约缺陷): settings.Spec has
// no json tags ⇒ handing the struct straight to WriteJSON emitted PascalCase
// keys (Key/Type/Description/DangerLevel/...) while the admin SPA (web/src/
// api/settings.ts) and settingsList use snake_case (key/type/description/
// danger_level/...). The detail pane therefore rendered empty 类型/描述/默认值/
// 危险级别 and fell back to a raw JSON textarea for every setting. One helper
// for both list and get keeps the two endpoints from drifting again.
func settingsSpecView(sp *settings.Spec) map[string]any {
	return map[string]any{
		"key":              sp.Key,
		"env_name":         sp.EnvName,
		"type":             sp.Type,
		"scope":            sp.Scope,
		"category":         sp.Category,
		"default":          sp.Default,
		"options":          sp.Options,
		"min":              sp.Min,
		"max":              sp.Max,
		"description":      sp.Description,
		"description_long": sp.DescriptionLong,
		"unit":             sp.Unit,
		"danger_level":     sp.DangerLevel,
		"hot_reload":       sp.HotReload,
		"observability":    sp.Observability,
	}
}

// settingsList returns all registered Specs with their effective values.
func (h *Handler) settingsList(w http.ResponseWriter, r *http.Request) {
	if settings.Global == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "settings registry not initialised", nil)
		return
	}
	category := r.URL.Query().Get("category")
	items := []map[string]any{}
	for _, sp := range settings.Global.AllSpecs() {
		if category != "" && string(sp.Category) != category {
			continue
		}
		// For tenant-scope specs, list shows spec only; values are per-tenant.
		var v json.RawMessage
		var src string
		if sp.Scope == settings.ScopePlatform {
			raw, s, err := settings.Global.EffectiveValue(sp.Scope, sp.Key, "")
			if err != nil {
				continue
			}
			v = json.RawMessage(raw)
			src = s
		}
		item := settingsSpecView(sp)
		item["value"] = v
		item["source"] = src
		items = append(items, item)
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

// settingsGet returns a single setting with its effective value.
func (h *Handler) settingsGet(w http.ResponseWriter, r *http.Request, key string, tenant bool, tid string) {
	if settings.Global == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "settings registry not initialised", nil)
		return
	}
	sp := settings.Global.Spec(key)
	if sp == nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "unknown setting "+key, nil)
		return
	}
	// Platform view of a tenant-scoped spec: values live per tenant, there is
	// no platform-level value to resolve. Return the spec default (source
	// "default") instead of failing EffectiveValue's tenant_id requirement —
	// clicking any tenant-scoped key in the admin settings detail pane (e.g.
	// goal.retry_delay_seconds) 500'd here (2026-10-23, llmgo 245). The UI
	// already renders the 租户级配置 warning and falls back to spec.default.
	if !tenant && tid == "" && sp.Scope == settings.ScopeTenant {
		def, err := json.Marshal(sp.Default)
		if err != nil {
			writeInternalErr(w, "internal error (see server logs)", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{
			"spec":   settingsSpecView(sp),
			"value":  json.RawMessage(def),
			"source": "default",
		})
		return
	}
	scope := sp.Scope
	if tenant {
		scope = settings.ScopeTenant
	}
	raw, src, err := settings.Global.EffectiveValue(scope, key, tid)
	if err != nil {
		writeInternalErr(w, "internal error (see server logs)", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"spec":   settingsSpecView(sp),
		"value":  json.RawMessage(raw),
		"source": src,
	})
}

// settingsPut writes a value with validation and audit.
func (h *Handler) settingsPut(w http.ResponseWriter, r *http.Request, key string, tenant bool, tid string) {
	if settings.Global == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "settings registry not initialised", nil)
		return
	}
	sp := settings.Global.Spec(key)
	if sp == nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "unknown setting "+key, nil)
		return
	}
	// Platform route has no tenant context: a tenant-scoped spec cannot be
	// written here (StoreDB.Set rejects ScopeTenant). Point at the tenant
	// endpoint instead of surfacing a raw internal error.
	if !tenant && sp.Scope == settings.ScopeTenant {
		respPkg.WriteJSONError(w, http.StatusBadRequest,
			"tenant-scoped setting: use /api/admin/tenant-settings/{tid}/"+key, nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "settings not available", nil)
		return
	}
	// Permission gate.
	// ★ 2026-11-27 非管理员菜单重构轮（P1 越权修复）：原先只拦 >=Dangerous，
	//   Warning 级设置（如 sanitize.output_check_enabled —— 全局输出合规开关）
	//   对 tenant_admin / 普通 user 全部可写 ⇒ 非管理员可改全局运行时行为。
	//   修复口径：任何写 PUT/POST 都要求 super_admin（settings 是平台级面，
	//   没有「租户内自服务」语义；Safe 级的读不受影响）。
	if !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "super_admin required for this setting", nil)
		return
	}

	var body struct {
		Value        json.RawMessage `json:"value"`
		ConfirmToken string          `json:"confirm_token,omitempty"`
	}
	if err := readJSONRequired(r, &body); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	var v any
	if err := json.Unmarshal(body.Value, &v); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "value is not valid JSON", nil)
		return
	}
	if err := sp.Validate(v); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "validation: "+err.Error(), nil)
		return
	}

	store, ok := h.dbSettingsStore()
	if !ok {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "settings store not wired", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	scope := sp.Scope
	if tenant {
		scope = settings.ScopeTenant
	}
	var oldVal []byte
	var err error
	if tenant {
		oldVal, err = store.SetTenant(tid, key, v)
	} else {
		oldVal, err = store.Set(scope, key, v)
	}
	if err != nil {
		if errors.Is(err, settings.ErrNoRequestWriteSource) {
			respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		writeInternalWriteErr(w, "save failed", err)
		return
	}
	if !tenant {
		applyRuntimeSetting(key, body.Value)
		// R52：接通缓存失效（ttl_cache.InvalidatePlatformValue 此前零生产
		// 调用方）——CachedPlatform* 读者（如 proxy.default_banned_regions
		// overlay）在 admin 改键后立即生效，不等 ≤5s TTL。
		settings.InvalidatePlatformValue(key)
		// 基础设置轮（2026-11-20）：附件公开 URL 前缀——把**手上的 raw 值**
		// 直接发布进进程指针（写后读竞态消灭；applyRuntimeSetting 内部
		// 已接同一发布函数，这里不再重复）。
	}

	// Audit.
	user, role, ip := authIdentity(r)
	settings.WriteAudit(ctx, h.db, settings.AuditEntry{
		SettingKey:   key,
		TenantID:     tid,
		Action:       "update",
		OldValue:     json.RawMessage(oldVal),
		NewValue:     body.Value,
		OperatorUser: user,
		OperatorRole: role,
		ClientIP:     ip,
	})

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"status":     "ok",
		"old_value":  json.RawMessage(oldVal),
		"new_value":  body.Value,
		"applied_at": time.Now().UTC(),
	})
}

// settingsHistory returns the last 50 audit entries for a setting.
func (h *Handler) settingsHistory(w http.ResponseWriter, r *http.Request, key, tid string) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "db not wired", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	entries, err := settings.ListAudit(ctx, h.db, key, tid, 50)
	if err != nil {
		slog.Warn("settings: history query failed", "err", err)
		writeInternalErr(w, "query failed", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"items": entries})
}

// settingsRollback reverts a setting to its previous value.
func (h *Handler) settingsRollback(w http.ResponseWriter, r *http.Request, key string, tenant bool, tid string) {
	// ★ 2026-10-24 12h 审计轮（问题⑮）：**同族键的第三个入口**收口。
	//
	// GET（settings.go:215）与 PUT（settings.go:258）都已对 tenant-scoped spec
	// 做了分支；而本路由（平台 rollback）此前**没有** ⇒ ⇒ 对 tenant-scoped 键，
	// 它会一路走到 store.Rollback(scope=ScopeTenant, tid="") ⇒
	// `UPDATE tenant_settings_kv … WHERE tenant_id = ''` ⇒ pgx.ErrNoRows
	// ⇒ 400「no previous value to rollback to」。
	//
	// ★ 那不是 500（⇒ 「500 根修」的结论仍成立），但它是**误导性错误**：
	// 用户看到的是「没有可回滚的历史值」，而真实原因是「这个键压根不属于平台层」。
	// ⇒ 与 PUT 同构：直接指向租户端点。
	//
	// ★★ **放在 db 可用性检查之前**（而不是之后）：这个键属不属于平台层，
	//   与「数据库此刻连不连得上」**无关** ⇒ ⇒ 不该先吐一个泛泛的 503，
	//   更不该在 db 正常时吐一个误导性的「没有可回滚的历史值」。
	if settings.Global != nil && !tenant {
		if sp := settings.Global.Spec(key); sp != nil && sp.Scope == settings.ScopeTenant {
			respPkg.WriteJSONError(w, http.StatusBadRequest,
				"tenant-scoped setting: use /api/admin/tenant-settings/{tid}/"+key, nil)
			return
		}
	}
	if settings.Global == nil || h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "settings not available", nil)
		return
	}
	store, ok := h.dbSettingsStore()
	if !ok {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "settings store not wired", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	sp := settings.Global.Spec(key)
	if sp == nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "unknown setting "+key, nil)
		return
	}
	scope := sp.Scope
	if tenant {
		scope = settings.ScopeTenant
	}
	newVal, err := store.Rollback(scope, key, tid)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, err.Error(), nil)
		return
	}
	if !tenant {
		applyRuntimeSetting(key, newVal)
	}

	user, role, ip := authIdentity(r)
	settings.WriteAudit(ctx, h.db, settings.AuditEntry{
		SettingKey:   key,
		TenantID:     tid,
		Action:       "rollback",
		OldValue:     nil,
		NewValue:     newVal,
		OperatorUser: user,
		OperatorRole: role,
		ClientIP:     ip,
	})

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"status":         "ok",
		"rolled_back_to": newVal,
	})
}

func applyRuntimeSetting(key string, raw json.RawMessage) {
	var enabled bool
	if err := json.Unmarshal(raw, &enabled); err != nil {
		// bool 之外的类型（string 等）走各自的分支。
		switch key {
		case settings.AttachmentPublicBaseURLKey:
			// 基础设置轮（2026-11-20）：附件公开 URL 前缀即时热应用——
			// 把 raw 值直接发布进进程指针（写后读竞态消灭，rollback/PUT
			// 同构；区别于 ≤5s TTL 的消费方窗口）。
			var s string
			if json.Unmarshal(raw, &s) == nil {
				settings.PublishAttachmentPublicBaseURL(s)
			}
		}
		return
	}
	switch key {
	case ratelimit.RateLimitGateKey:
		ratelimit.SetRateLimitEnabled(enabled)
	// AUDIT_24H B2b (2026-08-17): dispatch_v2.enabled hot-reload removed —
	// the pipeline is the only execute path, the kill-switch was retired.
	case dispatch.ModelChangeGateKey:
		dispatch.SetModelChangeEnabled(enabled)
	}
}

// dbSettingsStore returns the DB-backed settings store, or (nil, false).
func (h *Handler) dbSettingsStore() (*settings.StoreDB, bool) {
	if h.db == nil {
		return nil, false
	}
	// We constructed the StoreDB during init and cached it.
	if h.settingsStore == nil {
		return nil, false
	}
	return h.settingsStore, true
}

// authIdentity extracts user, role, client_ip from the admin auth context.
//
// ★★ L361 轮（★ 2026-12-06）★★：★ client_ip 改用【中间件已算好的真实客户端 IP】★★
//
// ★ 【原实现的问题（★ 真机实测坐实 ★）】：★ `ip = r.RemoteAddr` ★ 是**直接 TCP 对端** ★
//
//	★ ⇒ ★ 而 nginx 与网关**同机**（★ 三台部署形态都是 ★）★ ⇒ ★ 审计里记下的永远是
//	★ **nginx 的地址**（★ 211 实测＝★ `172.21.0.1:40050` ★）★ ★
//	★ ⇒ ★ 而且它**带临时端口** ⇒ ★ 同一个人每次操作都产生一个新值
//	★ ⇒ ★ ⇒ ★ **⇒ 【按 IP 聚合审计彻底不可用】、★ 且【看到的是反代、不是人】** ★
//
// ★ 而【真实客户端 IP 是拿得到的】★：★ `middleware.OriginMiddleware` 已按
// ★ trusted-proxy 策略解析出真实客户端 IP 并放进 ctx（★ `origin.client_ip` ★）★
// ★ ⇒ ★ 而 nginx 侧已正确设 ★ `X-Real-IP $remote_addr` ★（★ 三台实测 ★）★
//
// ★ ★⇒ ★ 【本函数改用它】★★：★ ① 优先 ★ `middleware.ContextClientIP(ctx)` ★；
// ★ ② 它为空（★ 例如请求未经中间件 ★）⇒ ★ 回落 ★ `r.RemoteAddr` ★（★ 保持旧行为 ★）
//
// ★★ 而【为什么这条不能顺带把 trusted-proxy 白名单收紧】★★：★ ★ 审计取值【与
// ★ trusted-proxy 判定无关】（★ 它取的是 ctx 里【已算好的】那个值 ★）★ ⇒ ★ ★
// ★ ★⇒ ★ 【改审计不会影响验证码闸门的判定】、★ 反之亦然 ★ ★ ⇒ ★ ★ 两件事【正交】★★ ★
func authIdentity(r *http.Request) (user, role, ip string) {
	user = "unknown"
	role = "anonymous"
	// ★ 优先用中间件按 trusted-proxy 策略解析出的真实客户端 IP ★
	// ★ （★ 回落到 r.RemoteAddr、★ 保持旧行为不变 ★）
	ip = r.RemoteAddr
	if r != nil {
		if resolved := middleware.ContextClientIP(r.Context()); resolved != "" {
			ip = resolved
		}
	}
	if claims := GetAuthContext(r); claims != nil {
		if claims.Username != "" {
			user = claims.Username
		}
		if claims.Role != "" {
			role = claims.Role
		}
	}
	return
}
