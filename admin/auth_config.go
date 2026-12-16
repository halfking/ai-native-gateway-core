package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// AuthConfigResponse represents the current authentication configuration.
type AuthConfigResponse struct {
	Mode    string            `json:"mode"`
	Native  NativeAuthStatus  `json:"native"`
	Casdoor CasdoorAuthConfig `json:"casdoor"`
}

// NativeAuthStatus represents the status of native authentication.
type NativeAuthStatus struct {
	Enabled   bool `json:"enabled"`
	UserCount int  `json:"user_count"`
}

// CasdoorAuthConfig represents Casdoor authentication configuration.
type CasdoorAuthConfig struct {
	Configured   bool   `json:"configured"`
	Endpoint     string `json:"endpoint"`
	ClientID     string `json:"client_id"`
	Organization string `json:"organization"`
	Application  string `json:"application"`
	TestStatus   string `json:"test_status"`
	TestMessage  string `json:"test_message"`
	TestTime     string `json:"test_time,omitempty"`
}

// CasdoorTestRequest represents a request to test Casdoor connection.
type CasdoorTestRequest struct {
	Config CasdoorTestConfig `json:"config"`
}

// CasdoorTestConfig represents the configuration to test.
type CasdoorTestConfig struct {
	Endpoint     string `json:"endpoint"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	Organization string `json:"organization"`
	Application  string `json:"application"`
}

// CasdoorTestResponse represents the result of a Casdoor connection test.
type CasdoorTestResponse struct {
	Success bool                   `json:"success"`
	Message string                 `json:"message"`
	Details map[string]interface{} `json:"details,omitempty"`
}

// AuthModeSwitchRequest represents a request to switch authentication mode.
type AuthModeSwitchRequest struct {
	Mode         string `json:"mode"`
	ConfirmToken string `json:"confirm_token"`
}

// registerAuthConfigRoutes installs the authentication configuration endpoints.
func (h *Handler) registerAuthConfigRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/admin/auth-config", h.admin(h.handleAuthConfig))
	mux.HandleFunc("/api/admin/auth-config/test", h.admin(h.handleAuthConfigTest))
	mux.HandleFunc("/api/admin/auth-config/switch", h.admin(h.handleAuthConfigSwitch))
}

// handleAuthConfig handles GET and PUT for /api/admin/auth-config
func (h *Handler) handleAuthConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.getAuthConfig(w, r)
	case http.MethodPut:
		h.updateAuthConfig(w, r)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

// getAuthConfig returns the current authentication configuration.
//
// GET /api/admin/auth-config
func (h *Handler) getAuthConfig(w http.ResponseWriter, r *http.Request) {
	if settings.Global == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "settings not initialized", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	// Get current auth mode.
	modeRaw, _, err := settings.Global.EffectiveValue(settings.ScopePlatform, "auth.mode", "")
	if err != nil {
		modeRaw = []byte(`"native"`) // Default fallback
	}
	var mode string
	_ = json.Unmarshal(modeRaw, &mode)

	// Get native auth status.
	var userCount int
	if h.db != nil {
		row := h.db.QueryRow(ctx, `SELECT COUNT(*) FROM users`)
		_ = row.Scan(&userCount)
	}

	// Get Casdoor configuration.
	casdoorCfg := h.getCasdoorConfig()

	resp := AuthConfigResponse{
		Mode: mode,
		Native: NativeAuthStatus{
			Enabled:   true,
			UserCount: userCount,
		},
		Casdoor: casdoorCfg,
	}

	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// getCasdoorConfig retrieves Casdoor configuration from settings.
func (h *Handler) getCasdoorConfig() CasdoorAuthConfig {
	if settings.Global == nil {
		return CasdoorAuthConfig{Configured: false}
	}

	cfg := CasdoorAuthConfig{}

	// Helper to get string value.
	getString := func(key string) string {
		raw, _, err := settings.Global.EffectiveValue(settings.ScopePlatform, key, "")
		if err != nil {
			return ""
		}
		var val string
		_ = json.Unmarshal(raw, &val)
		return val
	}

	cfg.Endpoint = getString("auth.casdoor.endpoint")
	cfg.ClientID = getString("auth.casdoor.client_id")
	cfg.Organization = getString("auth.casdoor.organization")
	cfg.Application = getString("auth.casdoor.application")
	cfg.TestStatus = getString("auth.casdoor.test_status")
	cfg.TestMessage = getString("auth.casdoor.test_message")
	cfg.TestTime = getString("auth.casdoor.test_time")

	// Configured if endpoint and client_id are set.
	cfg.Configured = cfg.Endpoint != "" && cfg.ClientID != ""

	return cfg
}

// updateAuthConfig updates Casdoor configuration.
//
// PUT /api/admin/auth-config
func (h *Handler) updateAuthConfig(w http.ResponseWriter, r *http.Request) {
	// Permission check: only super_admin can update auth config.
	if !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "super_admin required", nil)
		return
	}

	if settings.Global == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "settings not initialized", nil)
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "failed to read request body", nil)
		return
	}

	var req struct {
		Casdoor CasdoorTestConfig `json:"casdoor"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON", nil)
		return
	}

	store, ok := h.dbSettingsStore()
	if !ok {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "settings store not wired", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	// Update each field.
	updates := map[string]interface{}{
		"auth.casdoor.endpoint":     req.Casdoor.Endpoint,
		"auth.casdoor.client_id":    req.Casdoor.ClientID,
		"auth.casdoor.organization": req.Casdoor.Organization,
		"auth.casdoor.application":  req.Casdoor.Application,
	}

	// Only update client_secret if provided.
	if req.Casdoor.ClientSecret != "" {
		updates["auth.casdoor.client_secret"] = req.Casdoor.ClientSecret
	}

	for key, value := range updates {
		_, err := store.Set(settings.ScopePlatform, key, value)
		if err != nil {
			writeInternalWriteErr(w, fmt.Sprintf("failed to save authentication setting %s", key), err)
			return
		}

		var auditValue json.RawMessage
		if key != "auth.casdoor.client_secret" {
			auditValue = mustMarshalJSON(value)
		}

		user, role, ip := authIdentity(r)
		settings.WriteAudit(ctx, h.db, settings.AuditEntry{
			SettingKey:   key,
			Action:       "update",
			NewValue:     auditValue,
			OperatorUser: user,
			OperatorRole: role,
			ClientIP:     ip,
		})
	}

	// Reset test status when configuration changes.
	_, _ = store.Set(settings.ScopePlatform, "auth.casdoor.test_status", "untested")
	_, _ = store.Set(settings.ScopePlatform, "auth.casdoor.test_message", "")
	_, _ = store.Set(settings.ScopePlatform, "auth.casdoor.test_time", "")

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"message": "Casdoor configuration updated successfully",
	})
}

// handleAuthConfigTest tests Casdoor connection.
//
// POST /api/admin/auth-config/test
func (h *Handler) handleAuthConfigTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// Permission check: only super_admin can test auth config.
	if !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "super_admin required", nil)
		return
	}

	if settings.Global == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "settings not initialized", nil)
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "failed to read request body", nil)
		return
	}

	var req CasdoorTestRequest
	if err := json.Unmarshal(body, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON", nil)
		return
	}

	// Validate required fields.
	if req.Config.Endpoint == "" || req.Config.ClientID == "" ||
		req.Config.ClientSecret == "" || req.Config.Organization == "" ||
		req.Config.Application == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "missing required Casdoor configuration fields", nil)
		return
	}

	// Update test status to "testing".
	store, ok := h.dbSettingsStore()
	if ok {
		_, _ = store.Set(settings.ScopePlatform, "auth.casdoor.test_status", "testing")
	}

	// Perform the test.
	start := time.Now()
	success, message, details := h.testCasdoorConnection(req.Config)
	elapsed := time.Since(start)

	// Update test results in settings.
	if ok {
		status := "failed"
		if success {
			status = "success"
		}
		_, _ = store.Set(settings.ScopePlatform, "auth.casdoor.test_status", status)
		_, _ = store.Set(settings.ScopePlatform, "auth.casdoor.test_message", message)
		_, _ = store.Set(settings.ScopePlatform, "auth.casdoor.test_time", time.Now().UTC().Format(time.RFC3339))
	}

	if details == nil {
		details = make(map[string]interface{})
	}
	details["response_time_ms"] = int(elapsed.Milliseconds())

	resp := CasdoorTestResponse{
		Success: success,
		Message: message,
		Details: details,
	}

	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// testCasdoorConnection performs a connection test to Casdoor.
//
// 2026-12-16 修正：原探测用 GET /api/get-app?id=org/app —— 该 API 在 Casdoor
// v2.63 上不存在（404 "the API: GET /api/get-app does not exist"），client
// 凭据（clientId:clientSecret BasicAuth）能访问的应用侧探活通道是
// /api/get-organization?id=<org>/0（与 plugin_config_casdoor_probe.go 同口径）。
// 旧实现把 404 误判成「应用不存在」，test_status 恒 failed，阻断 auth-config
// 的 switch 到 casdoor。改为三态判定（ok / auth_failed / unreachable），
// application 字段不参与组织探活（与探针端点一致），不再因它误报。
func (h *Handler) testCasdoorConnection(cfg CasdoorTestConfig) (bool, string, map[string]interface{}) {
	// Validate endpoint format.
	if !strings.HasPrefix(cfg.Endpoint, "http://") && !strings.HasPrefix(cfg.Endpoint, "https://") {
		return false, "端点地址必须以 http:// 或 https:// 开头", nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 组织探活：client 凭据（BasicAuth）可访问的 Casdoor 原生 API。
	testURL := fmt.Sprintf("%s/api/get-organization?id=%s/0",
		strings.TrimSuffix(cfg.Endpoint, "/"),
		url.QueryEscape(cfg.Organization))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, testURL, nil)
	if err != nil {
		return false, fmt.Sprintf("构建请求失败: %v", err), nil
	}
	req.SetBasicAuth(cfg.ClientID, cfg.ClientSecret)

	client := &http.Client{
		Timeout: 10 * time.Second,
	}

	resp, err := client.Do(req)
	if err != nil {
		return false, fmt.Sprintf("连接失败: %v", err), nil
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)

	details := map[string]interface{}{
		"status_code": resp.StatusCode,
		"endpoint":    testURL,
	}

	// Casdoor 业务信封：{status: "ok"|"error", msg: "...", data: ...}
	var envelope struct {
		Status string `json:"status"`
		Msg    string `json:"msg"`
	}
	_ = json.Unmarshal(respBody, &envelope)

	switch {
	case resp.StatusCode == http.StatusOK && envelope.Status == "ok":
		return true, "连接成功，应用配置有效", details
	case resp.StatusCode >= 500:
		// 服务端错误先于业务信封判：5xx 是 Casdoor 侧故障，不是凭据被拒。
		return false, fmt.Sprintf("Casdoor 服务异常，HTTP %d", resp.StatusCode), details
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden ||
		resp.StatusCode == http.StatusBadRequest:
		return false, "认证失败：客户端 ID 或密钥无效", details
	case envelope.Status == "error":
		return false, fmt.Sprintf("Casdoor 返回业务错误（HTTP %d）：%s", resp.StatusCode, envelope.Msg), details
	default:
		return false, fmt.Sprintf("连接失败，HTTP %d", resp.StatusCode), details
	}
}

// handleAuthConfigSwitch switches the authentication mode.
//
// POST /api/admin/auth-config/switch
func (h *Handler) handleAuthConfigSwitch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// Permission check: only super_admin can switch auth mode.
	if !IsSuperAdminOrLegacy(r) {
		respPkg.WriteJSONError(w, http.StatusForbidden, "super_admin required", nil)
		return
	}

	if settings.Global == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "settings not initialized", nil)
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "failed to read request body", nil)
		return
	}

	var req AuthModeSwitchRequest
	if err := json.Unmarshal(body, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON", nil)
		return
	}

	// Validate mode.
	if req.Mode != "native" && req.Mode != "casdoor" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid auth mode: must be 'native' or 'casdoor'", nil)
		return
	}

	// If switching to Casdoor, check that test passed.
	if req.Mode == "casdoor" {
		testStatus := ""
		if raw, _, err := settings.Global.EffectiveValue(settings.ScopePlatform, "auth.casdoor.test_status", ""); err == nil {
			_ = json.Unmarshal(raw, &testStatus)
		}

		if testStatus != "success" {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "cannot switch to Casdoor: connection test not passed", nil)
			return
		}
	}

	// Confirm token check (simple version: require non-empty).
	if req.ConfirmToken == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "confirm_token required for safety", nil)
		return
	}

	// Get current mode.
	oldModeRaw, _, _ := settings.Global.EffectiveValue(settings.ScopePlatform, "auth.mode", "")
	var oldMode string
	_ = json.Unmarshal(oldModeRaw, &oldMode)

	if oldMode == req.Mode {
		respPkg.WriteJSONError(w, http.StatusBadRequest, fmt.Sprintf("already in %s mode", req.Mode), nil)
		return
	}

	// Perform the switch.
	store, ok := h.dbSettingsStore()
	if !ok {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "settings store not wired", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	_, err = store.Set(settings.ScopePlatform, "auth.mode", req.Mode)
	if err != nil {
		writeInternalWriteErr(w, "failed to switch auth mode", err)
		return
	}

	// Audit log.
	user, role, ip := authIdentity(r)
	settings.WriteAudit(ctx, h.db, settings.AuditEntry{
		SettingKey:   "auth.mode",
		Action:       "update",
		OldValue:     oldModeRaw,
		NewValue:     mustMarshalJSON(req.Mode),
		OperatorUser: user,
		OperatorRole: role,
		ClientIP:     ip,
	})

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"success":      true,
		"old_mode":     oldMode,
		"new_mode":     req.Mode,
		"effective_at": time.Now().UTC().Format(time.RFC3339),
		"note":         "认证模式已切换，建议重启服务以确保完全生效",
	})
}

// mustMarshalJSON marshals a value to JSON, panicking on error.
func mustMarshalJSON(v interface{}) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
