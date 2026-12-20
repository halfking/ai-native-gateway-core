package admin

// provider_cred_lifecycle.go — extracted from providers.go (2026-06-21
// audit §3 single-file-bloat remediation, fourth cut). This file owns
// the post-creation lifecycle of a credential: reveal, update lifecycle
// metadata, reset availability/quota, run health checks, recover batches,
// and surface usage stats. Together with provider_credential.go (CRUD)
// it forms the complete credential story for a provider.
//
// Endpoints:
//   POST   /api/providers/{id}/credentials/{cid}/reveal          revealCredential
//   PATCH  /api/providers/{id}/credentials/{cid}/lifecycle     updateCredentialLifecycle
//   POST   /api/providers/{id}/credentials/{cid}/reset-availability  resetCredentialAvailability
//   POST   /api/providers/{id}/credentials/{cid}/reset-quota        resetCredentialQuota
//   POST   /api/providers/{id}/credentials/{cid}/check-health       startCheckCredentialHealth
//   GET    /api/providers/{id}/credentials/{cid}/check-health       checkCredentialHealth
//   POST   /api/providers/{id}/credentials/{cid}/recover            batchRecoverCredentials
//   GET    /api/providers/{id}/credentials/{cid}/usage             getCredentialUsage
//
// Background workers (runHealthCheck / doHealthCheck) are called from
// startCheckCredentialHealth via the bg.Tasks queue.
//
// Self-contained: only stdlib + same-package helpers. No internal/* deps.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/modelresponse"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/provider"
)

var credentialLifecycleStatuses = map[string]struct{}{
	"active":    {},
	"disabled":  {},
	"suspended": {},
	"retired":   {},
}

func isCredentialLifecycleStatus(value string) bool {
	_, ok := credentialLifecycleStatuses[value]
	return ok
}

func setCredentialLifecycleStatus(ctx context.Context, db dbExec, providerID, credID int, status string) (bool, error) {
	// 2026-08-31: status='deleted' 是终态，lifecycle 通道不允许再翻回
	// active（UI 抽屉的 lifecycle 切换会走这里，不拦会削弱删除语义；
	// status 过滤本身仍兜底，这里是双保险）。
	tag, err := db.Exec(ctx, `UPDATE credentials SET lifecycle_status = $1 WHERE id = $2 AND provider_id = $3 AND status <> 'deleted'`, status, credID, providerID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (h *Handler) revealCredential(w http.ResponseWriter, r *http.Request, providerID, credID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var ciphertext []byte
	// 2026-08-31: 已删（deleted）凭据与已停用（disabled）一样不允许
	// reveal —— 删除是终态，明文密钥不应再可被取出。
	err := h.db.QueryRow(ctx, `
		SELECT secret_ciphertext FROM credentials
		WHERE id = $1 AND provider_id = $2 AND status NOT IN ('disabled', 'deleted')
	`, credID, providerID).Scan(&ciphertext)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found", nil)
		return
	}
	if len(ciphertext) == 0 {
		respPkg.WriteJSONError(w, http.StatusNotFound, "no secret stored", nil)
		return
	}

	plaintext, err := h.decryptCredStr(string(ciphertext))
	if err != nil {
		slog.Warn("credential decrypt failed", "credential_id", credID, "error", err)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "decryption failed", nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"credential_id": credID,
		"api_key":       plaintext,
	})
	h.writeAuditLog(r, "credential.secret_revealed", "credential", credID, map[string]any{
		"provider_id": providerID,
	})
}

func (h *Handler) updateCredentialLifecycle(w http.ResponseWriter, r *http.Request, providerID, credID int) {
	var req struct {
		LifecycleStatus string `json:"lifecycle_status"`
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	if !isCredentialLifecycleStatus(req.LifecycleStatus) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid lifecycle_status", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	updated, err := setCredentialLifecycleStatus(ctx, h.db, providerID, credID, req.LifecycleStatus)
	if err != nil {
		slog.Error("update credential lifecycle failed", "provider_id", providerID, "credential_id", credID, "lifecycle_status", req.LifecycleStatus, "error", err)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "update credential lifecycle failed", nil)
		return
	}
	if !updated {
		respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found", nil)
		return
	}
	provider.InvalidateAllCandidateCache()
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"message": "updated"})
}

func (h *Handler) resetCredentialAvailability(w http.ResponseWriter, r *http.Request, providerID, credID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tag, err := h.db.Exec(ctx, `
		UPDATE credentials
		SET availability_state = 'ready', availability_recover_at = NULL,
		    state_reason_code = NULL, state_reason_detail = NULL, state_updated_at = now()
		WHERE id = $1 AND provider_id = $2 AND status <> 'deleted'
	`, credID, providerID)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "reset availability failed", nil)
		return
	}
	if tag.RowsAffected() == 0 {
		respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found", nil)
		return
	}
	provider.InvalidateAllCandidateCache()
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"message": "reset"})
}

func (h *Handler) resetCredentialQuota(w http.ResponseWriter, r *http.Request, providerID, credID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tag, err := h.db.Exec(ctx, `
		UPDATE credentials
		SET quota_state = 'ok', quota_recover_at = NULL,
		    state_reason_code = NULL, state_reason_detail = NULL,
		    state_updated_at = now()
		WHERE id = $1 AND provider_id = $2 AND status <> 'deleted'
	`, credID, providerID)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "reset quota failed", nil)
		return
	}
	if tag.RowsAffected() == 0 {
		respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found", nil)
		return
	}
	provider.InvalidateAllCandidateCache()
	respPkg.WriteJSON(w, http.StatusOK, map[string]string{"message": "reset"})
}

func (h *Handler) startCheckCredentialHealth(w http.ResponseWriter, r *http.Request, providerID, credID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	model := strings.TrimSpace(r.URL.Query().Get("model"))

	taskID, err := insertBackgroundTask(ctx, h.db, "health_check", &providerID, &credID, map[string]any{"provider_id": providerID, "credential_id": credID, "model": model})
	if err != nil {
		writeInternalWriteErr(w, "failed to create task", err)
		return
	}

	go h.runHealthCheck(providerID, credID, model, taskID)

	respPkg.WriteJSON(w, http.StatusAccepted, map[string]any{"task_id": taskID, "status": "running"})
}

func (h *Handler) runHealthCheck(providerID, credID int, model string, taskID int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	result, err := h.doHealthCheck(ctx, providerID, credID, model)
	if err != nil {
		slog.Error("health check failed", "provider_id", providerID, "credential_id", credID, "error", err)
		failBackgroundTask(ctx, h.db, taskID, "health check failed: "+err.Error())
		return
	}
	completeBackgroundTask(ctx, h.db, taskID, result)
}

func (h *Handler) doHealthCheck(ctx context.Context, providerID, credID int, model string) (map[string]any, error) {
	cred, err := h.loadCredentialRowLite(ctx, providerID, credID)
	if err != nil {
		return nil, fmt.Errorf("query credential: %w", err)
	}

	apiKey, decErr := h.decryptCredStrForProviderKind(string(cred.secretCipher), cred.providerKind)
	probeOk := false
	modelsOk := false
	var healthStatus, healthError string
	var healthLatencyMs int
	var modelsCount int
	var routingModelsUpserted int
	var sampleModels []string
	var apiModelsErr *string
	var effectiveSource string
	var modelsStatus int
	var probeError string
	var probeHTTPStatus int
	var probeLatencyMs int
	// 2026-09-02: typed model-error kind + redacted preview so the admin UI
	// can render a tailored hint instead of leaking the raw "<html>…"
	// payload into the credential detail drawer (see CredsTab.vue
	// health_error_kind branch).
	var modelsErrorKind string
	var modelsErrorPreview string

	if decErr != nil {
		// health_status is constrained to unknown/healthy/warning/unreachable;
		// keep decryption failures in the reachable operator-facing bucket.
		healthStatus = "unreachable"
		healthError = "credential decrypt failed"

		msg := healthError
		apiModelsErr = &msg
	} else {
		start := time.Now()
		models, source, _, fetchErr := h.resolveModelsForCredential(ctx, cred, apiKey, true)
		healthLatencyMs = int(time.Since(start).Milliseconds())
		effectiveSource = source

		if fetchErr != nil {
			healthStatus = "unreachable"
			// 2026-09-02: previously we piped the raw modelresponse.Error
			// string straight into health_error. When an upstream
			// (e.g. sunyun-china2) returns an HTML error page on
			// /v1/models, the string was "parse models response failed:
			// invalid character '<' looking for beginning of value
			// (context: body_bytes=1726)" — completely opaque to the
			// operator and made the drawer look broken. Now we surface a
			// short tag + a clean preview so the UI can render a
			// tailored hint. The original error remains available via
			// slog below for debugging.
			var mrErr *modelresponse.Error
			switch {
			case errors.As(fetchErr, &mrErr) && mrErr.Kind == modelresponse.ErrorKindNonJSONBody:
				healthError = "upstream_non_json"
				preview := modelresponse.Preview(mrErr)
				msg := "上游 /v1/models 返回了非 JSON 响应（疑似 HTML 错误页）"
				if preview != "" {
					msg = msg + "; preview=" + preview
				}
				apiModelsErr = &msg
				modelsErrorKind = modelresponse.ErrorKindNonJSONBody
				modelsErrorPreview = preview
				slog.Warn("credential health: upstream returned non-JSON on /v1/models",
					"credential_id", credID,
					"provider_id", providerID,
					"body_bytes", len(mrErr.Body),
					"preview", preview,
					"underlying", mrErr.Err,
				)
			default:
				if mrErr != nil {
					modelsErrorKind = mrErr.Kind
					modelsErrorPreview = modelresponse.Preview(mrErr)
					healthError = fmt.Sprintf("models endpoint returned %s", mrErr.Kind)
					if modelsErrorPreview != "" {
						healthError += ": " + modelsErrorPreview
					}
				} else {
					var httpErr *modelresponse.HTTPBodyError
					if errors.As(fetchErr, &httpErr) {
						healthError = httpErr.Error()
						modelsErrorKind = "http_error"
						modelsErrorPreview = httpErr.Preview()
					} else {
						healthError = fetchErr.Error()
					}
				}
				msg := healthError
				apiModelsErr = &msg
			}
			modelsStatus = -1
		} else if len(models) == 0 {
			healthStatus = "unreachable"
			healthError = fmt.Sprintf("no models returned (source=%s)", source)
			msg := healthError
			apiModelsErr = &msg
			modelsStatus = -1
		} else {
			healthStatus = "healthy"
			modelsOk = source == "api" || source == "api+manifest"
			modelsCount = len(models)
			limit := 3
			if len(models) < limit {
				limit = len(models)
			}
			sampleModels = models[:limit]
			if source != "api" && source != "api+manifest" {
				healthError = fmt.Sprintf("used %s fallback (%d models)", source, len(models))
			}
			modelsStatus = 1
			if probeModelsEligibleForRouting(source, models) {
				upserted, failed := h.enrollCredentialModels(ctx, cred.id, models)
				routingModelsUpserted = upserted
				if upserted > 0 {
					provider.InvalidateAllCandidateCache()
				}
				if failed > 0 {
					slog.Warn("health check: some discovered models were not enrolled for routing",
						"credential_id", cred.id,
						"upserted", upserted,
						"failed", failed)
				}
			}
		}

		if model != "" {
			start = time.Now()
			// 2026-09-23 vapeur incident: phase-2 used to probe
			// /chat/completions unconditionally, which misreports healthy
			// credentials on responses-only relays. Pick the probe endpoint
			// (and body shape) from the provider's egress protocol. R60
			// S3-F4/F5: the protocol is normalized before the branch
			// (providers.protocol has no CHECK; legacy "openai-response" /
			// "anthropic" rows picked the wrong probe) and anthropic-messages
			// credentials get their own x-api-key /v1/messages probe instead
			// of the Bearer-only chat probe that always 401'd into warning.
			probeURL, probeFn := credentialProbeDispatch(cred.protocol, cred.baseURL)
			chatResult, chatErr := probeFn(ctx, probeURL, apiKey, model)
			probeLatencyMs = int(time.Since(start).Milliseconds())
			if chatErr != nil {
				probeError = chatErr.Error()
			} else {
				probeHTTPStatus = chatResult.statusCode
				probeOk = chatResult.statusCode == http.StatusOK
				if probeOk {
					healthStatus = "healthy"
					if !modelsOk {
						healthError = "chat succeeded; models endpoint format was not recognized"
					}
				} else {
					healthStatus = "warning"
					probeError = fmt.Sprintf("chat endpoint returned %d: %s", chatResult.statusCode, chatResult.errorMessage)
				}

			}
		}
	}

	if sampleModels == nil {
		sampleModels = []string{}
	}

	//nolint:errcheck // best-effort exec, non-critical
	h.db.Exec(ctx, `
		UPDATE credentials SET health_status = $1, health_checked_at = now(), health_error = $2,
		    health_latency_ms = $3, health_source = 'probe', api_models_ok = $4,
		    api_models_last_checked_at = now(), api_models_error = $5
		WHERE id = $6
	`, healthStatus, healthError, healthLatencyMs, modelsOk, apiModelsErr, credID)

	return map[string]any{
		"credential_id":            credID,
		"health_status":            healthStatus,
		"probe_ok":                 probeOk,
		"models_ok":                modelsOk,
		"models_count":             modelsCount,
		"health_latency_ms":        healthLatencyMs,
		"health_error":             healthError,
		"models_failure_reason":    apiModelsErr,
		"models_error":             apiModelsErr,
		"models_status":            modelsStatus,
		"probe_http_status":        probeHTTPStatus,
		"probe_latency_ms":         probeLatencyMs,
		"probe_error":              probeError,
		"health_probe_model":       model,
		"sample_models":            sampleModels,
		"effective_source":         effectiveSource,
		"routing_models_upserted":  routingModelsUpserted,
		"discovery_strategy":       cred.discoveryStrategy,
		"models_endpoint_template": cred.modelsEndpointTpl,
		// 2026-09-02: see modelsErrorKind / modelsErrorPreview above.
		"models_error_kind":    modelsErrorKind,
		"models_error_preview": modelsErrorPreview,
	}, nil
}

func (h *Handler) checkCredentialHealth(w http.ResponseWriter, r *http.Request, providerID, credID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	result, err := h.doHealthCheck(ctx, providerID, credID, strings.TrimSpace(r.URL.Query().Get("model")))
	if err != nil {
		// R65 错误通道重构（R35-N1 登记遗留）：旧形态「一切 err 都 404
		// credential not found」把 DB 故障/连接超时伪装成"凭据不存在"，
		// 把运维引向错误方向。三门分类：ErrNoRows→404 原文案（真不存在）；
		// 42P01→503 analytics_view_missing（缺表是可修复环境态）；其余→500
		// 且不外泄 err 细节。注：解密失败/探测失败不走本通道——doHealthCheck
		// 以带内 health_status/result 表达（ unreachable + health_error）。
		writeLookupErr(w, "credential not found", err)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, result)
}

func (h *Handler) batchRecoverCredentials(w http.ResponseWriter, r *http.Request, providerID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	credTag, err := h.db.Exec(ctx, `
		UPDATE credentials
		SET availability_state = 'ready', availability_recover_at = NULL,
		    state_reason_code = NULL, state_reason_detail = NULL, state_updated_at = now()
		WHERE provider_id = $1
		  AND availability_state IN ('cooling','unreachable')
		  AND lifecycle_status = 'active'
		  -- 2026-08-31: 'deleted' 终态凭据不参与批量恢复
		  AND status = 'active'
	`, providerID)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "credential recovery failed", nil)
		return
	}
	recoveredCreds := int(credTag.RowsAffected())
	provider.InvalidateAllCandidateCache()

	offerTag, err := h.db.Exec(ctx, `
		UPDATE model_offers
		SET available = true, unavailable_reason = NULL, unavailable_at = NULL
		WHERE credential_id IN (
		    SELECT id FROM credentials
		    WHERE provider_id = $1 AND availability_state = 'ready'
		      AND lifecycle_status = 'active'
		      -- 2026-08-31: 已删凭据的 offer 不得被批量恢复复活
		      AND status = 'active'
		) AND unavailable_reason LIKE 'auto_%%'
	`, providerID)
	recoveredOffers := 0
	if err == nil {
		recoveredOffers = int(offerTag.RowsAffected())
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"recovered_credentials": recoveredCreds,
		"recovered_offers":      recoveredOffers,
	})
}

func (h *Handler) getCredentialUsage(w http.ResponseWriter, r *http.Request, credID int) {
	days := queryInt(r, "days", 7)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var label, status, providerName string
	err := h.db.QueryRow(ctx, `
		SELECT c.label, COALESCE(c.status,''), COALESCE(p.display_name,'')
		FROM credentials c JOIN providers p ON p.id = c.provider_id
		WHERE c.id = $1 AND c.tenant_id = 'default'
	`, credID).Scan(&label, &status, &providerName)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found", nil)
		return
	}

	var reqCount int
	var promptTok, compTok int
	var cost, avgLatency, successRate float64
	//nolint:errcheck // scan error non-critical
	// 2026-07 partition-aware: 当 days <= 7 时查询 *_hot（heap 热数据，性能最优），
	// 当 days > 7 时跨月查询父表（聚合所有分区）。符合
	// docs/partition/partition-standards.md 查询规范。
	usageTable := "usage_ledger"
	if days <= 7 {
		usageTable = "usage_ledger_hot"
	}
	h.db.QueryRow(ctx, `
		SELECT COUNT(*), COALESCE(SUM(prompt_tokens),0), COALESCE(SUM(completion_tokens),0),
		       COALESCE(SUM(cost_usd),0)::float8, COALESCE(AVG(latency_ms),0)::float8,
		       COALESCE(SUM(CASE WHEN success THEN 1 ELSE 0 END)::FLOAT / NULLIF(COUNT(*),0), 1.0)
		FROM `+usageTable+` WHERE credential_id = $1 AND tenant_id = 'default' AND ts >= now() - ($2 * INTERVAL '1 day')
	`, credID, days).Scan(&reqCount, &promptTok, &compTok, &cost, &avgLatency, &successRate)

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"credential_id":     credID,
		"label":             label,
		"status":            status,
		"provider_name":     providerName,
		"days":              days,
		"request_count":     reqCount,
		"prompt_tokens":     promptTok,
		"completion_tokens": compTok,
		"cost_usd":          cost,
		"avg_latency_ms":    avgLatency,
		"success_rate":      successRate,
	})
}
