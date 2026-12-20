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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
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

const (
	// providerRefreshTaskType is the background_tasks.task_type used to persist
	// a provider model-list refresh run. Persisting (instead of only keeping
	// state in Handler.refreshState) makes progress visible from every replica
	// behind nginx least_conn and across blue/green restarts.
	providerRefreshTaskType = "provider_refresh"
	// providerRefreshStaleAfter must stay comfortably above the background
	// run's own 2-minute timeout so a still-live run is never declared stale.
	providerRefreshStaleAfter = 5 * time.Minute
)

func strValue(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// providerRefreshRunFromTask rebuilds the API-facing run snapshot from a
// background_tasks row. The task row is authoritative for status/times/error;
// result_json carries the rich counters written by the refresh goroutine.
func providerRefreshRunFromTask(taskID int64, providerID int, dbStatus string,
	startedAt time.Time, finishedAt *time.Time, resultJSON, errText string) *providerRefreshRun {
	var run providerRefreshRun
	if strings.TrimSpace(resultJSON) != "" {
		_ = json.Unmarshal([]byte(resultJSON), &run)
	}
	if run.RunID == "" {
		run.RunID = fmt.Sprintf("provider-refresh-%d-%d", providerID, taskID)
	}
	run.ProviderID = providerID
	if run.StartedAt.IsZero() {
		run.StartedAt = startedAt
	}
	if finishedAt != nil {
		run.FinishedAt = finishedAt
	}
	switch dbStatus {
	case "running":
		run.Status = providerRefreshRunning
	case "succeeded":
		run.Status = providerRefreshSucceed
	default:
		run.Status = providerRefreshFailed
	}
	if errText != "" {
		if run.Message == "" {
			run.Message = "刷新失败：" + errText
		}
		found := false
		for _, e := range run.Errors {
			if e == errText {
				found = true
				break
			}
		}
		if !found {
			run.Errors = append(run.Errors, errText)
		}
	}
	return &run
}

// persistProviderRefreshRun writes the latest snapshot to background_tasks.
// Non-final snapshots keep status='running'; final ones flip status/error/
// finished_at together with the final result_json.
func (h *Handler) persistProviderRefreshRun(taskID int64, run *providerRefreshRun, final bool) {
	if h.db == nil || taskID <= 0 || run == nil {
		return
	}
	payload, err := json.Marshal(cloneProviderRefreshRun(run))
	if err != nil {
		slog.Warn("provider refresh: marshal snapshot failed", "task_id", taskID, "error", err)
		return
	}
	// Use a fresh short-lived context: the background run's own context may
	// already be canceled/timed out when we write the terminal failure state.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if final {
		dbStatus := "failed"
		if run.Status == providerRefreshSucceed {
			dbStatus = "succeeded"
		}
		errMsg := ""
		if run.Status == providerRefreshFailed {
			errMsg = run.Message
			if errMsg == "" {
				errMsg = strings.Join(run.Errors, "; ")
			}
		}
		_, err = h.db.Exec(ctx, `
			UPDATE background_tasks
			SET status = $1, result_json = $2::jsonb, error = NULLIF($3, ''), finished_at = NOW()
			WHERE id = $4
		`, dbStatus, string(payload), errMsg, taskID)
	} else {
		_, err = h.db.Exec(ctx, `
			UPDATE background_tasks
			SET result_json = $1::jsonb
			WHERE id = $2 AND status = 'running'
		`, string(payload), taskID)
	}
	if err != nil {
		slog.Warn("provider refresh: persist task snapshot failed",
			"task_id", taskID, "final", final, "error", err)
	}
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

	// Deduplicate concurrent starts across replicas: take a transaction-scoped
	// advisory lock keyed by provider, fail stale rows left by a crashed
	// process, then return the existing run if one is still in flight.
	tx, err := h.db.Begin(ctx)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "start refresh failed", nil)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`,
		fmt.Sprintf("provider_refresh:%d", providerID)); err != nil {
		slog.Error("provider refresh: advisory lock failed", "provider_id", providerID, "error", err)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "start refresh failed", nil)
		return
	}
	if _, err = tx.Exec(ctx, `
		UPDATE background_tasks
		SET status = 'failed',
		    error = 'stale: provider refresh did not finish in time',
		    finished_at = NOW()
		WHERE task_type = $1 AND provider_id = $2 AND status = 'running'
		  AND started_at < NOW() - ($3::int * INTERVAL '1 second')
	`, providerRefreshTaskType, providerID, int(providerRefreshStaleAfter.Seconds())); err != nil {
		slog.Error("provider refresh: stale cleanup failed", "provider_id", providerID, "error", err)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "start refresh failed", nil)
		return
	}

	var (
		existingID       int64
		existingStatus   string
		existingStarted  time.Time
		existingFinished *time.Time
		existingResult   *string
		existingErr      *string
	)
	err = tx.QueryRow(ctx, `
		SELECT id, status, started_at, finished_at, result_json::text, error
		FROM background_tasks
		WHERE task_type = $1 AND provider_id = $2 AND status = 'running'
		ORDER BY id DESC LIMIT 1
	`, providerRefreshTaskType, providerID).Scan(
		&existingID, &existingStatus, &existingStarted, &existingFinished,
		&existingResult, &existingErr,
	)
	if err == nil {
		run := providerRefreshRunFromTask(existingID, providerID, existingStatus,
			existingStarted, existingFinished, strValue(existingResult), strValue(existingErr))
		if cErr := tx.Commit(ctx); cErr != nil {
			slog.Warn("provider refresh: commit existing-run tx failed", "provider_id", providerID, "error", cErr)
		}
		h.recordProviderRefresh(providerID, run)
		respPkg.WriteJSON(w, http.StatusAccepted, map[string]any{
			"accepted": true,
			"reason":   "already_running",
			"run":      cloneProviderRefreshRun(run),
		})
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		slog.Error("provider refresh: query running task failed", "provider_id", providerID, "error", err)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "start refresh failed", nil)
		return
	}

	reqPayload, _ := json.Marshal(map[string]any{
		"provider_id":   providerID,
		"provider_code": providerCode,
		"provider_name": providerName,
	})
	var taskID int64
	if err = tx.QueryRow(ctx, `
		INSERT INTO background_tasks (task_type, provider_id, status, request_json)
		VALUES ($1, $2, 'running', $3::jsonb)
		RETURNING id
	`, providerRefreshTaskType, providerID, string(reqPayload)).Scan(&taskID); err != nil {
		slog.Error("provider refresh: insert task failed", "provider_id", providerID, "error", err)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "start refresh failed", nil)
		return
	}

	runID := fmt.Sprintf("provider-refresh-%d-%d", providerID, taskID)
	now := time.Now()
	run := &providerRefreshRun{
		RunID:       runID,
		ProviderID:  providerID,
		Status:      providerRefreshRunning,
		StartedAt:   now,
		HeartbeatAt: &now,
		Message:     "从供应商接口读取模型列表",
	}
	runPayload, _ := json.Marshal(run)
	if _, err = tx.Exec(ctx, `UPDATE background_tasks SET result_json = $1::jsonb WHERE id = $2`,
		string(runPayload), taskID); err != nil {
		slog.Error("provider refresh: seed task snapshot failed", "task_id", taskID, "error", err)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "start refresh failed", nil)
		return
	}
	if err = tx.Commit(ctx); err != nil {
		slog.Error("provider refresh: commit start tx failed", "provider_id", providerID, "error", err)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "start refresh failed", nil)
		return
	}
	h.recordProviderRefresh(providerID, run)

	slog.Info("provider refresh started",
		"run_id", runID,
		"task_id", taskID,
		"provider_id", providerID,
		"provider_code", providerCode,
		"provider_name", providerName,
	)

	startedAt := run.StartedAt
	// Run in background so the POST returns 202 immediately.  We use a
	// detached context so a client disconnect does not abort the
	// upstream calls mid-flight.
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				finished := time.Now()
				errText := fmt.Sprintf("刷新失败：内部错误：%v", rec)
				failed := &providerRefreshRun{
					RunID:      runID,
					ProviderID: providerID,
					Status:     providerRefreshFailed,
					StartedAt:  startedAt,
					FinishedAt: &finished,
					Message:    errText,
					Errors:     []string{errText},
				}
				h.recordProviderRefresh(providerID, failed)
				h.persistProviderRefreshRun(taskID, failed, true)
				slog.Error("provider refresh panicked", "run_id", runID, "task_id", taskID, "panic", rec)
			}
		}()

		bgCtx, bgCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer bgCancel()

		// R67-A 修正：读取凭据列表出错必须被记账，不能变成「刷新成功但没做功」。
		creds, credErr := h.fetchActiveCredentialsForProvider(bgCtx, providerID)
		if credErr != nil {
			finished := time.Now()
			failed := &providerRefreshRun{
				RunID:      runID,
				ProviderID: providerID,
				StartedAt:  startedAt,
				FinishedAt: &finished,
				Status:     providerRefreshFailed,
				Message:    "刷新失败：读取凭据列表出错：" + credErr.Error(),
				Errors:     []string{credErr.Error()},
			}
			h.recordProviderRefresh(providerID, failed)
			h.persistProviderRefreshRun(taskID, failed, true)
			slog.Error("provider refresh failed to load credentials",
				"run_id", runID, "task_id", taskID, "provider_id", providerID, "error", credErr)
			return
		}
		if len(creds) == 0 {
			finished := time.Now()
			msg := "刷新失败：没有可用于刷新的凭据（凭据 0 个）"
			failed := &providerRefreshRun{
				RunID:      runID,
				ProviderID: providerID,
				StartedAt:  startedAt,
				FinishedAt: &finished,
				Status:     providerRefreshFailed,
				Message:    msg,
				Errors:     []string{msg},
			}
			h.recordProviderRefresh(providerID, failed)
			h.persistProviderRefreshRun(taskID, failed, true)
			slog.Warn("provider refresh had no eligible credentials",
				"run_id", runID, "task_id", taskID, "provider_id", providerID)
			return
		}

		var (
			totalUpserted int
			totalFailed   int
			errs          []string
			processed     int
		)
		for _, cred := range creds {
			if bgCtx.Err() != nil {
				totalFailed++
				errs = append(errs, "刷新超时或已取消")
				break
			}
			upserted, failed, err := h.discoverAndUpsertForCredential(bgCtx, cred)
			processed++
			if err != nil {
				totalFailed++
				errs = append(errs, fmt.Sprintf("credential #%d %s: %s", cred.id, cred.label, summarizeProviderRefreshError(err)))

				slog.Warn("provider refresh: credential failed",
					"run_id", runID,
					"provider_id", providerID,
					"credential_id", cred.id,
					"error", err,
				)
			} else {
				totalUpserted += upserted
				totalFailed += failed
			}

			heartbeat := time.Now()
			progress := &providerRefreshRun{
				RunID:              runID,
				ProviderID:         providerID,
				Status:             providerRefreshRunning,
				StartedAt:          startedAt,
				HeartbeatAt:        &heartbeat,
				CredentialsScanned: processed,
				ModelsUpserted:     totalUpserted,
				CredentialsFailed:  totalFailed,
				Errors:             append([]string(nil), errs...),
				Message:            "从供应商接口读取模型列表",
			}
			h.recordProviderRefresh(providerID, progress)
			h.persistProviderRefreshRun(taskID, progress, false)
		}

		finishedAt := time.Now()
		final := &providerRefreshRun{
			RunID:              runID,
			ProviderID:         providerID,
			Status:             providerRefreshSucceed,
			StartedAt:          startedAt,
			FinishedAt:         &finishedAt,
			CredentialsScanned: len(creds),
			ModelsUpserted:     totalUpserted,
			CredentialsFailed:  totalFailed,
			Errors:             errs,
		}
		if totalFailed > 0 && totalUpserted == 0 {
			final.Status = providerRefreshFailed
			final.Message = "刷新失败：所有凭据都返回错误"
		} else {
			final.Message = fmt.Sprintf("新增/更新 %d 个模型（凭据 %d 个，失败 %d 个）",
				totalUpserted, len(creds), totalFailed)
		}
		h.recordProviderRefresh(providerID, final)
		h.persistProviderRefreshRun(taskID, final, true)

		// 2026-06-19 audit: provider refresh re-writes the rows
		// /api/routing/available-models aggregates.  Invalidate the
		// process-wide cache so the next admin page render sees the
		// new model list.
		InvalidateAvailableModelsCache()

		slog.Info("provider refresh finished",
			"run_id", runID,
			"task_id", taskID,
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
	if h.db == nil {
		run := h.getProviderRefresh(providerID)
		resp := map[string]any{"running": nil, "latest": nil}
		if run != nil {
			if run.Status == providerRefreshRunning {
				resp["running"] = run
			} else {
				resp["latest"] = run
			}
		}
		respPkg.WriteJSON(w, http.StatusOK, resp)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var (
		taskID     int64
		dbStatus   string
		startedAt  time.Time
		finishedAt *time.Time
		resultJSON *string
		errText    *string
	)
	err := h.db.QueryRow(ctx, `
		SELECT id, status, started_at, finished_at, result_json::text, error
		FROM background_tasks
		WHERE task_type = $1 AND provider_id = $2
		ORDER BY id DESC LIMIT 1
	`, providerRefreshTaskType, providerID).Scan(
		&taskID, &dbStatus, &startedAt, &finishedAt, &resultJSON, &errText,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{"running": nil, "latest": nil})
		return
	}
	if err != nil {
		slog.Error("provider refresh status query failed", "provider_id", providerID, "error", err)
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "query refresh status failed", nil)
		return
	}

	if dbStatus == "running" && time.Since(startedAt) > providerRefreshStaleAfter {
		msg := "stale: provider refresh did not finish in time"
		if _, uerr := h.db.Exec(ctx, `
			UPDATE background_tasks SET status = 'failed', error = $1, finished_at = NOW()
			WHERE id = $2 AND status = 'running'
		`, msg, taskID); uerr != nil {
			slog.Warn("provider refresh: mark stale task failed failed", "task_id", taskID, "error", uerr)
		} else {
			dbStatus = "failed"
			errText = &msg
			now := time.Now()
			finishedAt = &now
		}
	}

	run := providerRefreshRunFromTask(taskID, providerID, dbStatus, startedAt, finishedAt,
		strValue(resultJSON), strValue(errText))
	h.recordProviderRefresh(providerID, run)
	resp := map[string]any{
		"running": nil,
		"latest":  nil,
	}
	if run.Status == providerRefreshRunning {
		resp["running"] = run
	} else {
		resp["latest"] = run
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
