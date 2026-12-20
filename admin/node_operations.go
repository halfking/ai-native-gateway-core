// Package admin — node_operations.go
//
// V3.2 (2026-08-13) 节点操作 API：同步测试 + 启停切换。
//
// Routes (registered in RegisterRoutes):
//
//	POST  /api/admin/providers/{id}/test-now   同步探测一个节点（5s 超时兜底）
//	PATCH /api/admin/providers/{id}/enable     启用/禁用节点（切 manual_disabled + 候选缓存失效）
//
// 与现有端点的区别：
//   - /api/credentials/{id}/test (credential_state_handlers.go) 是异步 202，
//     本端点 test-now 是同步返回真实延迟，供首页"点击节点测试"即时反馈。
//   - /api/credentials/clear-manual-disabled 只能清除禁用，
//     本端点 enable 支持双向切换（启用/禁用）。
//
// 权限：super_admin / admin_key（写操作走 RequireSuperAdminForWrite）。
// 审计：操作写结构化日志；TODO(V3.2 DB-01 就绪后) 对接 request_state_transitions。
package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/jsonbody"
	"github.com/kaixuan/llm-gateway-go/internal/providercap"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/internal/upstreamurl"
	"github.com/kaixuan/llm-gateway-go/provider"
	providercatalog "github.com/kaixuan/llm-gateway-go/provider/catalog"
)

// nodeTestNowResponse 是 test-now 的返回结构。
type nodeTestNowResponse struct {
	ProviderID int    `json:"provider_id"`
	LatencyMs  int64  `json:"latency_ms"`
	Status     string `json:"status"` // healthy | unreachable | auth_failed | error
	TestedAt   string `json:"tested_at"`
	Error      string `json:"error,omitempty"`
}

// handleNodeTestNow 同步探测一个 provider 节点，5s 超时兜底。
// POST /api/admin/providers/{id}/test-now
func (h *Handler) handleNodeTestNow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if RequireSuperAdminForWrite(w, r) {
		return
	}

	providerID, ok := parseProviderIDFromPath(w, r)
	if !ok {
		return
	}

	// 提取 operator ID（用于限流）
	operatorID := extractOperatorID(r)

	// 5s 超时兜底（rule: 不得挂住）
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// 取 provider 的 base URLs + 一个可用 credential 的 apiKey
	baseURLs, apiKey, err := h.nodeProbeTargets(ctx, providerID)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "provider probe targets not found: "+err.Error(), nil)
		return
	}

	// 获取 credential_id（用于限流）
	var credentialID int
	err = h.db.QueryRow(ctx, `
		SELECT c.id FROM credentials c
		WHERE c.provider_id = $1 AND c.status = 'active'
		  AND COALESCE(c.manual_disabled, false) = false
		ORDER BY c.id LIMIT 1`, providerID).Scan(&credentialID)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, fmt.Sprintf("no active credential found: %v (provider_id=%d)", err, providerID), nil)
		return
	}

	// 限流检查：1 req/s per-cred + 10 req/min per-operator
	if err := h.rateLimiter.checkTestNow(ctx, credentialID, operatorID); err != nil {
		respPkg.WriteJSONError(w, http.StatusTooManyRequests, err.Error(), nil)
		return
	}

	start := time.Now()
	result, probeErr := doProbeRequest(ctx, baseURLs, apiKey)
	latency := time.Since(start).Milliseconds()

	resp := nodeTestNowResponse{
		ProviderID: providerID,
		LatencyMs:  latency,
		TestedAt:   time.Now().UTC().Format(time.RFC3339),
	}
	switch {
	case probeErr != nil:
		resp.Status = "unreachable"
		resp.Error = probeErr.Error()
	case !result.authOK:
		resp.Status = "auth_failed"
		resp.Error = "credential rejected by provider"
	default:
		resp.Status = "healthy"
	}

	slog.Info("node test-now",
		"provider_id", providerID,
		"status", resp.Status,
		"latency_ms", latency,
		"operator_id", operatorID,
		"source", "web_api")

	// 异步审计（不阻塞响应）
	h.auditLogger.auditTestNow(providerID, operatorID, resp.Status, latency)

	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// nodeProbeTargets 取 provider 的候选 base URL 与一个可用 credential 的解密 apiKey。
// 复用现有 probe 模式：secret_ciphertext + decryptCredStr + modelsURLCandidatesForBase。
type credentialSessionPingResponse struct {
	CredentialID int    `json:"credential_id"`
	Model        string `json:"model"`
	LatencyMs    int64  `json:"latency_ms"`
	Status       string `json:"status"`
	// Probe 显式标记本响应来自 session-ping 探测端点，便于审计与流量治理将
	// "只发 ping、无真实业务" 的请求从生产统计里剥离。2026-09-23。
	Probe     bool   `json:"probe"`
	TestedAt  string `json:"tested_at"`
	ErrorCode string `json:"error_code,omitempty"`
	Error     string `json:"error,omitempty"`
}

// handleCredentialSessionPing sends one bounded chat request through the exact
// credential and model selected in the node drawer.
// POST /api/admin/credentials/{id}/session-ping {"model":"..."}
func (h *Handler) handleCredentialSessionPing(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	credentialID, ok := parseProviderIDFromPath(w, r)
	if !ok {
		return
	}
	var req struct {
		Model string `json:"model"`
	}
	if err := jsonbody.DecodeRequest(r, &req, 4096, true); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid JSON", nil)
		return
	}
	req.Model = strings.TrimSpace(req.Model)
	if req.Model == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "model required", nil)
		return
	}

	// 2026-09-25: 5s → 15s（与 bg.probeChatClient 对齐）。openai-responses
	// 中转（vapeur 实测 ~2s/次）在冷启动首连下 5s 预算不足，误报 timeout。
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	var providerID int
	var baseURL, protocol, catalogCode, providerKind string
	var ciphertext []byte
	err := h.db.QueryRow(ctx, `
		SELECT p.id, p.base_url, COALESCE(p.protocol, ''), COALESCE(p.catalog_code, ''), COALESCE(p.kind, ''), c.secret_ciphertext
		FROM credentials c
		JOIN providers p ON p.id = c.provider_id
		JOIN credential_model_bindings cmb ON cmb.credential_id = c.id
		JOIN provider_models pm ON pm.id = cmb.provider_model_id
		WHERE c.id = $1 AND pm.raw_model_name = $2 AND p.enabled = TRUE
		LIMIT 1
	`, credentialID, req.Model).Scan(&providerID, &baseURL, &protocol, &catalogCode, &providerKind, &ciphertext)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "credential-model binding not found", nil)
		return
	}
	apiKey, err := h.decryptCredStrForProviderKind(string(ciphertext), providerKind)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "decrypt credential failed", nil)
		return
	}
	operatorID := extractOperatorID(r)
	if h.rateLimiter != nil {
		if err := h.rateLimiter.checkTestNow(ctx, credentialID, operatorID); err != nil {
			respPkg.WriteJSONError(w, http.StatusTooManyRequests, err.Error(), nil)
			return
		}
	}

	startedAt := time.Now()
	status, errorCode, message := h.runCredentialSessionPing(ctx, baseURL, protocol, catalogCode, apiKey, req.Model)
	latency := time.Since(startedAt).Milliseconds()
	response := newCredentialSessionPingResponse(credentialID, req.Model, status, errorCode, message, latency)
	slog.Info("credential session ping", "credential_id", credentialID, "model", req.Model, "status", status, "latency_ms", latency, "operator_id", operatorID, "source", "web_api")
	if h.auditLogger != nil {
		h.auditLogger.auditTestNow(providerID, operatorID, status, latency)
	}
	respPkg.WriteJSON(w, http.StatusOK, response)
}

// newCredentialSessionPingResponse 构造 session-ping 响应体。R64（2026-09-25）
// 从 handleCredentialSessionPing 内联字面量抽出为纯函数：原字面量漏赋
// Probe 字段（恒 false，死字段），现在此处单点置 true，并使响应构造可脱离
// DB 依赖直接单测。
func newCredentialSessionPingResponse(credentialID int, model, status, errorCode, message string, latencyMs int64) credentialSessionPingResponse {
	return credentialSessionPingResponse{
		CredentialID: credentialID,
		Model:        model,
		LatencyMs:    latencyMs,
		Status:       status,
		// R64（2026-09-25）：显式标记本响应来自 session-ping 探测端点——
		// 审计与流量治理凭它把"只发 ping、无真实业务"的请求从生产统计剥离。
		Probe:     true,
		TestedAt:  time.Now().UTC().Format(time.RFC3339),
		ErrorCode: errorCode,
		Error:     message,
	}
}

func (h *Handler) runCredentialSessionPing(ctx context.Context, baseURL, protocol, catalogCode, apiKey, model string) (status, errorCode, message string) {
	// 2026-09-06: 复用 providercap 动态协议适配，支持 anthropic-messages 等多协议。
	// 2026-09-25: 先归一协议拼写（providers.protocol 无 CHECK 约束，"openai-
	// response" 等别名会静默落入 chat 默认分支），与 bg.probeDescriptorFor
	// 同一入口语义。
	if normed, normErr := providercatalog.NormalizeProviderProtocol(protocol); normErr == nil {
		protocol = normed
	}
	desc := providercap.Resolve(protocol, catalogCode)
	endpoint := providercap.ProbeEndpointURL(baseURL, desc)
	if endpoint == "" {
		return "error", "invalid_protocol", "unsupported protocol or empty base URL"
	}

	// 根据协议构造请求体：Anthropic Messages / OpenAI Responses / OpenAI Chat
	var payload []byte
	var err error
	if desc.ChatProbeEndpoint == upstreamurl.EpMessages {
		// Anthropic Messages API format
		payload, err = json.Marshal(map[string]any{
			"model":      model,
			"max_tokens": 1,
			"messages": []map[string]any{
				{"role": "user", "content": "ping"},
			},
		})
	} else if desc.ChatProbeEndpoint == upstreamurl.EpResponses {
		// OpenAI Responses API format (2026-09-25 vapeur/hxt-local 事故)：
		// openai-responses 供应商按其原生协议探测。此前恒走 chat +
		// max_tokens=1，vapeur 对 gpt-5.6-terra 直接 400 "Could not finish
		// the message because max_tokens or model output limit was reached"。
		// max_output_tokens=32：Responses API 下限 16（vapeur 实测 400
		// "Expected >= 16"），见 providercap.ResponsesProbeMaxOutputTokens。
		payload, err = json.Marshal(map[string]any{
			"model":             model,
			"input":             "ping",
			"max_output_tokens": providercap.ResponsesProbeMaxOutputTokens,
			"stream":            false,
		})
	} else {
		// OpenAI Chat Completions format (default)
		payload, err = json.Marshal(map[string]any{
			"model":      model,
			"max_tokens": 1,
			"stream":     false,
			"messages":   []map[string]string{{"role": "user", "content": "ping"}},
		})
	}
	if err != nil {
		return "error", "encode_error", "could not encode ping request"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "error", "invalid_endpoint", "provider endpoint is invalid"
	}
	providercap.ApplyAuthHeaders(req, desc, apiKey)
	h.applyCatalogHeaderProfile(ctx, req, catalogCode)
	req.Header.Set("Content-Type", "application/json")
	// 2026-09-25: 5s → 15s，与 ctx 预算及 bg.probeChatClient 对齐——
	// responses 中转冷启动首连即超 5s（vapeur 实测误报 timeout）。
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded {
			return "timeout", "timeout", "session ping timed out"
		}
		return "unreachable", "transport_error", "provider could not be reached"
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices && isChatPingResponse(body) {
		return "healthy", "", ""
	}
	message = strings.TrimSpace(string(body))
	if len(message) > 500 {
		message = message[:500]
	}
	// 2026-09-06: 当供应商返回空响应体时，使用通用错误提示避免前端显示"会话 Ping 失败：error"
	if message == "" {
		message = fmt.Sprintf("provider returned HTTP %d with empty body", resp.StatusCode)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return "auth_failed", "auth_failed", "credential rejected by provider"
	case resp.StatusCode == http.StatusNotFound:
		return "model_not_found", "model_not_found", message
	case resp.StatusCode >= http.StatusInternalServerError:
		return "upstream_error", "upstream_5xx", message
	case resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices:
		return "error", "invalid_response", "provider returned an invalid chat response"
	default:
		return "error", fmt.Sprintf("http_%d", resp.StatusCode), message
	}
}

func isChatPingResponse(body []byte) bool {
	// OpenAI Chat Completions format
	var oaiResp struct {
		Choices json.RawMessage `json:"choices"`
	}
	if json.Unmarshal(body, &oaiResp) == nil && len(oaiResp.Choices) > 0 {
		return true
	}
	// Anthropic Messages format (2026-09-06)
	var anthResp struct {
		Type    string          `json:"type"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(body, &anthResp) == nil && anthResp.Type == "message" && len(anthResp.Content) > 0 {
		return true
	}
	// OpenAI Responses API format (2026-09-25)：status=completed/incomplete
	// 且带 output 数组即证明上游按 Responses 协议应答（incomplete 仍证明
	// key/模型/端点全部可用，仅输出预算耗尽）。chat completion 的
	// object="chat.completion" 不会命中。
	var responsesResp struct {
		Object string          `json:"object"`
		Status string          `json:"status"`
		Output json.RawMessage `json:"output"`
	}
	if json.Unmarshal(body, &responsesResp) == nil &&
		responsesResp.Object == "response" &&
		responsesResp.Status != "" &&
		json.Valid(responsesResp.Output) {
		return true
	}
	return false
}

func (h *Handler) nodeProbeTargets(ctx context.Context, providerID int) ([]string, string, error) {
	var baseURL, protocol, providerKind string
	var ciphertext []byte
	err := h.db.QueryRow(ctx, `
		SELECT p.base_url, COALESCE(p.protocol, ''), COALESCE(p.kind, ''), COALESCE((
		  SELECT c.secret_ciphertext FROM credentials c
		  WHERE c.provider_id = p.id AND c.status = 'active'
		    AND COALESCE(c.manual_disabled, false) = false
		  ORDER BY c.id LIMIT 1
		), '')
		FROM providers p WHERE p.id = $1 AND p.enabled = TRUE`, providerID).
		Scan(&baseURL, &protocol, &providerKind, &ciphertext)
	if err != nil {
		return nil, "", err
	}
	if baseURL == "" {
		return nil, "", fmt.Errorf("provider %d has no base_url", providerID)
	}
	apiKey := ""
	ct := normalizeLocalProviderCiphertext(string(ciphertext), providerKind)
	if len(ct) > 0 {
		decrypted, decErr := h.decryptCredStr(ct)
		if decErr != nil {
			return nil, "", fmt.Errorf("decrypt credential failed: %w", decErr)
		}
		apiKey = decrypted
	}
	return modelsURLCandidatesForBase(baseURL), apiKey, nil
}

// handleNodeToggle 启用/禁用一个 provider 节点。
// PATCH /api/admin/providers/{id}/enable
//
// 行为：
//   - 禁用：manual_disabled=true，立即从路由候选摘除（候选缓存失效）
//   - 启用：manual_disabled=false，重新入池
//
// 安全门禁：
//   - 二次确认：X-Confirm: yes（必填）
//   - reason 必填
//   - Idempotency-Key 24h 缓存（防重复执行）
func (h *Handler) handleNodeToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPatch && r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	if RequireSuperAdminForWrite(w, r) {
		return
	}

	providerID, ok := parseProviderIDFromPath(w, r)
	if !ok {
		return
	}

	// 二次确认门禁：X-Confirm header 必须为 "yes"
	if r.Header.Get("X-Confirm") != "yes" {
		respPkg.WriteJSONError(w, http.StatusPreconditionRequired, "X-Confirm: yes header required for enable operation", nil)
		return
	}

	var req nodeEnableRequest
	if err := jsonbody.DecodeRequest(r, &req, jsonbody.MaxRequiredBody, true); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid json: "+err.Error(), nil)
		return
	}

	// reason 必填
	if req.Reason == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "reason is required", nil)
		return
	}

	// Idempotency-Key（可选，24h 缓存防重复执行）
	idempotencyKey := r.Header.Get("Idempotency-Key")
	if idempotencyKey != "" {
		// 检查 24h 内是否已执行过
		cached, err := h.checkIdempotencyCache(r.Context(), idempotencyKey)
		if err == nil && cached {
			respPkg.WriteJSONError(w, http.StatusConflict, fmt.Sprintf("idempotency key already used within 24h: %s", idempotencyKey), nil)
			return
		}
	}

	// 提取 operator + correlation ID
	operatorID := extractOperatorID(r)
	correlationID := r.Header.Get("X-Correlation-ID")
	if correlationID == "" {
		correlationID = fmt.Sprintf("admin-toggle-%d-%d", providerID, time.Now().UnixNano())
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// 切换该 provider 下所有 credential 的 manual_disabled
	tag, err := h.db.Exec(ctx, `
		UPDATE credentials SET manual_disabled = $1, updated_at = now()
		WHERE provider_id = $2`, !req.Enabled, providerID)
	if err != nil {
		writeInternalWriteErr(w, "provider update failed", err)
		return
	}
	if tag.RowsAffected() == 0 {
		respPkg.WriteJSONError(w, http.StatusNotFound, fmt.Sprintf("no credentials found under provider (provider_id=%d)", providerID), nil)
		return
	}

	// 立即失效路由候选缓存（按 credential 精细失效，避免全量清空）
	var credIDs []int
	rows, qerr := h.db.Query(ctx, `SELECT id FROM credentials WHERE provider_id = $1`, providerID)
	if qerr == nil {
		defer rows.Close()
		for rows.Next() {
			var id int
			if err := rows.Scan(&id); err == nil {
				credIDs = append(credIDs, id)
			} else {
				warnRowSkip("nodeToggle.credentialIDs", err)
			}
		}
		// best-effort：PG 侧的 manual_disabled UPDATE 已经提交成功，缓存失效
		// 与 URSM 同步是补偿动作，中断只留痕不 500（否则操作员会以为启停失败
		// 而重试，实际是已经改了 PG 的）。
		if err := rows.Err(); err != nil {
			slog.Warn("admin node toggle credential id rows iteration aborted",
				"op", "nodeToggle.credentialIDs", "provider_id", providerID, "error", err)
		}
	}
	for _, cid := range credIDs {
		// ★ 2026-12-06（L385 轮 · 保留区降级边界轮）：★ 方向由 req.Enabled
		// ★ 决定 ★ ⇒ ★ **停用**是**降级**语义（★ 兜底保留区把该凭据**列入
		// ★ 排除集** ★ ⇒ ★ 末次兜底**不会** serve 含它的旧计划 ★）；
		// ★ **启用**是中性事件（★ 排除集**不动** ★）。
		if req.Enabled {
			provider.InvalidateCandidateCacheForCredential(cid)
		} else {
			provider.InvalidateCandidateCacheForCredentialDemoting(cid)
		}
	}

	// 2026-09-06: provider 级批量启停也需要同步 URSM v2 manual_hold，
	// 否则批量禁用/启用后 Redis 侧仍保留旧的运行态标记（尤其是重新启用时，
	// manual_hold 未清除会继续阻断路由，即使 PG manual_disabled 已改为 false）。
	// best-effort：单个 credential 的 URSM 同步失败不阻断整体响应，因为该
	// 端点一次可能涉及数十个 credential；失败详情通过响应字段暴露给操作员，
	// 操作员可对失败的 credential 单独调用 force_enable/force_disable 补偿。
	ursmAppliedCount, ursmErrorCount := 0, 0
	if h.ursmV2 != nil {
		manualDisabled := !req.Enabled
		for _, cid := range credIDs {
			result := h.applyURSMManualDisabled(ctx, cid, manualDisabled, req.Reason, operatorID)
			ursmAppliedCount += result.models - result.errors
			ursmErrorCount += result.errors
		}
	}

	slog.Info("node enable toggled",
		"provider_id", providerID,
		"enabled", req.Enabled,
		"reason", req.Reason,
		"operator_id", operatorID,
		"correlation_id", correlationID,
		"idempotency_key", idempotencyKey,
		"credentials_affected", tag.RowsAffected(),
		"source", "web_api")

	// 异步审计（写 request_state_transitions）
	h.auditLogger.auditNodeToggle(providerID, req.Enabled, req.Reason, operatorID, correlationID, idempotencyKey)

	// 记录 idempotency key（24h 过期）
	if idempotencyKey != "" {
		_ = h.setIdempotencyCache(context.Background(), idempotencyKey, 24*time.Hour)
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"provider_id":             providerID,
		"enabled":                 req.Enabled,
		"credentials_affected":    tag.RowsAffected(),
		"candidate_cache_cleared": len(credIDs),
		"correlation_id":          correlationID,
		"ursm_v2_models_applied":  ursmAppliedCount,
		"ursm_v2_models_errored":  ursmErrorCount,
	})
}

// parseProviderIDFromPath 从路径解析 provider id（兼容 {id} 通配）。
func parseProviderIDFromPath(w http.ResponseWriter, r *http.Request) (int, bool) {
	idStr := r.PathValue("id")
	if idStr == "" {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "provider id required", nil)
		return 0, false
	}
	var id int
	if _, err := fmt.Sscanf(idStr, "%d", &id); err != nil || id <= 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid provider id", nil)
		return 0, false
	}
	return id, true
}
