package admin

// provider_refresh.go — extracted from providers.go (2026-06-22 audit §3
// single-file-bloat remediation, seventh cut, refresh slice). Owns the
// background-refresh machinery: per-provider run state, the picker that
// picks a probe model, the "force refresh from vendor API" trigger, and
// the reload-on-config-change list hook.
//
// Endpoints (provider_refresh.go):
//   POST /api/providers/{id}/refresh-models       startRefreshProviderModels
//   GET  /api/admin/providers/{id}/refresh-state  (handled inline in listProviders)
//
// Helpers:
//   bgPickProbeModel — wraps the shared pickProbeModel adapter for the bg
//     worker path. Thin shim that exists so providers.go can pass through
//     without importing the bg package directly.
//   providerRefreshState / getProviderRefreshState / recordProviderRefresh /
//     getProviderRefresh — per-provider last-run state, protected by h.refreshMu.
//   startRefreshProviderModels — POST /refresh-models trigger.
//
// Self-contained: stdlib only + same-package helpers (writeJSON / writeError /
// h.db / h.bgTasks / h.refreshMu / h.refreshState / providersRefreshSingleton /
// providerRefreshRun). The bg package is reached via h.bgTasks, not via a
// direct import, to avoid an import cycle.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/internal/modelresponse"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

func bgPickProbeModel(ctx context.Context, db *pgxpool.Pool, credID int) (pickProbeResult, error) {
	return pickProbeModelForCredentialAdapter(ctx, db, credID)
}

func summarizeProviderRefreshError(err error) string {
	if err == nil {
		return ""
	}
	var httpErr *modelresponse.HTTPBodyError
	if errors.As(err, &httpErr) {
		switch {
		case httpErr.StatusCode == http.StatusUnauthorized || httpErr.StatusCode == http.StatusForbidden:
			return fmt.Sprintf("models endpoint returned HTTP %d (authentication failed)", httpErr.StatusCode)
		case httpErr.StatusCode == http.StatusTooManyRequests:
			return "models endpoint returned HTTP 429 (rate limited or quota exhausted)"
		case httpErr.StatusCode >= 500:
			return fmt.Sprintf("models endpoint returned HTTP %d (upstream unavailable)", httpErr.StatusCode)
		default:
			return fmt.Sprintf("models endpoint returned HTTP %d", httpErr.StatusCode)
		}
	}
	var modelErr *modelresponse.Error
	if errors.As(err, &modelErr) {
		switch modelErr.Kind {
		case modelresponse.ErrorKindNonJSONBody:
			return "models response was not JSON"
		case modelresponse.ErrorKindInvalidModelsFmt:
			return "models response JSON format was invalid"
		case modelresponse.ErrorKindUnrecognizedShape:
			return "models response shape was unrecognized"
		default:
			return "models response could not be parsed"
		}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "models request timed out or was canceled"
	}
	if errors.Is(err, io.EOF) {
		return "models response was empty"
	}
	// Keep only a small, stable category derived from the error class. Never
	// expose arbitrary vendor text, which may contain credentials or secrets.
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lower, "timeout"):
		return "models request timed out"
	case strings.Contains(lower, "rate limit"), strings.Contains(lower, "too many requests"):
		return "models request was rate limited"
	case strings.Contains(lower, "unauthorized"), strings.Contains(lower, "forbidden"), strings.Contains(lower, "api key"):
		return "models request authentication failed"
	default:
		return "models request failed"
	}
}

// ── Per-provider model list refresh (force fetch from vendor API) ───────
//
// POST /api/providers/{id}/refresh-models
//
//	202 Accepted    : { "accepted": true, "reason": "started", "run": {...} }
//	404             : provider not found
//	503             : discovery service not available
//
// GET /api/providers/{id}/refresh-models
//
//	200             : { "running": {...} | null, "latest": {...} | null }
//
// The endpoint differs from the global /api/models/discover in two ways:
//  1. scope is restricted to a single provider (and its credentials)
//  2. it tracks per-provider status so the UI can show a live progress
//     message ("正在从供应商读取数据…") and re-fetch offers on success.
type providerRefreshStatus string

const (
	providerRefreshIdle    providerRefreshStatus = "idle"
	providerRefreshRunning providerRefreshStatus = "running"
	providerRefreshSucceed providerRefreshStatus = "succeeded"
	providerRefreshFailed  providerRefreshStatus = "failed"
)

type providerRefreshRun struct {
	RunID              string                `json:"run_id"`
	ProviderID         int                   `json:"provider_id"`
	Status             providerRefreshStatus `json:"status"`
	StartedAt          time.Time             `json:"started_at"`
	FinishedAt         *time.Time            `json:"finished_at,omitempty"`
	HeartbeatAt        *time.Time            `json:"heartbeat_at,omitempty"`
	CredentialsScanned int                   `json:"credentials_scanned"`
	ModelsUpserted     int                   `json:"models_upserted"`
	CredentialsFailed  int                   `json:"credentials_failed"`
	Errors             []string              `json:"errors,omitempty"`
	Message            string                `json:"message,omitempty"`
}

type providerRefreshState struct {
	mu     sync.Mutex
	latest map[int]*providerRefreshRun
}

// getProviderRefreshState lazily initialises the in-memory state tracker
// the first time a refresh endpoint touches it.
func (h *Handler) getProviderRefreshState() *providerRefreshState {
	h.refreshMu.Lock()
	defer h.refreshMu.Unlock()
	if h.refreshState == nil {
		h.refreshState = &providerRefreshState{latest: make(map[int]*providerRefreshRun)}
	}
	return h.refreshState
}

func (h *Handler) recordProviderRefresh(providerID int, run *providerRefreshRun) {
	st := h.getProviderRefreshState()
	st.mu.Lock()
	defer st.mu.Unlock()
	st.latest[providerID] = cloneProviderRefreshRun(run)
}

func cloneProviderRefreshRun(run *providerRefreshRun) *providerRefreshRun {
	if run == nil {
		return nil
	}
	copy := *run
	if run.FinishedAt != nil {
		finishedAt := *run.FinishedAt
		copy.FinishedAt = &finishedAt
	}
	if run.HeartbeatAt != nil {
		heartbeatAt := *run.HeartbeatAt
		copy.HeartbeatAt = &heartbeatAt
	}
	if run.Errors != nil {
		copy.Errors = append([]string(nil), run.Errors...)
	}
	return &copy
}

func (h *Handler) getProviderRefresh(providerID int) *providerRefreshRun {
	st := h.getProviderRefreshState()
	st.mu.Lock()
	defer st.mu.Unlock()
	return cloneProviderRefreshRun(st.latest[providerID])
}

func (h *Handler) startRefreshProviderModels(w http.ResponseWriter, r *http.Request, providerID int) {
	if h.db == nil {
		respPkg.WriteJSONError(w, http.StatusServiceUnavailable, "database not configured", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	var (
		providerCode    string
		providerName    string
		providerEnabled bool
	)
	err := h.db.QueryRow(ctx, `
		SELECT COALESCE(code,''), COALESCE(display_name,''), enabled
		FROM providers WHERE id = $1 AND tenant_id = 'default' AND deleted_at IS NULL
	`, providerID).Scan(&providerCode, &providerName, &providerEnabled)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "provider not found", nil)
		return
	}
	if !providerEnabled {
		respPkg.WriteJSONError(w, http.StatusConflict, "provider is disabled", nil)
		return
	}

	runID := fmt.Sprintf("provider-refresh-%d-%d", providerID, time.Now().UnixNano())
	now := time.Now()
	run := &providerRefreshRun{
		RunID:       runID,
		ProviderID:  providerID,
		Status:      providerRefreshRunning,
		StartedAt:   now,
		HeartbeatAt: &now,
		Message:     "从供应商接口读取模型列表",
	}
	h.recordProviderRefresh(providerID, run)

	slog.Info("provider refresh started",
		"run_id", runID,
		"provider_id", providerID,
		"provider_code", providerCode,
		"provider_name", providerName,
	)

	// Run in background so the POST returns 202 immediately.  We use a
	// detached context so a client disconnect does not abort the
	// upstream calls mid-flight.
	go func() {
		bgCtx, bgCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer bgCancel()

		// R67-A 修正：`creds, _ :=` 丢弃错误会让「凭据一行都没读到」变成
		// 「刷新成功但什么都没刷」。fetchActiveCredentialsForProvider 在迭代
		// 中断/扫描失败时返回 (nil, err)，于是下面的 for 循环不执行、
		// totalFailed 保持 0，而 `totalFailed > 0 && totalUpserted == 0`
		// 这条失败判据不成立 —— 运行被记成 providerRefreshSucceed，文案是
		// 「新增/更新 0 个模型（凭据 0 个，失败 0 个）」。运维看到的是一次
		// 绿色刷新，既没有错误可追，也没有任何迹象表明它其实没做功。
		//
		// 失败必须被记账，而不是被吞掉。凭据的终态判定沿用
		// fetchActiveCredentialsForProvider 自己的错误通道。
		creds, credErr := h.fetchActiveCredentialsForProvider(bgCtx, providerID)
		if credErr != nil {
			finished := time.Now()
			h.recordProviderRefresh(providerID, &providerRefreshRun{
				RunID:      runID,
				ProviderID: providerID,
				StartedAt:  finished,
				FinishedAt: &finished,
				Status:     providerRefreshFailed,
				Message:    "刷新失败：读取凭据列表出错：" + credErr.Error(),
				Errors:     []string{credErr.Error()},
			})
			slog.Error("provider refresh failed to load credentials",
				"run_id", runID, "provider_id", providerID, "error", credErr)
			return
		}

		var (
			totalUpserted int
			totalFailed   int
			errs          []string
		)
		for _, cred := range creds {
			heartbeat := time.Now()
			run.HeartbeatAt = &heartbeat
			h.recordProviderRefresh(providerID, run)

			upserted, failed, err := h.discoverAndUpsertForCredential(bgCtx, cred)
			if err != nil {
				totalFailed++
				errs = append(errs, fmt.Sprintf("credential #%d %s: %s", cred.id, cred.label, summarizeProviderRefreshError(err)))

				slog.Warn("provider refresh: credential failed",
					"run_id", runID,
					"provider_id", providerID,
					"credential_id", cred.id,
					"error", err,
				)
				continue
			}
			totalUpserted += upserted
			totalFailed += failed
		}

		finishedAt := time.Now()
		run.FinishedAt = &finishedAt
		run.CredentialsScanned = len(creds)
		run.ModelsUpserted = totalUpserted
		run.CredentialsFailed = totalFailed
		run.Errors = errs
		if totalFailed > 0 && totalUpserted == 0 {
			run.Status = providerRefreshFailed
			run.Message = "刷新失败：所有凭据都返回错误"
		} else {
			run.Status = providerRefreshSucceed
			run.Message = fmt.Sprintf("新增/更新 %d 个模型（凭据 %d 个，失败 %d 个）",
				totalUpserted, len(creds), totalFailed)
		}
		h.recordProviderRefresh(providerID, run)

		// 2026-06-19 audit: provider refresh re-writes the rows
		// /api/routing/available-models aggregates.  Invalidate the
		// process-wide cache so the next admin page render sees the
		// new model list.
		InvalidateAvailableModelsCache()

		slog.Info("provider refresh finished",
			"run_id", runID,
			"provider_id", providerID,
			"credentials", len(creds),
			"upserted", totalUpserted,
			"failed", totalFailed,
		)
	}()

	respPkg.WriteJSON(w, http.StatusAccepted, map[string]any{
		"accepted": true,
		"reason":   "started",
		"run":      cloneProviderRefreshRun(run),
	})
}

func (h *Handler) getRefreshProviderModelsStatus(w http.ResponseWriter, r *http.Request, providerID int) {
	run := h.getProviderRefresh(providerID)
	resp := map[string]any{
		"running": nil,
		"latest":  nil,
	}
	if run != nil {
		if run.Status == providerRefreshRunning {
			resp["running"] = run
		} else {
			resp["latest"] = run
		}
	}
	respPkg.WriteJSON(w, http.StatusOK, resp)
}

// credentialRowLite is a slim credential view used only by the per-provider
// refresh path; we keep the columns tight so the background goroutine does
// not pull fields it never reads.
type credentialRowLite struct {
	id                 int
	label              string
	providerID         int
	providerName       string
	baseURL            string
	protocol           string
	catalogCode        string
	secretCipher       []byte
	modelsEndpointTpl  *string
	discoveryStrategy  string
	modelsManifestJSON *string
	providerKind       string // 2026-09-07: providers.kind — "local" 触发上下文回填
	catalogCaps        []byte // 2026-09-07: provider_catalog.capabilities JSONB
}

func (h *Handler) fetchActiveCredentialsForProvider(ctx context.Context, providerID int) ([]credentialRowLite, error) {
	// Manual refresh eligibility filter (POST /api/providers/{id}/refresh-models):
	//
	// Excluded:
	//   - manual_disabled=TRUE (operator-disabled via PATCH /api/admin/providers/{id}/enable)
	//   - secret_ciphertext IS NULL for non-local providers (no API key);
	//     kind='local' providers are keyless by design, so NULL/empty
	//     ciphertext stays eligible (2026-12-21 glimmer local-provider fix)
	//   - tenant_id != 'default' (tenant-scoped providers not yet supported)
	//   - provider.enabled=FALSE (operator-disabled provider)
	//
	// Included:
	//   - status='active' credentials (normal case)
	//   - auto-disabled credentials (status='disabled' / lifecycle_status='disabled')
	//     that previously had working models (api_models_ok=TRUE). This allows
	//     manual refresh to recover credentials that were auto-disabled by quota
	//     probes or health checks but still have callable models. Scheduled
	//     background discovery uses stricter filters and skips these.
	//
	// Rationale (2026-08-22 0019aabfa):
	//   Provider 14 (MiniMax) reported credentials_scanned=0 on refresh even though
	//   it had 4 credentials; 3 were auto-disabled (quota_state=permanently_exhausted)
	//   but api_models_ok=true indicated they had working models. The strict
	//   status='active' filter dropped them, leaving only 1 credential which then
	//   failed, resulting in an empty model list. Manual refresh now includes
	//   auto-disabled credentials so operators can recover model lists without
	//   waiting for health checks to re-enable them.
	//
	// 2026-08-29: restored after merge d2cbaf88b regressed the filter by choosing
	//   upstream over local changes, dropping manual_disabled exclusion and
	//   api_models_ok relaxation.
	rows, err := h.db.Query(ctx, `
		SELECT
			c.id, COALESCE(c.label,''), p.id, p.display_name,
			COALESCE(p.base_url,''), COALESCE(p.protocol,''),
			COALESCE(p.catalog_code, ''),
			c.secret_ciphertext,
			pc.models_endpoint_template,
			COALESCE(pc.discovery_strategy, 'auto'),
			pc.models_manifest_json,
			COALESCE(p.kind, 'cloud'),
			COALESCE(pc.capabilities, '{}'::jsonb)
		FROM credentials c
		JOIN providers p ON p.id = c.provider_id
		LEFT JOIN provider_catalog pc ON pc.code = COALESCE(NULLIF(p.catalog_code, ''), p.code)
		WHERE c.provider_id = $1
		  AND c.tenant_id = 'default'
		  AND p.tenant_id = 'default'
		  AND (c.secret_ciphertext IS NOT NULL OR COALESCE(p.kind, '') = 'local')
		  AND COALESCE(c.manual_disabled, FALSE) = FALSE
		  AND p.enabled = TRUE
		  AND (
		      c.status = 'active'
		      OR COALESCE(c.api_models_ok, FALSE) = TRUE
		  )
		  AND (
		      c.lifecycle_status IS NULL
		      OR c.lifecycle_status = 'active'
		      OR (c.lifecycle_status = 'disabled' AND COALESCE(c.api_models_ok, FALSE) = TRUE)
		  )
		ORDER BY c.id
	`, providerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []credentialRowLite
	for rows.Next() {
		var c credentialRowLite
		if err := rows.Scan(&c.id, &c.label, &c.providerID, &c.providerName,
			&c.baseURL, &c.protocol, &c.catalogCode,
			&c.secretCipher, &c.modelsEndpointTpl, &c.discoveryStrategy, &c.modelsManifestJSON,
			&c.providerKind, &c.catalogCaps); err != nil {
			// 漏扫的凭据会被静默跳过刷新（模型清单/能力缓存不更新）。
			return nil, fmt.Errorf("load credential rows: scan row: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load credential rows: iterate rows: %w", err)
	}
	return out, nil
}

func (h *Handler) loadCredentialRowLite(ctx context.Context, providerID, credID int) (credentialRowLite, error) {
	var c credentialRowLite
	err := h.db.QueryRow(ctx, `
		SELECT
			c.id, COALESCE(c.label,''), p.id, p.display_name,
			COALESCE(p.base_url,''), COALESCE(p.protocol,''),
			COALESCE(p.catalog_code, ''),
			c.secret_ciphertext,
			pc.models_endpoint_template,
			COALESCE(pc.discovery_strategy, 'auto'),
			pc.models_manifest_json,
			COALESCE(p.kind, 'cloud'),
			COALESCE(pc.capabilities, '{}'::jsonb)
		FROM credentials c
		JOIN providers p ON p.id = c.provider_id
		LEFT JOIN provider_catalog pc ON pc.code = COALESCE(NULLIF(p.catalog_code, ''), p.code)
		WHERE c.id = $1 AND c.provider_id = $2 AND c.status <> 'deleted' AND p.deleted_at IS NULL
	`, credID, providerID).Scan(&c.id, &c.label, &c.providerID, &c.providerName,
		&c.baseURL, &c.protocol, &c.catalogCode,
		&c.secretCipher, &c.modelsEndpointTpl, &c.discoveryStrategy, &c.modelsManifestJSON,
		&c.providerKind, &c.catalogCaps)
	return c, err
}

// loadCredentialRowLiteAny loads a credential by id alone (no provider
// scoping); used only by diagnostic probes that already know the cred id.
