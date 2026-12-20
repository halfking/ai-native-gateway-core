package admin

// provider_diagnose.go — extracted from providers.go (2026-06-21 audit §3
// single-file-bloat remediation, second cut after provider_probe.go).
// The diagnose cluster runs a 30s deep-health check on a single provider:
// SELECT credentials, decrypt each secret, probe /v1/models and /v1/chat
// in parallel, classify errors, compute health scores, and surface the
// whole snapshot to the admin UI in one round-trip.
//
// Self-contained: it only needs stdlib + the helpers already split into
// provider_probe.go (doProbeRequest / doChatProbe) and the original
// providers.go (modelsURLCandidatesForBase / writeError / h.db / h.decryptCredStr).
//
// Pulled out of a 4395-line monolith so the diagnose logic has its own home
// for the inevitable "ModelsTab.vue 6/21 single-day 6 commits" follow-ups
// — diagnose was one of the areas touched most often in Round 48 audit.

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"time"

	dbpkg "github.com/kaixuan/llm-gateway-go/db"
	"github.com/kaixuan/llm-gateway-go/internal/probeutil"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/internal/upstreamurl"
)

func (h *Handler) diagnoseProvider(w http.ResponseWriter, r *http.Request, providerID int) { //nolint:unused
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	var providerCode, baseURL, protocol string
	var enabled bool
	err := h.db.QueryRow(ctx, `
		SELECT COALESCE(code,''), COALESCE(base_url,''), COALESCE(protocol,''), enabled
		FROM providers WHERE id = $1 AND tenant_id = 'default' AND deleted_at IS NULL
	`, providerID).Scan(&providerCode, &baseURL, &protocol, &enabled)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "provider not found", nil)
		return
	}

	type modelsProbe struct {
		StatusCode int    `json:"status_code"`
		LatencyMs  int    `json:"latency_ms"`
		Error      string `json:"error,omitempty"`
		// 2026-09-02: error kind / preview surface so the UI can render a
		// tailored message instead of leaking raw "<html>…" into the admin
		// health panel when the upstream returns a non-JSON body on
		// /v1/models (e.g. a reverse-proxy / gateway error page).
		ErrorKind    string   `json:"error_kind,omitempty"`
		ErrorPreview string   `json:"error_preview,omitempty"`
		ModelsCount  int      `json:"models_count"`
		SampleModels []string `json:"sample_models"`
	}

	type chatProbe struct {
		StatusCode      int    `json:"status_code"`
		LatencyMs       int    `json:"latency_ms"`
		Error           string `json:"error,omitempty"`
		ErrorCode       string `json:"error_code,omitempty"`
		ModelInResponse string `json:"model_in_response,omitempty"`
	}

	type credDiag struct {
		CredentialID        int         `json:"credential_id"`
		Label               string      `json:"label"`
		Status              string      `json:"status"`
		CircuitState        string      `json:"circuit_state"`
		AvailabilityState   string      `json:"availability_state"`
		HealthStatus        string      `json:"health_status"`
		ConsecutiveFailures int         `json:"consecutive_failures"`
		ModelsProbe         modelsProbe `json:"models_probe"`
		ChatProbe           chatProbe   `json:"chat_probe"`
	}

	rows, err := h.db.Query(ctx, `
		SELECT c.id, COALESCE(c.label,''), COALESCE(c.status,'active'),
		       COALESCE(c.circuit_state,'closed'), COALESCE(c.availability_state,'ready'),
		       COALESCE(c.health_status,'unknown'), COALESCE(c.consecutive_failures,0),
		       c.secret_ciphertext, COALESCE(p.kind, '')
		FROM credentials c
		JOIN providers p ON p.id = c.provider_id
		WHERE c.provider_id = $1 AND c.status = 'active'
		ORDER BY c.id
	`, providerID)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()

	var credDiags []credDiag
	var totalLatencyMs int
	latencyCount := 0

	for rows.Next() {
		var cd credDiag
		// secret_ciphertext is a bytea column; scanning into a string fails
		// in pgx and the error is swallowed by the `continue` below, which
		// makes diagnose silently report 0 credentials for a provider whose
		// only credential has a non-null secret. Scan into []byte (the same
		// shape streaming.go uses) and convert to string for decryption.
		var ciphertext []byte
		var providerKind string
		if err := rows.Scan(&cd.CredentialID, &cd.Label, &cd.Status,
			&cd.CircuitState, &cd.AvailabilityState, &cd.HealthStatus,
			&cd.ConsecutiveFailures, &ciphertext, &providerKind); err != nil {
			warnRowSkip("providers.diagnose.credentials", err)
			continue
		}

		apiKey, decErr := h.decryptCredStrForProviderKind(string(ciphertext), providerKind)
		if decErr != nil {
			cd.ModelsProbe = modelsProbe{Error: "decrypt failed"}
			cd.ChatProbe = chatProbe{Error: "decrypt failed"}
			credDiags = append(credDiags, cd)
			continue
		}

		modelsURLs := modelsURLCandidatesForBase(baseURL)

		start := time.Now()
		modelsResp, modelsErr := doProbeRequest(ctx, modelsURLs, apiKey)
		modelsLatency := int(time.Since(start).Milliseconds())
		totalLatencyMs += modelsLatency
		latencyCount++

		if modelsErr != nil {
			cd.ModelsProbe = modelsProbe{
				LatencyMs: modelsLatency,
				Error:     modelsErr.Error(),
			}
		} else {
			mp := modelsProbe{
				StatusCode:   modelsResp.statusCode,
				LatencyMs:    modelsLatency,
				ModelsCount:  modelsResp.modelCount,
				SampleModels: modelsResp.sampleModels,
			}
			if modelsResp.modelsErrKind != "" {
				mp.ErrorKind = modelsResp.modelsErrKind
				mp.ErrorPreview = modelsResp.modelsErrText
			}
			cd.ModelsProbe = mp
		}

		var testModel string
		err := h.db.QueryRow(ctx, `
			SELECT COALESCE(NULLIF(mo.outbound_model_name, ''), mo.raw_model_name) AS probe_model
			FROM model_offers mo
			JOIN credentials c ON c.id = mo.credential_id
			WHERE c.provider_id = $1 AND mo.available = TRUE
			ORDER BY mo.id
			LIMIT 1
		`, providerID).Scan(&testModel)
		if err != nil {
			testModel = "gpt-4o-mini"
		}

		chatURL := upstreamurl.ChatCompletionsURL(baseURL)
		start = time.Now()
		chatResp, chatErr := doChatProbe(ctx, chatURL, apiKey, testModel)
		chatLatency := int(time.Since(start).Milliseconds())
		totalLatencyMs += chatLatency
		latencyCount++

		if chatErr != nil {
			cd.ChatProbe = chatProbe{
				LatencyMs: chatLatency,
				Error:     chatErr.Error(),
			}
		} else {
			cp := chatProbe{
				StatusCode:      chatResp.statusCode,
				LatencyMs:       chatLatency,
				ModelInResponse: chatResp.modelInResponse,
				ErrorCode:       chatResp.errorCode,
			}
			if chatResp.errorCode == probeutil.EndpointIDRequiredErrCode {
				cp.Error = "此模型（如火山方舟 minimax-m3 / glm-5.1）需要 endpoint ID（outbound_model_name），请在 Models 标签页设置"
			}
			cd.ChatProbe = cp
		}

		credDiags = append(credDiags, cd)
	}

	healthy := 0
	degraded := 0
	unreachable := 0
	cooling := 0
	disabled := 0
	for _, cd := range credDiags {
		switch {
		case cd.HealthStatus == "healthy":
			healthy++
		case cd.AvailabilityState == "unreachable":
			unreachable++
		case cd.CircuitState == "open":
			cooling++
		case cd.HealthStatus == "warning" || cd.HealthStatus == "degraded":
			degraded++
		default:
			if cd.Status != "active" {
				disabled++
			}
		}
	}
	// 诊断报告是完整性产物：凭据少诊断几个会被读成"这些就是全部凭据"。
	if writeAggRowsErr(w, r.Context(), "providers.diagnose.credentials", rows.Err()) {
		return
	}

	var availableCount, totalOffers int
	//nolint:errcheck // scan error non-critical
	h.db.QueryRow(ctx, `
		SELECT COUNT(*) FILTER (WHERE mo.available = TRUE), COUNT(*)
		FROM model_offers mo
		JOIN credentials c ON c.id = mo.credential_id
		WHERE c.provider_id = $1
	`, providerID).Scan(&availableCount, &totalOffers)

	coveragePct := 0.0
	if totalOffers > 0 {
		coveragePct = float64(availableCount) / float64(totalOffers) * 100
	}

	avgLatency := 0.0
	if latencyCount > 0 {
		avgLatency = float64(totalLatencyMs) / float64(latencyCount)
	}

	type errorClassification struct {
		AuthErrors          int `json:"auth_errors"`
		RateLimitErrors     int `json:"rate_limit_errors"`
		TimeoutErrors       int `json:"timeout_errors"`
		ModelNotFoundErrors int `json:"model_not_found_errors"`
		OtherErrors         int `json:"other_errors"`
	}

	var ec errorClassification
	// 24 小时窗口查询走会话族原生源（hot ∪ 父表两腿 + 734 details 层）。
	//
	// 2026-10-20（迁移 890）：v1 族整体退役 ⇒ 原来的 _request_logs_hot 腿
	// 删除。provider_id 在会话族里只存在于 details 层（session_turns 没有
	// 这一列），所以必须走带 details LEFT JOIN 的族源；
	// db.SessionFamilyTurnsSourceSQL() 正好投影 provider_id 与 error_kind。
	// 窗口仍覆盖 hot ∪ 母表两腿：promote 会把 8h 前的行搬进月分区，
	// 只读热表会漏掉已 promote 的那一段。
	ecRows, err := h.db.Query(ctx, `
		SELECT COALESCE(error_kind,'other'), COUNT(*)
		FROM `+dbpkg.SessionFamilyTurnsSourceSQL()+` rl
		WHERE rl.provider_id = $1 AND rl.ts >= now() - interval '24 hours'
		GROUP BY rl.error_kind
	`, providerID)
	if err == nil {
		for ecRows.Next() {
			var kind string
			var cnt int
			if err := ecRows.Scan(&kind, &cnt); err != nil {
				warnRowSkip("providers.diagnose.errorClassification", err)
				continue
			}
			// 2026-09-01 (P0-3 24h-audit round2): shared exact-match
			// classification; see classifyDiagnoseErrorKind for the
			// rationale (substring matching here was dead code + over-match).
			auth, rateLimit, timeout, modelNotFound := classifyDiagnoseErrorKind(kind)
			switch {
			case auth:
				ec.AuthErrors += cnt
			case rateLimit:
				ec.RateLimitErrors += cnt
			case timeout:
				ec.TimeoutErrors += cnt
			case modelNotFound:
				ec.ModelNotFoundErrors += cnt
			default:
				ec.OtherErrors += cnt
			}
		}
		// 24h 错误分类被截断 = 报出偏低的错误计数（读起来像"上游很健康"）。
		if writeAggRowsErr(w, r.Context(), "providers.diagnose.errorClassification", ecRows.Err()) {
			return
		}
		ecRows.Close()
	}

	type healthScore struct {
		CredentialID int     `json:"credential_id"`
		Score        float64 `json:"score"`
	}
	scores := make([]healthScore, 0, len(credDiags))
	for _, cd := range credDiags {
		score := 100.0
		if cd.CircuitState != "closed" {
			score -= 30
		}
		if cd.HealthStatus != "healthy" {
			score -= 20
		}
		if cd.ConsecutiveFailures > 0 {
			score -= 10
			score -= math.Min(20, float64(cd.ConsecutiveFailures)*5)
		}
		score = math.Max(0, math.Min(100, score))
		scores = append(scores, healthScore{CredentialID: cd.CredentialID, Score: score})
	}

	totalCreds := len(credDiags)
	result := map[string]any{
		"provider_id":   providerID,
		"provider_code": providerCode,
		"enabled":       enabled,
		"base_url":      baseURL,
		"protocol":      protocol,
		"timestamp":     time.Now().UTC().Format(time.RFC3339),
		"credentials":   credDiags,
		"summary": map[string]any{
			"total_credentials":   totalCreds,
			"healthy":             healthy,
			"degraded":            degraded,
			"unreachable":         unreachable,
			"cooling":             cooling,
			"disabled":            disabled,
			"models_coverage_pct": coveragePct,
			"avg_latency_ms":      avgLatency,
		},
		"error_classification": ec,
		"health_scores":        scores,
	}

	respPkg.WriteJSON(w, http.StatusOK, result)
}

func (h *Handler) startDiagnose(w http.ResponseWriter, r *http.Request, providerID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	taskID, err := insertBackgroundTask(ctx, h.db, "diagnose", &providerID, nil, map[string]any{"provider_id": providerID})
	if err != nil {
		writeInternalWriteErr(w, "failed to create task", err)
		return
	}

	go h.runDiagnose(providerID, taskID)

	respPkg.WriteJSON(w, http.StatusAccepted, map[string]any{"task_id": taskID, "status": "running"})
}

func (h *Handler) getDiagnoseResult(w http.ResponseWriter, r *http.Request, providerID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	result, err := getLatestDiagnoseResult(ctx, h.db, providerID)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "no completed diagnose result found", nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, result)
}

func (h *Handler) runDiagnose(providerID int, taskID int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	result := h.doDiagnose(ctx, providerID)
	if ctx.Err() != nil {
		failBackgroundTask(ctx, h.db, taskID, "timeout")
		return
	}
	completeBackgroundTask(ctx, h.db, taskID, result)
}

func (h *Handler) doDiagnose(ctx context.Context, providerID int) map[string]any {
	var providerCode, baseURL, protocol string
	var enabled bool
	//nolint:errcheck // scan error non-critical
	h.db.QueryRow(ctx, `
		SELECT COALESCE(code,''), COALESCE(base_url,''), COALESCE(protocol,''), enabled
		FROM providers WHERE id = $1 AND tenant_id = 'default' AND deleted_at IS NULL
	`, providerID).Scan(&providerCode, &baseURL, &protocol, &enabled)

	type modelsProbe struct {
		StatusCode int    `json:"status_code"`
		LatencyMs  int    `json:"latency_ms"`
		Error      string `json:"error,omitempty"`
		// 2026-09-02: see struct definition above.
		ErrorKind    string   `json:"error_kind,omitempty"`
		ErrorPreview string   `json:"error_preview,omitempty"`
		ModelsCount  int      `json:"models_count"`
		SampleModels []string `json:"sample_models"`
	}
	type chatProbe struct {
		StatusCode      int    `json:"status_code"`
		LatencyMs       int    `json:"latency_ms"`
		Error           string `json:"error,omitempty"`
		ModelInResponse string `json:"model_in_response,omitempty"`
	}
	type credDiag struct {
		CredentialID        int         `json:"credential_id"`
		Label               string      `json:"label"`
		Status              string      `json:"status"`
		CircuitState        string      `json:"circuit_state"`
		AvailabilityState   string      `json:"availability_state"`
		HealthStatus        string      `json:"health_status"`
		ConsecutiveFailures int         `json:"consecutive_failures"`
		ModelsProbe         modelsProbe `json:"models_probe"`
		ChatProbe           chatProbe   `json:"chat_probe"`
	}

	rows, err := h.db.Query(ctx, `
		SELECT c.id, COALESCE(c.label,''), COALESCE(c.status,'active'),
		       COALESCE(c.circuit_state,'closed'), COALESCE(c.availability_state,'ready'),
		       COALESCE(c.health_status,'unknown'), COALESCE(c.consecutive_failures,0),
		       c.secret_ciphertext, COALESCE(p.kind, '')
		FROM credentials c JOIN providers p ON p.id = c.provider_id WHERE c.provider_id = $1 AND p.deleted_at IS NULL AND c.status = 'active' ORDER BY c.id
	`, providerID)

	var credDiags []credDiag
	var totalLatencyMs int
	latencyCount := 0

	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var cd credDiag
			// secret_ciphertext is bytea — must scan into []byte, not string
			// (see the matching note in diagnoseProvider above).
			var ciphertext []byte
			var providerKind string
			if err := rows.Scan(&cd.CredentialID, &cd.Label, &cd.Status, &cd.CircuitState,
				&cd.AvailabilityState, &cd.HealthStatus, &cd.ConsecutiveFailures, &ciphertext, &providerKind); err != nil {
				warnRowSkip("providers.diagnoseBg.credentials", err)
				continue
			}

			apiKey, decErr := h.decryptCredStrForProviderKind(string(ciphertext), providerKind)
			if decErr != nil {
				cd.ModelsProbe = modelsProbe{Error: "decrypt failed"}
				cd.ChatProbe = chatProbe{Error: "decrypt failed"}
				credDiags = append(credDiags, cd)
				continue
			}

			modelsURLs := modelsURLCandidatesForBase(baseURL)
			start := time.Now()
			modelsResp, modelsErr := doProbeRequest(ctx, modelsURLs, apiKey)
			modelsLatency := int(time.Since(start).Milliseconds())
			totalLatencyMs += modelsLatency
			latencyCount++

			if modelsErr != nil {
				cd.ModelsProbe = modelsProbe{LatencyMs: modelsLatency, Error: modelsErr.Error()}
			} else {
				mp := modelsProbe{StatusCode: modelsResp.statusCode, LatencyMs: modelsLatency, ModelsCount: modelsResp.modelCount, SampleModels: modelsResp.sampleModels}
				if modelsResp.modelsErrKind != "" {
					mp.ErrorKind = modelsResp.modelsErrKind
					mp.ErrorPreview = modelsResp.modelsErrText
				}
				cd.ModelsProbe = mp
			}

			var testModel string
			//nolint:errcheck // scan error non-critical
			h.db.QueryRow(ctx, `SELECT mo.raw_model_name FROM model_offers mo JOIN credentials c ON c.id = mo.credential_id WHERE c.provider_id = $1 AND mo.available = TRUE LIMIT 1`, providerID).Scan(&testModel)
			if testModel == "" {
				testModel = "gpt-4o-mini"
			}

			chatURL := upstreamurl.ChatCompletionsURL(baseURL)
			start = time.Now()
			chatResp, chatErr := doChatProbe(ctx, chatURL, apiKey, testModel)
			chatLatency := int(time.Since(start).Milliseconds())
			totalLatencyMs += chatLatency
			latencyCount++

			if chatErr != nil {
				cd.ChatProbe = chatProbe{LatencyMs: chatLatency, Error: chatErr.Error()}
			} else {
				cd.ChatProbe = chatProbe{StatusCode: chatResp.statusCode, LatencyMs: chatLatency, ModelInResponse: chatResp.modelInResponse}
			}
			credDiags = append(credDiags, cd)
		}
	}

	healthy, degraded, unreachable, cooling, disabled := 0, 0, 0, 0, 0
	for _, cd := range credDiags {
		switch {
		case cd.HealthStatus == "healthy":
			healthy++
		case cd.AvailabilityState == "unreachable":
			unreachable++
		case cd.CircuitState == "open":
			cooling++
		case cd.HealthStatus == "warning" || cd.HealthStatus == "degraded":
			degraded++
		default:
			if cd.Status != "active" {
				disabled++
			}
		}
	}
	// doDiagnose 无 ResponseWriter（结果落 background_tasks 供轮询）：不能改
	// 状态码，改为 Error 级留痕——存下来的诊断快照缺凭据必须可查。
	if rerr := rows.Err(); rerr != nil {
		slog.Error("providers diagnose (background) credential iteration aborted; report incomplete",
			"provider_id", providerID, "error", rerr)
	}

	var availableCount, totalOffers int
	//nolint:errcheck // scan error non-critical
	h.db.QueryRow(ctx, `SELECT COUNT(*) FILTER (WHERE mo.available = TRUE), COUNT(*) FROM model_offers mo JOIN credentials c ON c.id = mo.credential_id WHERE c.provider_id = $1`, providerID).Scan(&availableCount, &totalOffers)
	coveragePct := 0.0
	if totalOffers > 0 {
		coveragePct = float64(availableCount) / float64(totalOffers) * 100
	}
	avgLatency := 0.0
	if latencyCount > 0 {
		avgLatency = float64(totalLatencyMs) / float64(latencyCount)
	}

	type errorClassification struct {
		AuthErrors          int `json:"auth_errors"`
		RateLimitErrors     int `json:"rate_limit_errors"`
		TimeoutErrors       int `json:"timeout_errors"`
		ModelNotFoundErrors int `json:"model_not_found_errors"`
		OtherErrors         int `json:"other_errors"`
	}
	var ec errorClassification
	// 与上面 diagnoseProvider 的 24 小时错误分类**同源**（会话族原生源，
	// 见该处注释）：2026-10-20 迁移 890 之后 v1 族整体退役，原来的
	// _request_logs_hot 腿不存在了。两处聚合必须继续读同一张表，否则
	// 同一次诊断里两个面板的数字会分叉。
	ecRows, _ := h.db.Query(ctx, `SELECT COALESCE(error_kind,'other'), COUNT(*) FROM `+dbpkg.SessionFamilyTurnsSourceSQL()+` rl WHERE rl.provider_id = $1 AND rl.ts >= now() - interval '24 hours' GROUP BY rl.error_kind`, providerID)
	if ecRows != nil {
		for ecRows.Next() {
			var kind string
			var cnt int
			if err := ecRows.Scan(&kind, &cnt); err != nil {
				warnRowSkip("providers.diagnoseBg.errorClassification", err)
				continue
			}
			// 2026-09-01 (P0-3 24h-audit round2): same shared exact-match
			// classification as diagnoseProvider above — the two aggregate
			// loops must never diverge again.
			auth, rateLimit, timeout, modelNotFound := classifyDiagnoseErrorKind(kind)
			switch {
			case auth:
				ec.AuthErrors += cnt
			case rateLimit:
				ec.RateLimitErrors += cnt
			case timeout:
				ec.TimeoutErrors += cnt
			case modelNotFound:
				ec.ModelNotFoundErrors += cnt
			default:
				ec.OtherErrors += cnt
			}
		}
		// 同 doDiagnose 凭据段：后台快照截断只能留痕。
		if rerr := ecRows.Err(); rerr != nil {
			slog.Error("providers diagnose (background) error classification truncated",
				"provider_id", providerID, "error", rerr)
		}
		ecRows.Close()
	}

	type healthScore struct {
		CredentialID int     `json:"credential_id"`
		Score        float64 `json:"score"`
	}
	scores := make([]healthScore, 0, len(credDiags))
	for _, cd := range credDiags {
		score := 100.0
		if cd.CircuitState != "closed" {
			score -= 30
		}
		if cd.HealthStatus != "healthy" {
			score -= 20
		}
		if cd.ConsecutiveFailures > 0 {
			score -= 10
			score -= math.Min(20, float64(cd.ConsecutiveFailures)*5)
		}
		score = math.Max(0, math.Min(100, score))
		scores = append(scores, healthScore{CredentialID: cd.CredentialID, Score: score})
	}

	return map[string]any{
		"provider_id": providerID, "provider_code": providerCode, "enabled": enabled,
		"base_url": baseURL, "protocol": protocol, "timestamp": time.Now().UTC().Format(time.RFC3339),
		"credentials": credDiags, "summary": map[string]any{
			"total_credentials": len(credDiags), "healthy": healthy, "degraded": degraded,
			"unreachable": unreachable, "cooling": cooling, "disabled": disabled,
			"models_coverage_pct": coveragePct, "avg_latency_ms": avgLatency,
		},
		"error_classification": ec, "health_scores": scores,
	}
}

// classifyDiagnoseErrorKind buckets one error_kind value (errorsx.ErrorKind
// string, or the SQL-side COALESCE fallback "other") into the five
// diagnose summary counters. Exact match only; unknown kinds fall to
// OtherErrors so new classifier kinds surface instead of silently joining
// a wrong bucket.
func classifyDiagnoseErrorKind(kind string) (auth, rateLimit, timeout, modelNotFound bool) {
	switch kind {
	// Auth family: credential invalid / revoked / forbidden upstream.
	case "auth", "auth_revoked":
		return true, false, false, false
	// Rate-limit family: quota windows and upstream 429-class signals.
	// fp_slot_saturated / circuit_open are gateway-side admission signals
	// logged by dispatch preflight (executor_dispatch.go) — grouping them
	// here is deliberate: they correlate with the same credentials the
	// operator is diagnosing for throttling, and they are definitively NOT
	// auth / timeout / model errors.
	case "rate_limit", "concurrent", "quota", "quota_periodic", "quota_balance",
		"quota_permanent", "fp_slot_saturated", "circuit_open":
		return false, true, false, false
	// Timeout family: both stream-level and request-level deadlines.
	case "timeout", "stream_timeout":
		return false, false, true, false
	// Model-family terminal rejections. model_deprecated stays in this
	// bucket (the requested model does not exist upstream anymore).
	case "model_not_found", "model_deprecated", "no_available_channel":
		return false, false, false, true
	default:
		return false, false, false, false
	}
}
