package admin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/config"
	"github.com/kaixuan/llm-gateway-go/internal/modelresponse"
	"github.com/kaixuan/llm-gateway-go/internal/providercap"
	"github.com/kaixuan/llm-gateway-go/internal/providers/mock"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/localservice"
	"github.com/kaixuan/llm-gateway-go/provider"
	providercatalog "github.com/kaixuan/llm-gateway-go/provider/catalog"
)

func extractID(path string) (int, bool) { //nolint:unused
	parts := splitPath(path)
	if len(parts) == 0 {
		return 0, false
	}
	id, err := strconv.Atoi(parts[len(parts)-1])
	if err != nil {
		return 0, false
	}
	return id, true
}

func splitPath(p string) []string {
	var parts []string
	for _, s := range splitSlash(p) {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return parts
}

func splitSlash(s string) []string {
	var parts []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '/' {
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	parts = append(parts, s[start:])
	return parts
}

func (h *Handler) checkProvider(w http.ResponseWriter, r *http.Request, providerID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()

	var code, displayName string
	var enabled bool
	err := h.db.QueryRow(ctx, `SELECT code, display_name, enabled FROM providers WHERE id = $1 AND tenant_id = 'default' AND deleted_at IS NULL`, providerID).Scan(&code, &displayName, &enabled)
	if err != nil {
		writeLookupErr(w, "provider not found", err)
		return
	}

	rows, err := h.db.Query(ctx, `
		SELECT c.id, c.label, c.secret_ciphertext, p.base_url, p.protocol
		FROM credentials c
		JOIN providers p ON p.id = c.provider_id
		WHERE c.provider_id = $1 AND c.status = 'active' AND p.enabled = TRUE
		ORDER BY c.id
	`, providerID)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()

	type credResult struct {
		CredentialID int    `json:"credential_id"`
		Label        string `json:"label"`
		Status       string `json:"status"`
		Error        string `json:"error,omitempty"`
	}
	results := []credResult{}
	checked := 0
	healthy := 0

	for rows.Next() {
		var credID int
		var label, baseURL, protocol string
		var ciphertext []byte
		if err := rows.Scan(&credID, &label, &ciphertext, &baseURL, &protocol); err != nil {
			slog.Warn("check-provider: scan row failed", "error", err.Error(), "label", label)
			continue
		}

		var healthStatus string
		errMsg := ""

		decrypted, decErr := h.decryptCredStr(string(ciphertext))
		if decErr != nil {
			healthStatus = "error"
			errMsg = "decrypt failed"
			results = append(results, credResult{CredentialID: credID, Label: label, Status: healthStatus, Error: errMsg}) //nolint:staticcheck // SA4010 false positive: results is read after loop
			continue
		}

		if _, probeErr := probeProvider(ctx, baseURL, protocol, decrypted); probeErr != nil {
			healthStatus = "unreachable"
			errMsg = probeErr.Error()
		} else {
			healthStatus = "healthy"
			healthy++
		}

		//nolint:errcheck // best-effort exec, non-critical
		h.db.Exec(ctx, `
			UPDATE credentials
			SET health_status = $1, health_error = $2, health_checked_at = NOW()
			WHERE id = $3
		`, healthStatus, errMsg, credID)

		results = append(results, credResult{CredentialID: credID, Label: label, Status: healthStatus, Error: errMsg}) //nolint:staticcheck // SA4010 false positive: results is read after loop
		checked++
	}
	// 迭代中断（连接断/超时）会让 checked/healthy 少算凭据，客户端无从分辨
	// "只有这么多凭据" 与 "只探测到一半"。
	if writeAggRowsErr(w, r.Context(), "providers.checkProvider", rows.Err()) {
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"accepted": true,
		"reason":   "health check completed",
		"checked":  checked,
		"healthy":  healthy,
	})
}

// ── Probe endpoints ──────────────────────────────────────────────────────────

// probeURL (POST /api/providers/probe-url) probes a base_url WITHOUT
// requiring an existing provider. Used by the "add provider" form:
// the user fills in base_url + optional api_key and clicks "探测".
//
// Body: { "base_url": "...", "api_key": "..." (optional) }
func (h *Handler) probeURL(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BaseURL string `json:"base_url"`
		APIKey  string `json:"api_key,omitempty"`
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	if req.BaseURL == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "base_url required", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	result := h.doProbeURL(ctx, req.BaseURL, req.APIKey)
	respPkg.WriteJSON(w, http.StatusOK, result)
}

// probeProviderURL (POST /api/providers/{id}/probe-url) probes a
// provider's base_url using its existing credentials. Used by the
// "edit provider" form: user sees current base_url + protocol and
// clicks "探测".
func (h *Handler) probeProviderURL(w http.ResponseWriter, r *http.Request, providerID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	var baseURL, protocol string
	err := h.db.QueryRow(ctx, `SELECT COALESCE(base_url,''), COALESCE(protocol,'openai-completions') FROM providers WHERE id = $1 AND tenant_id = 'default' AND deleted_at IS NULL`, providerID).Scan(&baseURL, &protocol)
	if err != nil {
		writeLookupErr(w, "provider not found", err)
		return
	}
	if baseURL == "" {
		respPkg.WriteJSON(w, http.StatusOK, probeURLResult{Reachable: false, Error: "provider has no base_url"})
		return
	}

	result := h.doProbeURL(ctx, baseURL, "")
	// If the provider has active credentials, try probing with each api_key
	// to get auth_ok status.
	var apiKey string
	rows, err := h.db.Query(ctx, `SELECT secret_ciphertext FROM credentials WHERE provider_id = $1 AND status = 'active' LIMIT 1`, providerID)
	if err == nil {
		defer rows.Close()
		if rows.Next() {
			var ciphertext []byte
			if rows.Scan(&ciphertext) == nil {
				if dec, decErr := h.decryptCredStr(string(ciphertext)); decErr == nil {
					apiKey = dec
				}
			}
		}
	}
	if apiKey != "" {
		result2 := h.doProbeURL(ctx, baseURL, apiKey)
		result.AuthOK = result2.AuthOK
		if result2.Reachable {
			result = result2
		}
	}

	respPkg.WriteJSON(w, http.StatusOK, result)
}

// doProbeURL is the shared probe logic. It tries the URL with each
// known protocol (openai-completions first, then anthropic-messages)
// and returns which protocol worked.
func (h *Handler) doProbeURL(ctx context.Context, baseURL, apiKey string) probeURLResult {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	protocols := []string{"openai-completions", "anthropic-messages"}

	hasKey := strings.TrimSpace(apiKey) != ""

	for _, protocol := range protocols {
		desc := providercap.Resolve(protocol, "")
		probeURL := providercap.ProbeEndpointURL(baseURL, desc)
		if probeURL == "" {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, "GET", probeURL, nil)
		if err != nil {
			continue
		}
		providercap.ApplyAuthHeaders(req, desc, apiKey)
		req.Header.Set("Content-Type", "application/json")

		client := &http.Client{Timeout: 8 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		//nolint:errcheck // best-effort close
		resp.Body.Close()

		// Accept 200, 401, 403 (auth required but reachable)
		if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			result := probeURLResult{
				Reachable:  true,
				Protocol:   protocol,
				HTTPStatus: resp.StatusCode,
				AuthOK:     resp.StatusCode == http.StatusOK || !hasKey,
			}
			if hasKey && resp.StatusCode == http.StatusOK {
				models, parseErr := modelresponse.ParseModelIDs(body)
				if parseErr != nil {
					result.ModelsErrorKind = modelresponse.Kind(parseErr)
					result.ModelsErrorPreview = modelresponse.Preview(parseErr)
				} else {
					result.ModelsCount = len(models)
					limit := 3
					if len(models) < limit {
						limit = len(models)
					}
					result.SampleModels = append(result.SampleModels, models[:limit]...)
				}
				if result.SampleModels == nil {
					result.SampleModels = []string{}
				}
			}
			return result
		}
	}

	// None of the known protocols worked
	msg := "无法连接到该 base_url"
	if hasKey {
		// Try again without auth to distinguish "unreachable" from "auth failed"
		if result := h.doProbeURL(ctx, baseURL, ""); result.Reachable {
			return probeURLResult{Reachable: true, Protocol: result.Protocol, AuthOK: false, HTTPStatus: 401, Error: "API Key 无效或凭据错误"}
		}
	}
	return probeURLResult{Reachable: false, Error: msg}
}

func probeProvider(ctx context.Context, baseURL, protocol, apiKey string) (bool, error) {
	if baseURL == "" {
		return false, fmt.Errorf("empty base URL")
	}
	desc := providercap.Resolve(protocol, "")
	if !desc.SupportsModelsEndpoint {
		return true, nil
	}
	result, err := doProbeRequest(ctx, modelsURLCandidatesForBase(baseURL), apiKey)
	if err != nil {
		return false, err
	}
	return result.statusCode == http.StatusOK, nil
}

func (h *Handler) handleProvidersRoot(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}
	switch r.Method {
	case http.MethodGet:
		h.listProviders(w, r)
	case http.MethodPost:
		h.createProvider(w, r)
	default:
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
	}
}

func (h *Handler) handleProviders(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	path := r.URL.Path
	stripPrefix := "/api/providers/"
	remaining := path[len(stripPrefix):]

	if remaining == "" {
		switch r.Method {
		case http.MethodGet:
			h.listProviders(w, r)
		case http.MethodPost:
			h.createProvider(w, r)
		default:
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
		return
	}

	// ── Root-level probe endpoints (no provider ID) ──
	if remaining == "probe-url" {
		if r.Method == http.MethodPost {
			h.probeURL(w, r)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
		return
	}

	idStr := remaining
	subPath := ""
	for i, c := range remaining {
		if c == '/' {
			idStr = remaining[:i]
			subPath = remaining[i+1:]
			break
		}
	}
	providerID, err := strconv.Atoi(idStr)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid provider id", nil)
		return
	}

	switch subPath {
	case "":
		switch r.Method {
		case http.MethodPatch:
			h.updateProvider(w, r, providerID)
		case http.MethodGet:
			h.getProvider(w, r, providerID)
		// 2026-08-31: 供应商软删除。级联将该供应商下未删除的凭据置为
		// 'deleted' 终态；行保留在表里供审计 / FK 完整。
		case http.MethodDelete:
			h.deleteProvider(w, r, providerID)
		default:
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "probe-url":
		if r.Method == http.MethodPost {
			h.probeProviderURL(w, r, providerID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "toggle":
		if r.Method == http.MethodPatch {
			h.toggleProvider(w, r, providerID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "check":
		if r.Method == http.MethodPost {
			h.checkProvider(w, r, providerID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "diagnose":
		switch r.Method {
		case http.MethodPost:
			h.startDiagnose(w, r, providerID)
		case http.MethodGet:
			h.getDiagnoseResult(w, r, providerID)
		default:
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "models":
		switch r.Method {
		case http.MethodDelete:
			h.clearProviderModels(w, r, providerID)
		case http.MethodGet:
			h.getProviderModels(w, r, providerID)
		// 2026-08-23: explicitly reject POST on /api/providers/{id}/models.
		// Earlier the dispatcher aliased POST→GET, which made
		// getProviderModels run on the read path while still parsing as a
		// POST in HTTP logs and downstream tooling. Frontend's getOrPost
		// helper also fell back GET→POST, so users observed repeated
		// `POST /api/providers/{id}/models 500` on environments missing
		// migration 361. Restored 2026-08-27 after d2cbaf88b reverted it.
		default:
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "models/":
		h.handleProviderModelOffer(w, r, providerID, "")
	case "query":
		if r.Method == http.MethodPost || r.Method == http.MethodGet {
			h.queryProviderModels(w, r, providerID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "refresh-models":
		switch r.Method {
		case http.MethodPost:
			h.startRefreshProviderModels(w, r, providerID)
		case http.MethodGet:
			h.getRefreshProviderModelsStatus(w, r, providerID)
		default:
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "logs":
		if r.Method == http.MethodGet || r.Method == http.MethodPost {
			h.providerLogs(w, r, providerID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "probe-history":
		if r.Method != http.MethodGet {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		h.handleProviderProbeHistory(w, r, providerID)
	case "probe-history/recent-failures":
		if r.Method != http.MethodGet {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		h.handleProviderProbeHistoryRecentFailures(w, r, providerID)
	case "probe-history/trigger":
		h.handleProviderProbeHistoryTrigger(w, r, providerID)
	case "probe-history/trigger-all":
		h.handleProviderProbeHistoryTriggerAll(w, r, providerID)
	case "node-probe-state/reset":
		if r.Method != http.MethodPost {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		h.handleNodeProbeStateReset(w, r, providerID)
	case "probe-states":
		if r.Method != http.MethodGet {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		h.handleProviderProbeStates(w, r, providerID)
	case "batch-recover":
		if r.Method == http.MethodPost {
			h.batchRecoverCredentials(w, r, providerID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "manual-disabled":
		if r.Method == http.MethodPatch {
			h.setProviderManualDisabled(w, r, providerID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "routable-summary":
		if r.Method == http.MethodGet {
			h.getRoutableSummary(w, r, providerID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "error-stats":
		// 审计修复 (2026-08-30)：P1-8 - Admin API 错误统计展示
		if r.Method == http.MethodGet {
			h.getProviderErrorStats(w, r, providerID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "credentials":
		h.handleProviderCredentials(w, r, providerID, "")
	case "set-free-models":
		if r.Method == http.MethodPost {
			h.setFreeModels(w, r, providerID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "POST required", nil)
		}
	case "settings":
		if r.Method == http.MethodGet {
			h.getProviderSettings(w, r, providerID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "endpoints":
		// 协议自适应方案 A4：provider_endpoint_protocols 管理面（admin/provider_endpoints.go）。
		h.handleProviderEndpoints(w, r, providerID, "")
	case "settings/":
		// Handle /api/providers/:id/settings/:key
		settingKey := strings.TrimPrefix(subPath, "settings/")
		if settingKey != "" {
			h.handleProviderSetting(w, r, providerID, settingKey)
		} else {
			http.NotFound(w, r)
		}
	default:
		if len(subPath) > 12 && subPath[:12] == "credentials/" {
			credPath := subPath[12:]
			h.handleProviderCredentials(w, r, providerID, credPath)
			return
		}
		if len(subPath) > 7 && subPath[:7] == "models/" {
			offerPath := subPath[7:]
			h.handleProviderModelOffer(w, r, providerID, offerPath)
			return
		}
		if strings.HasPrefix(subPath, "endpoints/") {
			h.handleProviderEndpoints(w, r, providerID, strings.TrimPrefix(subPath, "endpoints/"))
			return
		}
		if len(subPath) > 9 && subPath[:9] == "settings/" {
			settingKey := subPath[9:]
			h.handleProviderSetting(w, r, providerID, settingKey)
			return
		}
		http.NotFound(w, r)
	}
}

// mockProbeHiddenCodes 是 Mock Probe 通道自带的进程内供应商精确集合
// （internal/providers/mock 的 CodeFast / CodeSlow）。隐藏策略只作用于
// 这两个 code：历史种子（mock-openai / mock-anthropic 等）与运维自建的
// mock-x 供应商不受影响，保持可见（audit P3：原 NOT LIKE 'mock-%' 前缀
// 过滤爆炸半径过大，已收敛为精确集合）。
var mockProbeHiddenCodes = map[string]struct{}{
	mock.CodeFast: {},
	mock.CodeSlow: {},
}

// mockProbeFilterClause 返回 listProviders 使用的 mock 隐藏 SQL 谓词
// （与 mockProbeHiddenCodes 同一精确集合，两处须保持一致）。
func mockProbeFilterClause() string {
	return fmt.Sprintf("p.code NOT IN ('%s', '%s')", mock.CodeFast, mock.CodeSlow)
}

// mockProviderHidden 判断供应商行是否因 Mock Probe 隐藏策略被过滤
// （MockProbeHideInAdmin=true 且 code 属于探测通道自带供应商；listProviders
// 的应用层双保险分支）。每请求读 env，测试可用 t.Setenv 切换。
func mockProviderHidden(code string) bool {
	_, hit := mockProbeHiddenCodes[code]
	return config.MockProbeHideInAdmin() && hit
}

func (h *Handler) listProviders(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// Build dynamic WHERE clauses
	// 2026-08-31: 软删除的供应商（deleted_at 非空）不出现在任何列表里
	// —— 终态语义，与"停用（enabled=false）"区分（停用仍可恢复）。
	whereClauses := []string{"p.tenant_id = 'default'", "p.deleted_at IS NULL"}
	// Mock Probe 通道（2026-09-24，docs/design/2026-09-23-mock-probe-channel
	// §四 Step 7）：探测通道自带的 mock-fast / mock-slow 默认从 Admin 列表
	// 隐藏；显式 LLM_GATEWAY_MOCK_PROBE_HIDE_IN_ADMIN=false 放行（调试用）。
	// 精确集合过滤（audit P3）：不用 mock- 前缀 NOT LIKE——历史种子与运维
	// 自建的 mock-x 供应商必须保持可见。每请求读取，测试可用 t.Setenv 切换。
	if config.MockProbeHideInAdmin() {
		whereClauses = append(whereClauses, mockProbeFilterClause())
	}
	args := []any{}
	argIdx := 1

	if search := queryString(r, "search"); search != "" {
		whereClauses = append(whereClauses, fmt.Sprintf("p.display_name ILIKE $%d", argIdx))
		args = append(args, search+"%")
	}

	whereSQL := strings.Join(whereClauses, " AND ")

	query := fmt.Sprintf(`
		SELECT p.id, p.tenant_id, p.code, p.display_name, p.catalog_code,
		       p.is_custom, p.kind, p.category, p.protocol, p.base_url,
		       p.egress_profile, p.domestic, p.discount_rate::float8, p.enabled,
		       COALESCE(p.manual_disabled, FALSE) AS manual_disabled,
		       COALESCE(p.notes, ''),
		       p.network_quality_score, p.owner_user,
		       p.created_at, p.updated_at,
		       COALESCE(pc.vendor_name, pc.code, '') as vendor_name,
		       COALESCE(pc.header_profile_code, '') as header_profile_code,
		       COUNT(c.id) FILTER (WHERE c.status = 'active') AS active_credential_count,
		       COUNT(c.id) FILTER (WHERE c.health_status = 'healthy') AS healthy_credential_count,
		       COUNT(c.id) FILTER (WHERE c.health_status = 'warning') AS warning_credential_count,
		       COUNT(c.id) FILTER (WHERE c.health_status = 'unreachable') AS unreachable_credential_count,
		       MAX(c.health_checked_at) AS health_checked_at,
		       -- 900-series: routable count from VIEW (manual > auto priority)
		       COALESCE(rs.routable_count, 0)::int AS routable_binding_count,
		       COALESCE(rs.total_count, 0)::int AS total_binding_count,
		       -- 2026-06-19 quality fix mode (017_quality_fix_mode.sql).
		       -- Surface in the list response so the admin UI can render
		       -- the per-provider switch without a second round-trip.
		       COALESCE(p.quality_fix_mode, 'off') AS quality_fix_mode
		FROM providers p
		LEFT JOIN provider_catalog pc ON pc.code = COALESCE(NULLIF(p.catalog_code, ''), p.code)
		LEFT JOIN credentials c ON c.provider_id = p.id
		LEFT JOIN (
		    SELECT provider_id,
		           count(*) FILTER (WHERE is_routable) AS routable_count,
		           count(*) AS total_count
		    FROM v_routable_credential_models
		    WHERE tenant_id = 'default'
		    GROUP BY provider_id
		) rs ON rs.provider_id = p.id
		WHERE %s
		GROUP BY p.id, pc.code, pc.header_profile_code, pc.vendor_name, rs.routable_count, rs.total_count
		ORDER BY p.display_name ASC NULLS LAST, p.id ASC
	`, whereSQL)

	rows, err := h.db.Query(ctx, query, args...)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()

	type provider struct {
		ID                   int        `json:"id"`
		TenantID             string     `json:"tenant_id"`
		Code                 string     `json:"code"`
		DisplayName          string     `json:"display_name"`
		CatalogCode          *string    `json:"catalog_code"`
		IsCustom             bool       `json:"is_custom"`
		Kind                 string     `json:"kind"`
		Category             string     `json:"category"`
		Protocol             string     `json:"protocol"`
		BaseURL              string     `json:"base_url"`
		EgressProfile        string     `json:"egress_profile"`
		Domestic             bool       `json:"domestic"`
		DiscountRate         float64    `json:"discount_rate"`
		Enabled              bool       `json:"enabled"`
		ManualDisabled       bool       `json:"manual_disabled"`
		Notes                string     `json:"notes"`
		NetworkQualityScore  *string    `json:"network_quality_score"`
		OwnerUser            *string    `json:"owner_user"`
		CreatedAt            *time.Time `json:"created_at"`
		UpdatedAt            *time.Time `json:"updated_at"`
		VendorName           string     `json:"vendor_name"`
		HeaderProfileCode    string     `json:"header_profile_code"`
		ActiveCredCount      int        `json:"active_credential_count"`
		HealthyCredCount     int        `json:"healthy_credential_count"`
		WarningCredCount     int        `json:"warning_credential_count"`
		UnreachableCredCount int        `json:"unreachable_credential_count"`
		HealthCheckedAt      *time.Time `json:"health_checked_at"`
		FreeModelCount       int        `json:"free_model_count"`
		HealthStatus         string     `json:"health_status"`
		RoutableBindingCount int        `json:"routable_binding_count"`
		TotalBindingCount    int        `json:"total_binding_count"`
		QualityFixMode       string     `json:"quality_fix_mode"`
	}
	providers := make([]provider, 0)
	for rows.Next() {
		var p provider
		if err := rows.Scan(
			&p.ID, &p.TenantID, &p.Code, &p.DisplayName, &p.CatalogCode,
			&p.IsCustom, &p.Kind, &p.Category, &p.Protocol, &p.BaseURL,
			&p.EgressProfile, &p.Domestic, &p.DiscountRate, &p.Enabled,
			&p.ManualDisabled,
			&p.Notes, &p.NetworkQualityScore, &p.OwnerUser,
			&p.CreatedAt, &p.UpdatedAt,
			&p.VendorName, &p.HeaderProfileCode,
			&p.ActiveCredCount, &p.HealthyCredCount, &p.WarningCredCount, &p.UnreachableCredCount,
			&p.HealthCheckedAt,
			&p.RoutableBindingCount, &p.TotalBindingCount,
			&p.QualityFixMode,
		); err != nil {
			warnRowSkip("providers.list", err)
			continue
		}
		// Mock Probe 通道（2026-09-24）：应用层防御性过滤，与 WHERE 子句
		// 双保险（数据被手工插入 providers 表等边缘场景仍不泄漏到 UI）。
		if mockProviderHidden(p.Code) {
			continue
		}
		// Compute health_status from counts (same as Python).
		p.HealthStatus = "unknown"
		if p.HealthyCredCount > 0 {
			p.HealthStatus = "healthy"
		} else if p.WarningCredCount > 0 {
			p.HealthStatus = "warning"
		} else if p.UnreachableCredCount > 0 {
			p.HealthStatus = "unreachable"
		}

		// 2026-07-03 修正："可用" 筛选语义对齐路由层。
		// 后端路由层（provider/client.go 的 v.is_routable=TRUE、bg/model_probe.go
		// 的 COALESCE(p.manual_disabled,FALSE)=FALSE 等）把 enabled=true 且
		// 未手工禁用作为参与路由的必要条件。前端 /providers 页面的"可用"标签
		// (health_status=healthy) 也必须遵守同样的语义，否则会把已关闭 /
		// 手工禁用的供应商（即使其凭证恰好健康）误展示为可用。
		//
		// 这里在应用 health_status 过滤前做短路：当请求筛选 healthy 且当前
		// 供应商被禁用 / 手工禁用时直接跳过，不影响"全部 / 警告 / 不可用"等
		// 其它视图对凭证健康度的展示。
		if hs := queryString(r, "health_status"); hs == "healthy" {
			if !p.Enabled || p.ManualDisabled {
				continue
			}
		}
		p.FreeModelCount = 0 // TODO: join model_offers when table exists

		// Apply health_status filter (post-query like Python)
		if hs := queryString(r, "health_status"); hs != "" && hs != "all" {
			if p.HealthStatus != hs {
				continue
			}
		}

		providers = append(providers, p)
	}
	if writeAggRowsErr(w, r.Context(), "providers.list", rows.Err()) {
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, providers)
}

func (h *Handler) getProvider(w http.ResponseWriter, r *http.Request, id int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var p struct {
		ID                    int        `json:"id"`
		Code                  string     `json:"code"`
		DisplayName           string     `json:"display_name"`
		CatalogCode           *string    `json:"catalog_code"`
		Kind                  string     `json:"kind"`
		Category              string     `json:"category"`
		Protocol              string     `json:"protocol"`
		BaseURL               string     `json:"base_url"`
		EgressProfile         *string    `json:"egress_profile"`
		Domestic              bool       `json:"domestic"`
		DiscountRate          float64    `json:"discount_rate"`
		Enabled               bool       `json:"enabled"`
		ManualDisabled        bool       `json:"manual_disabled"`
		HeaderProfileCode     string     `json:"header_profile_code"`
		Notes                 *string    `json:"notes"`
		VendorName            *string    `json:"vendor_name"`
		ActiveCredCount       int        `json:"active_cred_count"`
		HealthyCredCount      int        `json:"healthy_cred_count"`
		WarningCredCount      int        `json:"warning_cred_count"`
		CoolingCredCount      int        `json:"cooling_cred_count"`
		UnreachableCredCount  int        `json:"unreachable_cred_count"`
		AvailableModelCount   int        `json:"available_model_count"`
		UnavailableModelCount int        `json:"unavailable_model_count"`
		ErrorRate24h          float64    `json:"error_rate_24h"`
		CreatedAt             *time.Time `json:"created_at"`
	}

	err := h.db.QueryRow(ctx, `
		SELECT p.id, COALESCE(p.code,''), COALESCE(p.display_name,''), p.catalog_code,
		       COALESCE(p.kind,''), COALESCE(p.category,''), COALESCE(p.protocol,''),
		       COALESCE(p.base_url,''), p.egress_profile, p.domestic,
		       COALESCE(p.discount_rate::float8, 0), p.enabled,
		       COALESCE(p.manual_disabled, false),
		       COALESCE(pc.header_profile_code, ''),
		       p.notes, pc.vendor_name,
		       COALESCE(ac.cnt, 0), COALESCE(hc.cnt, 0), COALESCE(wc.cnt, 0),
		       COALESCE(cc.cnt, 0), COALESCE(uc.cnt, 0),
		       COALESCE(am.cnt, 0), COALESCE(um.cnt, 0),
		       COALESCE((SELECT SUM(s.failure_count)::float8 / NULLIF(SUM(s.requests), 0)
		                   FROM request_stats_minute s
		                  WHERE s.provider_id = p.id
		                    AND s.tenant_id = p.tenant_id
		                    AND s.bucket >= now() - interval '24 hours'), 0),
		       p.created_at
		FROM providers p
		LEFT JOIN provider_catalog pc ON pc.code = p.catalog_code
		LEFT JOIN (SELECT provider_id, COUNT(*) cnt FROM credentials WHERE status='active' GROUP BY provider_id) ac ON ac.provider_id = p.id
		LEFT JOIN (SELECT provider_id, COUNT(*) cnt FROM credentials WHERE health_status='healthy' AND status='active' GROUP BY provider_id) hc ON hc.provider_id = p.id
		LEFT JOIN (SELECT provider_id, COUNT(*) cnt FROM credentials WHERE health_status='warning' GROUP BY provider_id) wc ON wc.provider_id = p.id
		LEFT JOIN (SELECT provider_id, COUNT(*) cnt FROM credentials WHERE circuit_state='open' GROUP BY provider_id) cc ON cc.provider_id = p.id
		LEFT JOIN (SELECT provider_id, COUNT(*) cnt FROM credentials WHERE availability_state='unreachable' GROUP BY provider_id) uc ON uc.provider_id = p.id
		LEFT JOIN (SELECT c.provider_id, COUNT(*) cnt FROM model_offers mo JOIN credentials c ON c.id = mo.credential_id WHERE mo.available=true GROUP BY c.provider_id) am ON am.provider_id = p.id
		LEFT JOIN (SELECT c.provider_id, COUNT(*) cnt FROM model_offers mo JOIN credentials c ON c.id = mo.credential_id WHERE mo.available=false GROUP BY c.provider_id) um ON um.provider_id = p.id
		-- 2026-08-31: 软删除的供应商不存在（列表与详情都不返回 404）。
		-- error_rate_24h（上面那个相关子查询）2026-10-18 由 canonical 视图改读
		-- request_stats_minute 分钟级滚存，并从「先聚合全部 provider 再
		-- LEFT JOIN 单行」改成相关子查询。两个原因都是结构性的：
		--
		-- 1) LEFT JOIN 派生表让 p.id = $1 推不进聚合侧，实测 24h 窗口下
		--    要对**所有** provider 的行做聚合（本机 EXPLAIN ANALYZE：
		--    57682 shared buffers）；相关子查询让 provider 过滤直接落到
		--    扫描侧。
		-- 2) canonical 视图 request_logs_with_current_month 是四路 UNION ALL
		--    （session_turns_hot ∪ session_turns ∪ 明细基表）+ details
		--    LATERAL 补列 + 两个 NOT EXISTS 反连接，扫 24h 窗口本机实测
		--    12.9s（下推 provider_id 后仍 7.6s）。详情接口 ctx 超时 5s，
		--    于是 /api/providers/14 稳定 500
		--    （"getProvider query failed: timeout: context deadline
		--    exceeded"），13/1 等也贴着 5s 线。
		--
		-- 换源不是新发明：usageTrendSource（admin/usage_trend_series.go）
		-- 早就把「带 provider 过滤」的读面分档到 request_stats_minute，
		-- 注释写明理由就是「避免明细分区慢扫」。error_rate_24h 同属
		-- provider 过滤的聚合，按同一条分档走。
		--
		-- 口径变化（已知且接受）：视图臂排除了有 session turn 的行，滚存臂
		-- 不排；分子分母的总体因此不同。本机同窗实测 provider 14：
		-- 视图 3533 行 / 0.0232，滚存 2487 行 / 0.0261——同一量级，
		-- 且滚存是仓库自己的成对 success_count/failure_count，比视图里
		-- request_status IN ('failure','') AND NOT success 的反推更直接。
		-- 写侧已按 ProbeTrafficExclusionPredicateView 剔除探针流量
		-- （bg/stats_minute_rollup.go:252）。
		WHERE p.id = $1 AND p.tenant_id = 'default' AND p.deleted_at IS NULL
	`, id).Scan(
		&p.ID, &p.Code, &p.DisplayName, &p.CatalogCode,
		&p.Kind, &p.Category, &p.Protocol, &p.BaseURL,
		&p.EgressProfile, &p.Domestic, &p.DiscountRate, &p.Enabled,
		&p.ManualDisabled, &p.HeaderProfileCode,
		&p.Notes, &p.VendorName,
		&p.ActiveCredCount, &p.HealthyCredCount, &p.WarningCredCount,
		&p.CoolingCredCount, &p.UnreachableCredCount,
		&p.AvailableModelCount, &p.UnavailableModelCount,
		&p.ErrorRate24h,
		&p.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "provider not found", nil)
			return
		}
		// 2026-07-07: distinguish "row not found" from real SQL errors. A
		// syntax error (e.g. stray `//` in the SQL template) was being
		// silently returned as 404, hiding the bug from operators.
		// log and surface as 500 so the failure mode is obvious.
		slog.Error("getProvider query failed", "id", id, "error", err)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "internal error: provider query failed", nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, p)
}

func (h *Handler) createProvider(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code        string  `json:"code"`
		DisplayName *string `json:"display_name"`
		BaseURL     *string `json:"base_url"`
		Protocol    *string `json:"protocol"`
		CatalogCode *string `json:"catalog_code"`
		Notes       *string `json:"notes"`
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	catalogCode := ""
	if req.CatalogCode != nil {
		catalogCode = *req.CatalogCode
	}

	// ── Custom provider (no catalog lookup) ──
	if catalogCode == "__custom__" || catalogCode == "" {
		code := req.Code
		if code == "" {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "code is required for custom provider", nil)
			return
		}
		displayName := code
		if req.DisplayName != nil && *req.DisplayName != "" {
			displayName = *req.DisplayName
		}
		baseURL := ""
		if req.BaseURL != nil {
			baseURL = *req.BaseURL
		}
		// 协议决策（2026-09-23 协议命名审计）：
		//   1. 显式指定 → 归一化校验（"openai-response" 这类错误拼写被
		//      纠正为 canonical 枚举，未知值 400 拒绝）；
		//   2. 未指定 → 按官方 baseURL 域名推断推荐协议（anthropic.com →
		//      anthropic-messages 等，见 provider/catalog 推荐基线），
		//      第三方域名回退 OpenAI 兼容。
		protocol := ""
		if req.Protocol != nil && *req.Protocol != "" {
			// 2026-11-28 协议自适应：唯一差异是额外接受 'adaptive' 选择器
			// （见 admin/adaptive_protocol.go），其余严格契约不变。
			normalized, normErr := normalizeProviderProtocolInput(*req.Protocol)
			if normErr != nil {
				respPkg.WriteJSONError(w, http.StatusBadRequest, normErr.Error(), nil)
				return
			}
			protocol = normalized
		} else {
			if recommended, _ := providercatalog.RecommendedProtocolForBaseURL(baseURL); recommended != "" {
				protocol = recommended
			} else {
				protocol = providercatalog.ProtocolOpenAICompletions
			}
		}

		var id int
		// 2026-08-31: 软删除后允许重添同 code 供应商 —— 冲突行若处于
		// deleted 态则复活（清 deleted_at / manual_disabled），活跃冲突
		// 仍返回 409。ON CONFLICT 的 DO UPDATE 带 WHERE 谓词：不满足时
		// 不产生行，QueryRow 返回 ErrNoRows → 走 409 分支。
		err := h.db.QueryRow(ctx, `
			INSERT INTO providers (tenant_id, code, display_name, base_url, protocol, is_custom, kind, category, enabled)
			VALUES ('default', $1, $2, $3, $4, TRUE, 'cloud', 'official', TRUE)
			ON CONFLICT (tenant_id, code) DO UPDATE SET
			    deleted_at = NULL,
			    display_name = EXCLUDED.display_name,
			    base_url = EXCLUDED.base_url,
			    protocol = EXCLUDED.protocol,
			    manual_disabled = FALSE,
			    enabled = TRUE,
			    updated_at = NOW()
			WHERE providers.deleted_at IS NOT NULL
			RETURNING id
		`, code, displayName, baseURL, protocol).Scan(&id)
		if err != nil {
			if strings.Contains(err.Error(), "duplicate key") || errors.Is(err, pgx.ErrNoRows) {
				respPkg.WriteJSONError(w, http.StatusConflict, "provider already exists: "+code, nil)
				return
			}
			writeInternalErr(w, "create failed", err)
			return
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{"id": id, "message": "ok"})
		return
	}

	// ── Catalog-based provider ──
	var catProtocol, catBaseURL, catHeaderProfile, catKind, catCapabilities string
	err := h.db.QueryRow(ctx, `
		SELECT protocol, base_url_template, COALESCE(header_profile_code,''), COALESCE(kind,'cloud'),
		       COALESCE(capabilities::text, '{}')
		FROM provider_catalog WHERE code = $1
	`, catalogCode).Scan(&catProtocol, &catBaseURL, &catHeaderProfile, &catKind, &catCapabilities)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "unknown catalog code: "+catalogCode, nil)
		return
	}

	// 2026-09-07 本地托管供应商（migration 671）：catalog kind='local' 的条目
	// （local-ollama / local-mlx-lm / ...）创建 kind='local' 供应商。
	// base_url 默认取 catalog 模板（127.0.0.1 + 默认端口），Docker 部署时
	// 调用方把它覆盖成 host.docker.internal:<port>/v1。创建成功后自动
	// 生成占位凭据（本地服务不校验 API key，占位值不可修改）。
	localKind := isLocalKind(catKind)

	code := catalogCode
	displayName := code
	if req.DisplayName != nil && *req.DisplayName != "" {
		displayName = *req.DisplayName
	}
	baseURL := catBaseURL
	if req.BaseURL != nil && *req.BaseURL != "" {
		baseURL = *req.BaseURL
	}
	if localKind {
		// ★ 目录模板带**字面占位符**（★ `provider_catalog.base_url_template`
		//   的本地条目形如 "http://{host}:{port}/v1" ★）⇒ ★ 而前端（★
		//   `web/src/views/SimpleProvidersView.vue` ★）**原样**把它当 base_url 提交
		//   ⇒ ⇒ ★ `url.Parse` 直接报 `invalid port ":{port}" after host` ★
		//   ⇒ ⇒ ★ UI 建本地供应商**必然 400** ★★
		//
		// ★ 所以这里**先渲染再校验**：★ 主机用**本部署的首选本地主机**
		//   （★ `localservice.PrimaryHost` ★：★ 容器内 host.docker.internal、
		//   ★ 原生 127.0.0.1 ★）＋ 端口用目录的 `capabilities.default_port`
		//   ⇒ ★ 与扫描／启动／注册**同一把尺子** ★
		//   （★ 已经是具体地址的 ⇒ 逐字原样保留、★ 不覆盖运营的显式配置 ★）
		caps := localservice.ParseCapabilities(catCapabilities)
		baseURL = localservice.RenderLocalBaseURL(baseURL, localservice.PrimaryHost(), caps.DefaultPort)
		if msg := validateLocalBaseURL(baseURL); msg != "" {
			respPkg.WriteJSONError(w, http.StatusBadRequest, msg, nil)
			return
		}
	}
	protocol := catProtocol
	if req.Protocol != nil && *req.Protocol != "" {
		protocol = *req.Protocol
	}

	providerKind := "cloud"
	if localKind {
		providerKind = LocalProviderKind
	}

	var id int
	// 2026-08-31: 同 custom 分支 —— 冲突行已软删除则复活，活跃冲突 409。
	// 2026-09-07 本地托管：kind='local' 但 category 走 'self_host'
	// （providers_category_check 不允许新枚举；self_host 语义一致）。
	category := "official"
	if localKind {
		category = "self_host"
	}
	err = h.db.QueryRow(ctx, `
		INSERT INTO providers (tenant_id, code, display_name, base_url, protocol, catalog_code, is_custom, kind, category, enabled)
		VALUES ('default', $1, $2, $3, $4, $5, FALSE, $6, $7, TRUE)
		ON CONFLICT (tenant_id, code) DO UPDATE SET
		    deleted_at = NULL,
		    display_name = EXCLUDED.display_name,
		    base_url = EXCLUDED.base_url,
		    protocol = EXCLUDED.protocol,
		    manual_disabled = FALSE,
		    enabled = TRUE,
		    updated_at = NOW()
		WHERE providers.deleted_at IS NOT NULL
		RETURNING id
	`, code, displayName, baseURL, protocol, catalogCode, providerKind, category).Scan(&id)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") || errors.Is(err, pgx.ErrNoRows) {
			// 2026-09-07 本地供应商幂等注册：已存在的 kind='local' 供应商
			// 不再一律 409 —— 渲染残留的 {host}/{port} 模板占位符（历史
			// seed 出来的坏 base_url）并补建占位凭据后返回 200，让
			// register-local-provider.sh 可以安全地重复执行。
			if localKind {
				if existingID, credID, ok := h.repairLocalProvider(ctx, code, baseURL); ok {
					respPkg.WriteJSON(w, http.StatusOK, map[string]any{
						"id":            existingID,
						"message":       "ok (repaired existing local provider)",
						"kind":          LocalProviderKind,
						"credential_id": credID,
					})
					return
				}
			}
			respPkg.WriteJSONError(w, http.StatusConflict, "provider already exists: "+code, nil)
			return
		}
		writeInternalErr(w, "create failed", err)
		return
	}

	// 本地供应商：自动生成免 key 占位凭据（幂等，失败不影响供应商创建结果）。
	credID := int64(0)
	if localKind {
		credID = h.ensureLocalCredential(ctx, id, displayName)
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"id":            id,
		"message":       "ok",
		"kind":          providerKind,
		"credential_id": credID,
	})
}

func (h *Handler) updateProvider(w http.ResponseWriter, r *http.Request, id int) {
	var req struct {
		DisplayName    *string  `json:"display_name"`
		Name           *string  `json:"name"`
		BaseURL        *string  `json:"base_url"`
		Protocol       *string  `json:"protocol"`
		Kind           *string  `json:"kind"`
		Category       *string  `json:"category"`
		DiscountRate   *float64 `json:"discount_rate"`
		EgressProfile  *string  `json:"egress_profile"`
		Notes          *string  `json:"notes"`
		Enabled        *bool    `json:"enabled"`
		QualityFixMode *string  `json:"quality_fix_mode"`
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// 2026-08-31: 软删除的供应商不可再被更新（行已不可见，PATCH 应
	// 404 而不是静默改一行谁都看不到的数据）。
	var alive bool
	if err := h.db.QueryRow(ctx, `SELECT TRUE FROM providers WHERE id = $1 AND tenant_id = 'default' AND deleted_at IS NULL`, id).Scan(&alive); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "provider not found", nil)
		} else {
			writeInternalErr(w, "load provider failed", err)
		}
		return
	}

	// Track whether base_url or protocol changed — if so, auto-reprobe all active credentials.
	needsReprobe := false

	// 2026-09-07 本地托管供应商保护：
	//   - kind 不可改（local ↔ cloud 会破坏凭据/探活/计费契约）；
	//   - base_url 仍允许改（Docker 部署切换 host.docker.internal 等场景），
	//     但必须仍是回环/私网地址。
	currentKind := h.providerKindByID(ctx, id)
	isLocal := isLocalKind(currentKind)
	if isLocal && req.Kind != nil && !isLocalKind(*req.Kind) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "cannot change kind of a local provider", nil)
		return
	}
	if isLocal && req.BaseURL != nil {
		if msg := validateLocalBaseURL(*req.BaseURL); msg != "" {
			respPkg.WriteJSONError(w, http.StatusBadRequest, msg, nil)
			return
		}
	}

	if req.DisplayName != nil {
		//nolint:errcheck // best-effort exec, non-critical
		h.db.Exec(ctx, `UPDATE providers SET display_name = $1, updated_at = now() WHERE id = $2`, *req.DisplayName, id)
	}
	if req.Name != nil && req.DisplayName == nil {
		//nolint:errcheck // best-effort exec, non-critical
		h.db.Exec(ctx, `UPDATE providers SET display_name = $1, updated_at = now() WHERE id = $2`, *req.Name, id)
	}
	if req.BaseURL != nil {
		// ★★★ 2026-12-02 12h 修订审计轮 P1-3（★ 真源写失败不得被吞 ★★★）：
		//
		//	★ 原实现是 `//nolint:errcheck` 的 best-effort exec ⇒ ★ **写失败无感知** ★
		//	★ 而 base_url 是**真源**（★ provider_endpoint_protocols 是它的派生副本 ★）
		//	★ ⇒ ★ 真源写失败时、★ **下游的副本同步仍按【请求值】写** ★
		//	★ ⇒ ★ 两份副本就此**分叉**：★ 真源仍是旧址、★ 副本是新址 ★
		//	★ ⇒ ★ 而端点选择器在协议匹配命中端点行时**一律取副本地址**
		//	  （★ internal/endpointselect 的 stage1a/1b/1c 全是 `BaseURL: ep.BaseURL` ★）
		//	★ ⇒ ★ **副本赢了真源** ⇒ ★ 生效地址与真源不一致 ★
		//	★ ⇒ ★ 而操作者收到的是 **200 OK** ⇒ ★ 毫无线索 ★
		//	★ ⇒ ★ 且「副本 ≡ 真源」这条刚被 08dc28dc2 恢复的不变式**再次破裂** ★
		//
		//	★ ⇒ ★ 修法：★ **真源写失败 ⇒ 立即报错返回（★ 500 ★）** ★
		//	  ⇒ ★ 且**不**再继续写副本（★ 副本必须以真源写成功为前提 ★）
		//	  ⇒ ★ 操作者立刻知道「这次没改成」⇒ ★ 而不是「显示改成了、实际生效在别处」★
		//
		// ★ ★★ 为什么只有 base_url 升级为「必须成功」★★：
		//
		//	★ 其余字段（★ display_name / notes / discount_rate … ★）是**展示/策略面** ★
		//	★ ⇒ ★ 写失败不改变路由行为 ⇒ ★ best-effort 是合理的 ★
		//	★ 而 base_url **直接决定请求发往哪里** ⇒ ★ 静默失败是不可接受的 ★
		if _, err := h.providerWriteFace().Exec(ctx, `UPDATE providers SET base_url = $1, updated_at = now() WHERE id = $2`, *req.BaseURL, id); err != nil {
			writeInternalWriteErr(w, "providers.update.baseURL", err)
			return
		}
		needsReprobe = true
	}
	if req.Protocol != nil {
		// R59 audit (S3-F1): the PATCH path was a normalization bypass —
		// vapeur-style legacy spellings (e.g. "openai-response") could re-enter
		// the table through it after createProvider was fixed. Same contract
		// as create: normalize or 400.
		// 2026-11-28 协议自适应：与 create 同一契约（含 'adaptive' 选择器）。
		normalized, normErr := normalizeProviderProtocolInput(*req.Protocol)
		if normErr != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, normErr.Error(), nil)
			return
		}
		//nolint:errcheck // best-effort exec, non-critical
		h.db.Exec(ctx, `UPDATE providers SET protocol = $1, updated_at = now() WHERE id = $2`, normalized, id)
		needsReprobe = true
	}
	if req.Kind != nil {
		//nolint:errcheck // best-effort exec, non-critical
		h.db.Exec(ctx, `UPDATE providers SET kind = $1, updated_at = now() WHERE id = $2`, *req.Kind, id)
	}
	if req.Category != nil {
		//nolint:errcheck // best-effort exec, non-critical
		h.db.Exec(ctx, `UPDATE providers SET category = $1, updated_at = now() WHERE id = $2`, *req.Category, id)
	}
	if req.DiscountRate != nil {
		//nolint:errcheck // best-effort exec, non-critical
		h.db.Exec(ctx, `UPDATE providers SET discount_rate = $1, updated_at = now() WHERE id = $2`, *req.DiscountRate, id)
	}
	if req.EgressProfile != nil {
		//nolint:errcheck // best-effort exec, non-critical
		h.db.Exec(ctx, `UPDATE providers SET egress_profile = $1, updated_at = now() WHERE id = $2`, *req.EgressProfile, id)
	}
	if req.Notes != nil {
		//nolint:errcheck // best-effort exec, non-critical
		h.db.Exec(ctx, `UPDATE providers SET notes = $1, updated_at = now() WHERE id = $2`, *req.Notes, id)
	}
	if req.Enabled != nil {
		//nolint:errcheck // best-effort exec, non-critical
		h.db.Exec(ctx, `UPDATE providers SET enabled = $1, updated_at = now() WHERE id = $2`, *req.Enabled, id)
	}
	if req.QualityFixMode != nil {
		if _, err := h.db.Exec(ctx, `UPDATE providers SET quality_fix_mode = $1, updated_at = now() WHERE id = $2`, *req.QualityFixMode, id); err != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "quality_fix_mode update failed: "+err.Error(), nil)
			return
		}
	}

	// ★ 端点行副本对齐（2026-12-02 第 148 轮实测）：provider_endpoint_protocols
	//   是 providers.base_url 的派生副本；副本陈旧时，端点选择器会在协议匹配
	//   命中它之后**直接用副本的地址发请求** ⇒ 本地供应商在容器里必然连不上
	//   （127.0.0.1 指的是容器自己）。判据（kind='local'）在 SQL 里 ⇒ 非本地
	//   供应商调用它是无操作。
	//   ★ 放在 protocol / kind 两处更新**之后** ⇒ 用的是生效后的协议。
	if req.BaseURL != nil {
		h.syncLocalProviderEndpoint(ctx, id, *req.BaseURL)
	}

	// ── Auto reprobe on base_url/protocol change ──
	if needsReprobe {
		ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel2()
		rows, err := h.db.Query(ctx2, `SELECT id FROM credentials WHERE provider_id = $1 AND status = 'active'`, id)
		if err == nil {
			var credIDs []int
			for rows.Next() {
				var cid int
				if scanErr := rows.Scan(&cid); scanErr != nil {
					warnRowSkip("providers.update.autoReprobe", scanErr)
					continue
				}
				credIDs = append(credIDs, cid)
			}
			// 重探测是 update 的副作用旁路（best-effort）：漏掉的凭据只是
			// 没被自动探测，不能反过来把已经成功的 update 打成 500。
			if rerr := rows.Err(); rerr != nil {
				slog.Warn("providers.update auto-reprobe credential list truncated", "provider_id", id, "error", rerr)
			}
			rows.Close()
			for _, cid := range credIDs {
				cid := cid
				go func(pid, cid int) {
					taskID, taskErr := insertBackgroundTask(context.Background(), h.db, "health_check", &pid, &cid,
						map[string]any{"provider_id": pid, "credential_id": cid, "source": "auto_on_provider_update"})
					if taskErr != nil {
						slog.Warn("auto-reprobe: task insert failed", "provider_id", pid, "credential_id", cid, "error", taskErr)
						return
					}
					h.runHealthCheck(pid, cid, "", taskID)
				}(id, cid)
			}
		}
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"message": "updated"})
}

func (h *Handler) toggleProvider(w http.ResponseWriter, r *http.Request, id int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	// 2026-08-31: 软删除行不参与启停切换。
	tag, err := h.db.Exec(ctx, `UPDATE providers SET enabled = NOT enabled WHERE id = $1 AND deleted_at IS NULL`, id)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "toggle failed", nil)
		return
	}
	if tag.RowsAffected() == 0 {
		respPkg.WriteJSONError(w, http.StatusNotFound, "provider not found", nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"message": "toggled"})
}

// deleteProvider 软删除供应商。
//
// 2026-08-31 operator request: 供应商删除使用软删除（deleted_at）。
// 与"停用"（enabled=false / manual_disabled=true）的区别：停用仅让该
// 供应商从路由剔除，但仍出现在所有列表里（"已禁用"分组）；软删除
// 是终态，listProviders / getProvider 一律以 deleted_at IS NULL 过滤，
// 列表/详情/路由表都不再返回该供应商。
//
// 行保留在表里以维持 model_offers / credentials / credential_model_bindings
// 的 FK 完整，并保留历史 _request_logs 的可追溯性。后续如需硬删可单独
// 走清理任务（带 backup 窗口），不在本端点范围内。
//
// 副作用：
//   - 同步将该供应商下所有 status <> 'deleted' 的凭据置为 'deleted'，
//     保持凭据层面"软删除随供应商一起"的一致语义；
//   - 失效所有候选缓存与 sticky 路由，避免脏路由命中已删除供应商的
//     凭据；
//   - 写一条 routing_audit_log。
func (h *Handler) deleteProvider(w http.ResponseWriter, r *http.Request, id int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	tx, err := h.db.Begin(ctx)
	if err != nil {
		writeInternalErr(w, "begin delete provider failed", err)
		return
	}
	defer func() {
		if rbErr := tx.Rollback(ctx); rbErr != nil && !strings.Contains(rbErr.Error(), "tx is closed") {
			slog.Warn("deleteProvider rollback failed", "provider_id", id, "error", rbErr)
		}
	}()

	// 1) 把供应商置为软删除态。幂等：若已经是 deleted_at 非空，
	//    返回 200 + already deleted；不重置时间戳，不写新 audit 行。
	var existingDeletedAt *time.Time
	err = tx.QueryRow(ctx, `
		SELECT deleted_at FROM providers
		WHERE id = $1 AND tenant_id = 'default'
		FOR UPDATE
	`, id).Scan(&existingDeletedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "provider not found", nil)
		} else {
			writeInternalErr(w, "load provider failed", err)
		}
		return
	}
	if existingDeletedAt != nil {
		if err := tx.Commit(ctx); err != nil {
			slog.Warn("deleteProvider commit (already deleted) failed", "provider_id", id, "error", err)
		}
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{
			"message":     "already deleted",
			"provider_id": id,
			"deleted_at":  existingDeletedAt,
		})
		return
	}

	now := time.Now().UTC()
	if _, err := tx.Exec(ctx, `
		UPDATE providers
		SET deleted_at = $1,
		    enabled = FALSE,
		    manual_disabled = TRUE,
		    updated_at = $1
		WHERE id = $2 AND tenant_id = 'default' AND deleted_at IS NULL
	`, now, id); err != nil {
		writeInternalWriteErr(w, "delete provider failed", err)
		return
	}

	// 2) 级联软删除该供应商下所有未删除的凭据。复用凭据层 'deleted'
	//    终态（migration 627）以保持列表过滤语义一致；lifecycle 同步置
	//    'retired'（与单凭据删除路径对齐，双轴终态）。
	//    RETURNING id 收集受影响凭据，提交后逐个清 sticky 路由与
	//    每凭据缓存——否则 L2 sticky 会在 TTL 内继续把新会话粘到
	//    已删凭据上。
	cascadedRows, err := tx.Query(ctx, `
		UPDATE credentials
		SET status = 'deleted',
		    lifecycle_status = 'retired',
		    updated_at = NOW()
		WHERE provider_id = $1
		  AND status <> 'deleted'
		RETURNING id
	`, id)
	if err != nil {
		writeInternalWriteErr(w, "cascade delete credentials failed", err)
		return
	}
	var cascadedCredIDs []int
	for cascadedRows.Next() {
		var cid int
		if err := cascadedRows.Scan(&cid); err != nil {
			cascadedRows.Close()
			writeInternalErr(w, "cascade delete scan failed", err)
			return
		}
		cascadedCredIDs = append(cascadedCredIDs, cid)
	}
	cascadedRows.Close()
	if err := cascadedRows.Err(); err != nil {
		writeInternalErr(w, "cascade delete iterate failed", err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		writeInternalWriteErr(w, "commit delete provider failed", err)
		return
	}

	provider.InvalidateAllCandidateCache()
	for _, cid := range cascadedCredIDs {
		provider.InvalidateCredentialKeyCache(cid)
		// ★ 2026-12-06（L385 轮 · 保留区降级边界轮）：★ provider 被删 ⇒
		// ★ 下面的凭据**不再存在** ⇒ ★ 这是**降级**语义 ★ ⇒ ★ 兜底保留区
		// ★ 把它们**列入排除集** ★ ⇒ ★ 末次兜底**不会** serve 含它们的旧计划 ★。
		provider.InvalidateCandidateCacheForCredentialDemoting(cid)
		provider.ResetKeyRotatorForCredential(cid)
		if h.stickyCache != nil {
			if cleared, scErr := h.stickyCache.ClearForCredential(cid); scErr != nil {
				slog.Warn("deleteProvider: clear sticky failed", "provider_id", id, "credential_id", cid, "error", scErr)
			} else if cleared > 0 {
				slog.Info("deleteProvider: cleared sticky bindings", "provider_id", id, "credential_id", cid, "cleared", cleared)
			}
		}
	}

	h.writeAuditLog(r, "provider.deleted", "provider", id, map[string]any{
		"soft_deleted":            true,
		"cascaded_credential_cnt": len(cascadedCredIDs),
		"cascaded_credential_ids": cascadedCredIDs,
		"deleted_at":              now,
	})

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"message":                 "deleted",
		"provider_id":             id,
		"deleted_at":              now,
		"cascaded_credential_cnt": len(cascadedCredIDs),
	})
}

func (h *Handler) handleSeedFromCatalog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	type createdProvider struct {
		ID          int    `json:"id"`
		Code        string `json:"code"`
		DisplayName string `json:"display_name"`
	}

	created := make([]createdProvider, 0)

	rows, err := h.db.Query(ctx, `
		INSERT INTO providers (
			tenant_id, code, display_name, catalog_code, protocol, base_url,
			kind, category, domestic, egress_profile, enabled
		)
		SELECT
			'default',
			pc.code,
			pc.display_name,
			pc.code,
			COALESCE(pc.protocol, 'openai-completions'),
			COALESCE(pc.base_url_template, ''),
			COALESCE(pc.kind, 'cloud'),
			COALESCE(pc.category, 'official'),
			COALESCE(pc.domestic, TRUE),
			COALESCE(pc.default_egress_profile, 'direct'),
			TRUE
		FROM provider_catalog pc
		WHERE pc.hidden IS NOT TRUE
		  AND NOT EXISTS (
			SELECT 1 FROM providers p
			WHERE p.tenant_id = 'default' AND p.catalog_code = pc.code
		)
		ORDER BY pc.code
		RETURNING id, code, display_name
	`)
	if err != nil {
		writeInternalErr(w, "seed failed", err)
		return
	}
	defer rows.Close()

	for rows.Next() {
		var cp createdProvider
		if err := rows.Scan(&cp.ID, &cp.Code, &cp.DisplayName); err != nil {
			warnRowSkip("providers.seedFromCatalog", err)
			continue
		}
		created = append(created, cp)
	}
	// INSERT ... RETURNING 的迭代中断会让 "Seeded N new providers" 的 N 与
	// 实际插入数不一致（写入已提交，报告缺行比失败更难排查）。
	if writeAggRowsErr(w, r.Context(), "providers.seedFromCatalog", rows.Err()) {
		return
	}

	var total int
	//nolint:errcheck // scan error non-critical
	h.db.QueryRow(ctx, `SELECT COUNT(*) FROM providers WHERE tenant_id = 'default' AND deleted_at IS NULL`).Scan(&total)

	respPkg.WriteJSON(w, http.StatusCreated, map[string]any{
		"message":   fmt.Sprintf("Seeded %d new providers from catalog", len(created)),
		"created":   len(created),
		"total":     total,
		"providers": created,
	})
}

// SeedProvidersFromCatalog creates provider rows for every catalog entry that
// does not yet exist. Safe to call on every startup (idempotent).
// Returns the number of newly created providers.
func SeedProvidersFromCatalog(ctx context.Context, db *pgxpool.Pool, encryptCred func([]byte) (string, error)) (int, error) {
	if db == nil {
		return 0, nil
	}
	tag, err := db.Exec(ctx, `
		INSERT INTO providers (
			tenant_id, code, display_name, catalog_code, protocol, base_url,
			kind, category, domestic, egress_profile, enabled
		)
		SELECT
			'default',
			pc.code,
			pc.display_name,
			pc.code,
			COALESCE(pc.protocol, 'openai-completions'),
			COALESCE(pc.base_url_template, ''),
			COALESCE(pc.kind, 'cloud'),
			COALESCE(pc.category, 'official'),
			COALESCE(pc.domestic, TRUE),
			COALESCE(pc.default_egress_profile, 'direct'),
			TRUE
		FROM provider_catalog pc
		WHERE pc.hidden IS NOT TRUE
		  AND NOT EXISTS (
			SELECT 1 FROM providers p
			WHERE p.tenant_id = 'default' AND p.catalog_code = pc.code
		)
		ON CONFLICT (tenant_id, code) DO NOTHING
	`)
	if err != nil {
		return 0, err
	}
	created := int(tag.RowsAffected())

	// F-10: 为新创建的本地供应商自动创建占位凭据（2026-09-07 审计修复）。
	// 本地供应商无计费概念，必须有可用凭据才能被路由选中。
	if created > 0 {
		ensureLocalCredentialsForSeededProviders(ctx, db, encryptCred)
	}

	return created, nil
}

// EncryptCredentialBytes exposes the handler's credential encryptor for the
// boot-time catalog seeding path（占位 key 也走 Fernet/AES 加密链路，
// 2026-10-26 修复：此前播种明文落库，admin 刷新/健康检查解密失败）。
func (h *Handler) EncryptCredentialBytes(plaintext []byte) (string, error) {
	return h.encryptCred(plaintext)
}

// ensureLocalCredentialsForSeededProviders 为所有缺少凭据的本地供应商创建占位凭据。
// Best-effort：失败只记日志，不阻塞 seed 流程。
// 2026-10-26 修复：占位 key 一律经 encryptCred 加密落库（encryptCred == nil
// 时才回落明文并大声告警——那会重新制造 decrypt 失败的存量）。
func ensureLocalCredentialsForSeededProviders(ctx context.Context, db *pgxpool.Pool, encryptCred func([]byte) (string, error)) {
	if db == nil {
		return
	}

	// 查找所有没有活跃凭据的本地供应商
	rows, err := db.Query(ctx, `
		SELECT p.id, p.display_name
		FROM providers p
		WHERE p.tenant_id = 'default'
		  AND p.deleted_at IS NULL
		  AND p.kind = 'local'
		  AND NOT EXISTS (
			SELECT 1 FROM credentials c
			WHERE c.provider_id = p.id AND c.status <> 'deleted'
		)
	`)
	if err != nil {
		slog.Warn("seed local credentials: query providers failed", "error", err)
		return
	}
	defer rows.Close()

	for rows.Next() {
		var providerID int
		var displayName string
		if err := rows.Scan(&providerID, &displayName); err != nil {
			warnRowSkip("providers.seedLocalCredentials", err)
			continue
		}

		// 创建占位凭据：加密链路与 ensureLocalCredential（admin API 路径）
		// 同一实现——明文占位会让 refresh-models/健康检查在解密步失败。
		cipher := localNoKeyPlaceholder
		if encryptCred != nil {
			enc, encErr := encryptCred([]byte(localNoKeyPlaceholder))
			if encErr != nil {
				slog.Warn("seed local credentials: encrypt placeholder failed; falling back to plaintext (decrypt seam tolerates it)",
					"provider_id", providerID, "provider", displayName, "error", encErr)
			} else {
				cipher = enc
			}
		} else {
			slog.Warn("seed local credentials: no encryptor wired; storing plaintext placeholder (decrypt seam tolerates it)",
				"provider_id", providerID, "provider", displayName)
		}
		_, credErr := db.Exec(ctx, `
			INSERT INTO credentials (
				provider_id, label, secret_ciphertext, status,
				concurrency_limit, fp_slot_limit, balance_usd, plan_type
			)
			VALUES ($1, 'local', $2, 'active', 4, 4, 1000.0, 'free')
			ON CONFLICT (provider_id) WHERE label = 'local' AND status <> 'deleted'
			DO NOTHING
		`, providerID, []byte(cipher))

		if credErr != nil {
			slog.Warn("seed local credentials: create credential failed",
				"provider_id", providerID,
				"provider", displayName,
				"error", credErr,
			)
		} else {
			slog.Info("seed local credentials: created placeholder credential",
				"provider_id", providerID,
				"provider", displayName,
			)
		}
	}
	// 显式 best-effort（函数头注）：漏掉几家供应商的占位凭据下次启动会补，
	// 但必须留痕，否则"部分供应商没有凭据"会长期无人发现。
	if rerr := rows.Err(); rerr != nil {
		slog.Warn("seed local credentials: provider list truncated; some placeholders skipped", "error", rerr)
	}
}

func (h *Handler) handleProviderCredentials(w http.ResponseWriter, r *http.Request, providerID int, credPath string) {
	if credPath == "" {
		switch r.Method {
		case http.MethodPost:
			h.addCredential(w, r, providerID)
		case http.MethodGet:
			h.listCredentials(w, r, providerID)
		default:
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
		return
	}

	credIDStr := credPath
	subPath := ""
	for i, c := range credPath {
		if c == '/' {
			credIDStr = credPath[:i]
			subPath = credPath[i+1:]
			break
		}
	}
	credID, err := strconv.Atoi(credIDStr)
	if err != nil || credID <= 0 {
		// ★ 2026-12-29（供应商凭据统一测试验收缺口轮）★：**补 `<= 0` 守卫**。
		//
		//	根因：`strconv.Atoi` 对 "-1" / "0" **不返回 error** ⇒ 旧判据
		//	（只查 err）放行了**零与负数**凭据 ID ⇒ 它们一路走到
		//	`credentials` 表的 WHERE 子句。
		//
		//	危害面：
		//	① `DELETE /api/providers/{id}/credentials/-1` ⇒ UPDATE 影响
		//	   **0 行**（不是错误行）⇒ 但语句本身被执行；
		//	② 更要紧的是**两条路径口径不一致** ——
		//	   `admin/credential_secret_routes.go:34` 的同一类解析**有**
		//	   `|| credID <= 0` 守卫 ⇒ 同一个「非法凭据 ID」在
		//	   `/api/credentials/{id}/…` 是 400，在
		//	   `/api/providers/{id}/credentials/{cid}` 却能进到落库。
		//
		//	修法：与 secrets 路径对齐，补 `credID <= 0` ⇒ 统一 400。
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid credential id", nil)
		return
	}
	if subPath == "keys" || strings.HasPrefix(subPath, "keys/") {
		// 2026-08-10: per-credential multi-key management (migration 076).
		//   GET    /api/providers/{id}/credentials/{cid}/keys        list extra keys (masked)
		//   POST   .../keys          add an extra key
		//   DELETE .../keys/{kid}    remove an extra key
		//   PATCH  .../keys/{kid}    reset an extra key's status to active
		h.handleCredentialKeys(w, r, providerID, credID)
		return
	}

	switch subPath {
	case "":
		switch r.Method {
		case http.MethodPatch:
			h.updateCredential(w, r, providerID, credID)
		case http.MethodDelete:
			h.deleteCredential(w, r, providerID, credID)
		default:
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "reveal":
		if r.Method == http.MethodPost {
			h.revealCredential(w, r, providerID, credID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "rotate-primary-key":
		if r.Method == http.MethodPost {
			h.rotateCredentialPrimaryKey(w, r, providerID, credID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "check", "check-health":
		if r.Method == http.MethodPost {
			h.startCheckCredentialHealth(w, r, providerID, credID)
		} else if r.Method == http.MethodGet {
			// R65：同步健康检查——文件头注（provider_cred_lifecycle.go）自
			// 声明的 GET 面此前从未接线（handler 挂 //nolint:unused 死代码），
			// 本次接线使其成为真实 API。
			h.checkCredentialHealth(w, r, providerID, credID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "usage":
		if r.Method == http.MethodGet {
			h.getCredentialUsage(w, r, credID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "lifecycle":
		if r.Method == http.MethodPatch {
			h.updateCredentialLifecycle(w, r, providerID, credID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "refresh-balance":
		// Migration 721 (2026-09-18): on-demand vendor balance probe so the
		// operator doesn't wait for the floor-guard 5-min sweep after a
		// recharge or a manual balance correction. GET-only vendor balance
		// API — never consumes tokens.
		if r.Method == http.MethodPost {
			h.refreshCredentialBalance(w, r, providerID, credID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "models":
		// 2026-09-11 audit: handleCredentialModels (credential_models.go:
		// GET list / POST manual add / DELETE clear) and the per-credential
		// refresh were implemented but never routed — the frontend's
		// CredentialModelsPanel got "404 page not found" and the only
		// interactive model-offer drawer surface was unreachable.
		h.handleCredentialModels(w, r, providerID, credID)
	case "refresh-models":
		if r.Method == http.MethodPost {
			h.refreshCredentialModels(w, r, providerID, credID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "manual-disabled":
		if r.Method == http.MethodPatch {
			h.setCredentialManualDisabled(w, r, providerID, credID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "default-probe-model":
		if r.Method == http.MethodPatch {
			h.setDefaultProbeModel(w, r, providerID, credID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "pick-default-probe-model":
		if r.Method == http.MethodPost {
			h.pickDefaultProbeModel(w, r, providerID, credID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "reset-availability":
		if r.Method == http.MethodPost {
			h.resetCredentialAvailability(w, r, providerID, credID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "reset-quota":
		if r.Method == http.MethodPost {
			h.resetCredentialQuota(w, r, providerID, credID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "reset-fp-slots":
		if r.Method == http.MethodPost {
			h.resetCredentialFpSlots(w, r, providerID, credID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "release-fp-slot":
		if r.Method == http.MethodPost {
			h.releaseCredentialFpSlot(w, r, providerID, credID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	case "fp-slot-stats":
		if r.Method == http.MethodGet {
			h.getCredentialFpSlotStats(w, r, providerID, credID)
		} else {
			respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		}
	default:
		http.NotFound(w, r)
	}
}

func (h *Handler) handleTasks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	path := r.URL.Path
	stripPrefix := "/api/tasks/"
	remaining := path[len(stripPrefix):]
	if remaining == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "task_id required", nil)
		return
	}

	taskID, err := strconv.ParseInt(remaining, 10, 64)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid task_id", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	task, err := getBackgroundTask(ctx, h.db, taskID)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "task not found", nil)
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, task)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// =============================================================================
// Probe model picker helpers (shared with bg package)
// =============================================================================

// pickProbeResult is the shared return type for picker functions.
type pickProbeResult struct {
	Model  string
	Source string
}

// bgPickProbeModel is a thin adapter to the bg-package picker.
// Defined here to avoid an import cycle (admin does not import bg).
// getProviderSettings returns all provider-level setting overrides.
// GET /api/providers/:id/settings
