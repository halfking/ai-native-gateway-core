package admin

// provider_credential.go — extracted from providers.go (2026-06-21 audit §3
// single-file-bloat remediation, third cut after provider_probe.go and
// provider_diagnose.go). The credential CRUD cluster handles the lifecycle
// of the api_key rows attached to each provider:
//
//   POST   /api/providers/{id}/credentials               addCredential
//   GET    /api/providers/{id}/credentials               listCredentials
//   PATCH  /api/providers/{id}/credentials/{cid}         updateCredential
//   DELETE /api/providers/{id}/credentials/{cid}         deleteCredential
//   POST   /api/providers/{id}/credentials/{cid}/reveal  revealCredential
//
// parseTags is a small helper used by listCredentials to turn a
// sql.NullString of pipe-separated tags into a []string slice. It moved
// with the cluster because nothing else uses it.
//
// Self-contained: only stdlib + same-package helpers (writeJSON / writeError /
// h.db / h.decryptCredStr / h.parseCredentialRequest). No internal/* deps.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/kaixuan/llm-gateway-go/credentialfpslot"
	"github.com/kaixuan/llm-gateway-go/internal/balancenorm"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/provider"
	"github.com/kaixuan/llm-gateway-go/settings"
)

const maxRotateCredentialPrimaryKeyBodyBytes = 64 << 10

func (h *Handler) addCredential(w http.ResponseWriter, r *http.Request, providerID int) {
	var req struct {
		Label            *string  `json:"label"`
		APIKey           string   `json:"api_key"`
		ExtraAPIKeys     []string `json:"extra_api_keys"` // 2026-08-10: multi-key rotation (N 倍放大免费额度)
		ConcurrencyLimit *int     `json:"concurrency_limit"`
		FpSlotLimit      *int     `json:"fp_slot_limit"`
		RPMLimit         *int     `json:"rpm_limit"`
		PlanType         *string  `json:"plan_type"`
		// 845: media/chat routing domain (all|chat_only|media_only).
		RoutingScope *string `json:"routing_scope"`
		// 479: 并发/限流模式与队列参数（见 docs/会话优化v2/57）。
		ConcurrencyMode *string `json:"concurrency_mode"` // concurrency|rpm|tpm|disabled
		TPMLimit        *int    `json:"tpm_limit"`
		MaxQueueDepth   *int    `json:"max_queue_depth"`
		MaxQueueWaitMS  *int    `json:"max_queue_wait_ms"`
	}
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	// 2026-09-07 本地托管供应商（kind='local'）：本地推理服务不校验
	// Authorization，允许 api_key 为空 —— 自动写入占位密钥（照常加密存储，
	// 供 discovery/relay 的既有解密链路使用）。占位密钥不可轮转/修改。
	providerKind := h.providerKindByID(r.Context(), providerID)
	isLocal := isLocalKind(providerKind)
	if req.APIKey == "" {
		if !isLocal {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "api_key required", nil)
			return
		}
		req.APIKey = localNoKeyPlaceholder
	}
	planType := "token"
	if req.PlanType != nil && *req.PlanType != "" {
		if !isValidPlanType(*req.PlanType) {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid plan_type; allowed: token, token_plan, code_plan, agent_plan, monthly, free", nil)
			return
		}
		planType = *req.PlanType
	}
	routingScope := routingScopeAll
	if req.RoutingScope != nil && *req.RoutingScope != "" {
		if !isValidRoutingScope(*req.RoutingScope) {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid routing_scope; allowed: all, chat_only, media_only", nil)
			return
		}
		routingScope = normalizeRoutingScope(*req.RoutingScope)
	}

	encrypted, err := h.encryptCred([]byte(req.APIKey))
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "encryption failed", nil)
		return
	}

	// 加密 extra keys (用于 per-credential 多 key 轮转). 主 key 存 credentials,
	// extras 存 credential_keys 子表 (migration 076).
	var extraEncrypted [][]byte
	for i, k := range req.ExtraAPIKeys {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		enc, encErr := h.encryptCred([]byte(k))
		if encErr != nil {
			respPkg.WriteJSONError(w, http.StatusInternalServerError, fmt.Sprintf("encrypt extra key %d failed: %v", i, encErr), nil)
			return
		}
		extraEncrypted = append(extraEncrypted, []byte(enc))
	}

	label := "default"
	if req.Label != nil && *req.Label != "" {
		label = *req.Label
	}
	concurrencyLimit := 20
	if req.ConcurrencyLimit != nil {
		concurrencyLimit = *req.ConcurrencyLimit
	}
	fpSlotLimit := 20 // 2026-06-24: 5 → 20, matches DefaultDefaultLimit
	if req.FpSlotLimit != nil {
		fpSlotLimit = *req.FpSlotLimit
	}
	// 479: 并发模式默认 concurrency；校验取值。
	concurrencyMode := "concurrency"
	if req.ConcurrencyMode != nil && *req.ConcurrencyMode != "" {
		if !isValidConcurrencyMode(*req.ConcurrencyMode) {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid concurrency_mode; allowed: concurrency, rpm, tpm, rpm_and_concurrent, disabled", nil)
			return
		}
		concurrencyMode = *req.ConcurrencyMode
	}
	// 2026-12-28: rpm_and_concurrent 需要同时设置 rpm_limit 与 concurrency_limit。
	if concurrencyMode == "rpm_and_concurrent" {
		if req.RPMLimit == nil || *req.RPMLimit <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "rpm_and_concurrent mode requires rpm_limit > 0", nil)
			return
		}
		if req.ConcurrencyLimit == nil || *req.ConcurrencyLimit <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "rpm_and_concurrent mode requires concurrency_limit > 0", nil)
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var id int
	err = h.db.QueryRow(ctx, `
		INSERT INTO credentials (provider_id, label, secret_ciphertext, status, concurrency_limit, fp_slot_limit, balance_usd, plan_type,
			                         routing_scope, concurrency_mode, rpm_limit, tpm_limit, max_queue_depth, max_queue_wait_ms)
			VALUES ($1, $2, $3, 'active', $4, $5, 1000.0, $6, $7, $8, $9, $10, $11, $12)
			RETURNING id
		`, providerID, label, encrypted, concurrencyLimit, fpSlotLimit, planType, routingScope,
		concurrencyMode, req.RPMLimit, req.TPMLimit, req.MaxQueueDepth, req.MaxQueueWaitMS).Scan(&id)
	if err != nil {
		// ★ 2026-12-30（供应商凭据统一测试 Phase 3）★：**唯一约束冲突 → 409**。
		//
		//	根因：`credentials` 表有 `credentials_unique_provider_label`
		//	（UNIQUE (provider_id, tenant_id, label)）⇒ 同一供应商下**同名**
		//	凭据会被 PG 拒绝（SQLSTATE 23505）。
		//	而本分支**原样**把该错误交给 `writeInternalWriteErr`
		//	⇒ 它只按 ctx 哨兵分类（internal/httperr），**不认 PG 错误码**
		//	⇒ 23505 恒落 **500 "create credential failed"**。
		//
		//	危害面（不是"不好看"，是**语义错**）：
		//	① 500 表示「服务端内部错误 ⇒ 重试可能有用」⇒ 客户端/运维会
		//	   **反复重试**同一个必然失败的请求；
		//	② 「provider code 已存在」在**同仓**的 provider 创建面已经
		//	   正确返回 409（admin/providers.go:944「provider already exists」）
		//	   ⇒ **同一语义在两面口径不一致**。
		//
		//	修法：与 `admin/access_packages.go:292`、`admin/providers.go:944`
		//	同款 —— 用仓内既有的 `isUniqueViolation` 助手判 23505 ⇒ 409。
		//	★ 助手本身零改动（admin/routing_overrides.go:466，既有行为不变）★
		if isUniqueViolation(err) {
			respPkg.WriteJSONError(w, http.StatusConflict,
				"credential label already exists for this provider: "+label, nil)
			return
		}
		writeInternalWriteErr(w, "create credential failed", err)
		return
	}

	// 插入 extra keys 到 credential_keys 子表 (kid_index 从 1 起).
	for i, enc := range extraEncrypted {
		_, err = h.db.Exec(ctx, `
			INSERT INTO credential_keys (credential_id, kid_index, secret_ciphertext, status, tenant_id)
			VALUES ($1, $2, $3, 'active', public.get_current_tenant())
			ON CONFLICT (credential_id, kid_index) DO UPDATE SET secret_ciphertext = EXCLUDED.secret_ciphertext, status = 'active'
		`, id, i+1, enc)
		if err != nil {
			slog.Warn("addCredential: insert extra key failed", "credential_id", id, "kid_index", i+1, "error", err)
			// non-fatal: credential 已建, extra keys 可后续补.
		}
	}
	// audit round 2 L1: new keys on a brand-new credential don't have a cached
	// candidate entry yet, but a parallel GetCandidates call that ran between
	// the INSERT and now might have cached a no-extra-keys version. Invalidate
	// both candidate cache and key rotator so the first enrichment re-reads
	// the new credential_keys rows.
	if len(extraEncrypted) > 0 {
		provider.InvalidateCandidateCacheForCredential(id)
		provider.ResetKeyRotatorForCredential(id)
	}

	// ── Auto probe: fire-and-forget health check after credential creation ──
	// Runs asynchronously in a goroutine so the API returns immediately.
	// The UI can poll the credential's health_status to see the result.
	go func(pid, cid int) {
		taskID, taskErr := insertBackgroundTask(context.Background(), h.db, "health_check", &pid, &cid,
			map[string]any{"provider_id": pid, "credential_id": cid, "source": "auto_on_create"})
		if taskErr != nil {
			slog.Warn("auto-probe: task insert failed", "provider_id", pid, "credential_id", cid, "error", taskErr)
			return
		}
		h.runHealthCheck(pid, cid, "", taskID)
	}(providerID, id)

	provider.InvalidateAllCandidateCache()
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"id": id, "message": "ok"})
}

func (h *Handler) listCredentials(w http.ResponseWriter, r *http.Request, providerID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	rows, err := h.db.Query(ctx, `
		SELECT c.id, c.provider_id, COALESCE(c.label,''), COALESCE(c.status,'active'),
		       COALESCE(c.trust_level,'trusted'), c.concurrency_limit,
		       COALESCE(c.fp_slot_limit, 20) AS fp_slot_limit,  -- 2026-06-24: 5→20
		       c.balance_usd::float8,
		       COALESCE(c.balance_currency, 'USD') AS balance_currency,
		       c.balance_last_checked_at,
		       c.balance_source,
		       c.balance_error,
		       COALESCE(c.plan_type,'per_token') AS plan_type,
		       COALESCE(c.routing_scope,'all') AS routing_scope,
		       COALESCE(c.circuit_state,'closed'),
		       c.circuit_opened_at,
		       COALESCE(c.consecutive_failures, 0),
		       c.cooling_until,
		       COALESCE(c.lifecycle_status,'active'),
		       COALESCE(c.availability_state,'ready'),
		       c.availability_recover_at,
		       COALESCE(c.quota_state,'ok'),
		       c.quota_recover_at,
		       c.state_reason_code,
		       c.state_reason_detail,
		       c.state_updated_at,
		       COALESCE(c.health_status,'unknown'),
		       c.health_checked_at,
		       c.health_source,
		       c.health_warning_code,
		       c.health_error,
		       c.health_latency_ms,
		       c.health_probe_model,
		       c.api_models_ok,
		       c.api_models_last_checked_at,
		       c.api_models_error,
		       c.effective_at,
		       c.expires_at,
		       c.tags,
		       COALESCE(c.notes,''),
		       c.secret_ciphertext,
		       COALESCE(c.manual_disabled, false),
		       c.created_at,
		       c.updated_at,
			       COALESCE(c.concurrency_mode,'concurrency'),
			       c.rpm_limit,
			       c.tpm_limit,
			       c.max_queue_depth,
		       c.max_queue_wait_ms,
		       c.balance_floor_usd::float8,
		       c.quota_floor_tokens,
		       c.quota_floor_percent::float8,
		       c.plan_quota_kind,
		       c.plan_quota_windows,
		       c.plan_quota_remaining_tokens,
		       c.plan_quota_used_percent::float8,
		       c.plan_quota_checked_at,
		       c.balance_expiring_usd::float8,
		       c.balance_expires_at,
		       c.balance_period_value_usd::float8,
		       COALESCE(c.balance_spend_mode, 'balanced')
		FROM credentials c
		WHERE c.provider_id = $1
		  -- 2026-08-31: 软删除的凭据不在任何列表中返回
		  AND c.status <> 'deleted'
		ORDER BY c.id
	`, providerID)
	if err != nil {
		writeInternalErr(w, "query failed", err)
		return
	}
	defer rows.Close()

	type cred struct {
		ID                       int             `json:"id"`
		ProviderID               int             `json:"provider_id"`
		Label                    string          `json:"label"`
		Status                   string          `json:"status"`
		TrustLevel               string          `json:"trust_level"`
		ConcurrencyLimit         *int            `json:"concurrency_limit"`
		BalanceUSD               *float64        `json:"balance_usd"`
		BalanceCurrency          string          `json:"balance_currency"`
		BalanceLastCheckedAt     *time.Time      `json:"balance_last_checked_at"`
		BalanceSource            *string         `json:"balance_source"`
		BalanceError             *string         `json:"balance_error"`
		PlanType                 string          `json:"plan_type"`
		RoutingScope             string          `json:"routing_scope"`
		CircuitState             string          `json:"circuit_state"`
		CircuitOpenedAt          *time.Time      `json:"circuit_opened_at"`
		ConsecutiveFailures      int             `json:"consecutive_failures"`
		CoolingUntil             *time.Time      `json:"cooling_until"`
		LifecycleStatus          string          `json:"lifecycle_status"`
		AvailabilityState        string          `json:"availability_state"`
		AvailabilityRecoverAt    *time.Time      `json:"availability_recover_at"`
		QuotaState               string          `json:"quota_state"`
		QuotaRecoverAt           *time.Time      `json:"quota_recover_at"`
		StateReasonCode          *string         `json:"state_reason_code"`
		StateReasonDetail        *string         `json:"state_reason_detail"`
		StateUpdatedAt           *time.Time      `json:"state_updated_at"`
		HealthStatus             string          `json:"health_status"`
		HealthCheckedAt          *time.Time      `json:"health_checked_at"`
		HealthSource             *string         `json:"health_source"`
		HealthWarningCode        *string         `json:"health_warning_code"`
		HealthError              *string         `json:"health_error"`
		HealthLatencyMs          *int            `json:"health_latency_ms"`
		HealthProbeModel         *string         `json:"health_probe_model"`
		ApiModelsOk              *bool           `json:"api_models_ok"`
		ApiModelsLastCheckedAt   *time.Time      `json:"api_models_last_checked_at"`
		ApiModelsError           *string         `json:"api_models_error"`
		EffectiveAt              *time.Time      `json:"effective_at"`
		ExpiresAt                *time.Time      `json:"expires_at"`
		Tags                     []string        `json:"tags"`
		Notes                    string          `json:"notes"`
		KeyMasked                *string         `json:"key_masked"`
		KeyMaskError             *string         `json:"key_mask_error"`
		FpSlotLimit              *int            `json:"fp_slot_limit"`
		FpSlotsUsed              *int            `json:"fp_slots_used"`
		FpSlotsFree              *int            `json:"fp_slots_free"`
		EffectiveFpSlotLimit     *int            `json:"effective_fp_slot_limit"`
		ManualDisabled           bool            `json:"manual_disabled"`
		EffectiveState           string          `json:"effective_state"`
		EffectiveReason          string          `json:"effective_reason,omitempty"`
		CreatedAt                *time.Time      `json:"created_at"`
		UpdatedAt                *time.Time      `json:"updated_at"`
		ConcurrencyMode          string          `json:"concurrency_mode"`
		RPMLimit                 *int            `json:"rpm_limit"`
		TPMLimit                 *int            `json:"tpm_limit"`
		MaxQueueDepth            *int            `json:"max_queue_depth"`
		MaxQueueWaitMS           *int            `json:"max_queue_wait_ms"`
		BalanceFloorUSD          *float64        `json:"balance_floor_usd"`
		QuotaFloorTokens         *int64          `json:"quota_floor_tokens"`
		QuotaFloorPercent        *float64        `json:"quota_floor_percent"`
		PlanQuotaKind            *string         `json:"plan_quota_kind"`
		PlanQuotaWindows         json.RawMessage `json:"plan_quota_windows"`
		PlanQuotaRemainingTokens *int64          `json:"plan_quota_remaining_tokens"`
		PlanQuotaUsedPercent     *float64        `json:"plan_quota_used_percent"`
		PlanQuotaCheckedAt       *time.Time      `json:"plan_quota_checked_at"`
		BalanceExpiringUSD       *float64        `json:"balance_expiring_usd"`
		BalanceExpiresAt         *time.Time      `json:"balance_expires_at"`
		BalancePeriodValueUSD    *float64        `json:"balance_period_value_usd"`
		BalanceSpendMode         string          `json:"balance_spend_mode"`
	}

	var creds []cred
	for rows.Next() {
		var c cred
		var tagsStr sql.NullString
		var balanceUSD sql.NullFloat64
		var ciphertext []byte

		if err := rows.Scan(
			&c.ID, &c.ProviderID, &c.Label, &c.Status,
			&c.TrustLevel, &c.ConcurrencyLimit,
			&c.FpSlotLimit,
			&balanceUSD,
			&c.BalanceCurrency,
			&c.BalanceLastCheckedAt,
			&c.BalanceSource,
			&c.BalanceError,
			&c.PlanType,
			&c.RoutingScope,
			&c.CircuitState,
			&c.CircuitOpenedAt,
			&c.ConsecutiveFailures,
			&c.CoolingUntil,
			&c.LifecycleStatus,
			&c.AvailabilityState,
			&c.AvailabilityRecoverAt,
			&c.QuotaState,
			&c.QuotaRecoverAt,
			&c.StateReasonCode,
			&c.StateReasonDetail,
			&c.StateUpdatedAt,
			&c.HealthStatus,
			&c.HealthCheckedAt,
			&c.HealthSource,
			&c.HealthWarningCode,
			&c.HealthError,
			&c.HealthLatencyMs,
			&c.HealthProbeModel,
			&c.ApiModelsOk,
			&c.ApiModelsLastCheckedAt,
			&c.ApiModelsError,
			&c.EffectiveAt,
			&c.ExpiresAt,
			&tagsStr,
			&c.Notes,
			&ciphertext,
			&c.ManualDisabled,
			&c.CreatedAt,
			&c.UpdatedAt,
			&c.ConcurrencyMode,
			&c.RPMLimit,
			&c.TPMLimit,
			&c.MaxQueueDepth,
			&c.MaxQueueWaitMS,
			&c.BalanceFloorUSD,
			&c.QuotaFloorTokens,
			&c.QuotaFloorPercent,
			&c.PlanQuotaKind,
			&c.PlanQuotaWindows,
			&c.PlanQuotaRemainingTokens,
			&c.PlanQuotaUsedPercent,
			&c.PlanQuotaCheckedAt,
			&c.BalanceExpiringUSD,
			&c.BalanceExpiresAt,
			&c.BalancePeriodValueUSD,
			&c.BalanceSpendMode,
		); err != nil {
			warnRowSkip("credentials.list", err)
			continue
		}

		if balanceUSD.Valid {
			c.BalanceUSD = &balanceUSD.Float64
		}

		c.Tags = parseTags(tagsStr)
		state := deriveCredentialDisplayState(credentialStateInput{
			Status:          c.Status,
			LifecycleStatus: c.LifecycleStatus,
			Availability:    c.AvailabilityState,
			QuotaState:      c.QuotaState,
			HealthStatus:    c.HealthStatus,
			ManualDisabled:  c.ManualDisabled,
		})
		c.EffectiveState = string(state.State)
		c.EffectiveReason = state.Reason
		if len(ciphertext) > 0 {
			if plaintext, decErr := h.decryptCredStr(string(ciphertext)); decErr != nil {
				errCode := "decrypt_failed"
				c.KeyMaskError = &errCode
			} else {
				masked := maskAPIKey(plaintext)
				c.KeyMasked = &masked
			}
		}
		if h.fpSlots != nil {
			c.FpSlotLimit, c.FpSlotsUsed, c.FpSlotsFree = h.fpSlots.Stats(ctx, c.ID, c.FpSlotLimit)
			c.EffectiveFpSlotLimit = credentialfpslot.EffectiveFpSlotLimit(c.FpSlotLimit, h.fpSlotsDefaultLimit())
		}
		creds = append(creds, c)
	}
	// 凭据列表被截断会被读成"该 provider 只有这几把 key"——直接 500。
	if writeAggRowsErr(w, r.Context(), "credentials.list", rows.Err()) {
		return
	}
	if creds == nil {
		creds = []cred{}
	}
	respPkg.WriteJSON(w, http.StatusOK, creds)
}

func parseTags(ns sql.NullString) []string {
	if !ns.Valid || ns.String == "" {
		return []string{}
	}
	s := strings.TrimSpace(ns.String)
	if s == "" {
		return []string{}
	}
	if s[0] == '[' {
		var arr []string
		if err := json.Unmarshal([]byte(s), &arr); err == nil {
			return arr
		}
	}
	parts := strings.Split(s, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			result = append(result, p)
		}
	}
	return result
}

// marshalCredentialTags renders PATCH tags into the JSON document stored in
// credentials.tags. The column is jsonb, so the value must be a JSON array
// (`[]` for empty); the pre-2026-08-23 comma-join wrote ""/"a,b" and PG rejected
// every tags-bearing PATCH with 22P02 invalid input syntax for type json.
// parseTags on the read side already decodes the array form.
func marshalCredentialTags(tags []string) (string, error) {
	b, err := json.Marshal(tags)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

type updateCredentialRequest struct {
	Label            *string  `json:"label"`
	Status           *string  `json:"status"`
	ConcurrencyLimit *int     `json:"concurrency_limit"`
	FpSlotLimit      *int     `json:"fp_slot_limit"`
	EffectiveAt      *string  `json:"effective_at"`
	ExpiresAt        *string  `json:"expires_at"`
	Tags             []string `json:"tags"`
	Notes            *string  `json:"notes"`
	BalanceUSD       *float64 `json:"balance_usd"`
	PlanType         *string  `json:"plan_type"`
	// 845: media/chat routing domain. Empty string → treat as "all".
	RoutingScope    *string `json:"routing_scope"`
	ConcurrencyMode *string `json:"concurrency_mode"`
	RPMLimit        *int    `json:"rpm_limit"`
	TPMLimit        *int    `json:"tpm_limit"`
	MaxQueueDepth   *int    `json:"max_queue_depth"`
	MaxQueueWaitMS  *int    `json:"max_queue_wait_ms"`
	// 2026-09-13 migration 701: 余额/套餐下限（NULL = 不启用）。显式传 0
	// 表示清除下限（percent=0 若按字面解释会是"已用>=0 即摘出"，语义危险，
	// 统一约定 0=清除）。bg/balance_floor_guard 周期评估，低于下限摘出路由
	// 池，充值/窗口重置后自动恢复。
	BalanceFloorUSD   *float64 `json:"balance_floor_usd"`
	QuotaFloorTokens  *int64   `json:"quota_floor_tokens"`
	QuotaFloorPercent *float64 `json:"quota_floor_percent"`
	// 2026-12-21（余额归一化路由，migration 1017）：
	//   balance_expiring_usd — 限时余额部分（包含在 balance_usd 内；0 = 清除）
	//   balance_expires_at   — 限时部分到期时间（RFC3339；空串 = 清除）
	//   balance_period_value_usd — 百分比计划 100% 剩余的名义 USD 价值（0 = 清除）
	//   balance_spend_mode   — fast / balanced / deferred 消耗类型
	//
	// ★ 2027-01-01 审计 P3-7（有意为之的连带清除，已文档化）：本 PATCH 未点名
	//   balance_expires_at，但同请求把 balance_expiring_usd 设为 0（清除限时部分）时，
	//   会把 balance_expires_at 一并置 NULL。否则残留的到期时间会让 legacy 凭据的
	//   HasBalanceSemantics() 仍为 true，被静默切到新余额公式（见下方 sets 分支注释）。
	//   若调用方要在同一请求里指定新到期时间，显式携带 balance_expires_at 即可（优先）。
	//   不带 balance_expiring_usd 的 PATCH 不会触碰 balance_expires_at。
	BalanceExpiringUSD    *float64 `json:"balance_expiring_usd"`
	BalanceExpiresAt      *string  `json:"balance_expires_at"`
	BalancePeriodValueUSD *float64 `json:"balance_period_value_usd"`
	BalanceSpendMode      *string  `json:"balance_spend_mode"`
}

func (h *Handler) updateCredential(w http.ResponseWriter, r *http.Request, providerID, credID int) {
	var req updateCredentialRequest
	if err := readJSON(r, &req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	if req.Status != nil && !isCredentialStatus(strings.TrimSpace(*req.Status)) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid status; allowed: active, cooling, degraded, quarantine, quota_expired, disabled, deleted", nil)
		return
	}
	// 2026-12-29: 空串也拒绝——旧条件跳过校验后把 "" 写进 UPDATE，
	// 撞 credentials_concurrency_mode CHECK 变成 500。缺省只认 nil（不改动）。
	if req.ConcurrencyMode != nil && !isValidConcurrencyMode(*req.ConcurrencyMode) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid concurrency_mode; allowed: concurrency, rpm, tpm, rpm_and_concurrent, disabled", nil)
		return
	}
	if req.PlanType != nil && !isValidPlanType(*req.PlanType) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid plan_type; allowed: token, token_plan, code_plan, agent_plan, monthly, free", nil)
		return
	}
	if req.RoutingScope != nil && *req.RoutingScope != "" && !isValidRoutingScope(*req.RoutingScope) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid routing_scope; allowed: all, chat_only, media_only", nil)
		return
	}
	if req.RPMLimit != nil && *req.RPMLimit < 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "rpm_limit must be >= 0", nil)
		return
	}
	if req.TPMLimit != nil && *req.TPMLimit < 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "tpm_limit must be >= 0", nil)
		return
	}
	if req.BalanceFloorUSD != nil && (*req.BalanceFloorUSD < 0 || *req.BalanceFloorUSD > 1e9) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "balance_floor_usd must be in [0, 1e9]; 0 clears the floor", nil)
		return
	}
	if req.QuotaFloorTokens != nil && *req.QuotaFloorTokens < 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "quota_floor_tokens must be >= 0; 0 clears the floor", nil)
		return
	}
	if req.QuotaFloorPercent != nil && (*req.QuotaFloorPercent < 0 || *req.QuotaFloorPercent > 100) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "quota_floor_percent must be in [0, 100]; 0 clears the floor", nil)
		return
	}
	// 2026-12-21（余额归一化路由）：新字段范围与格式校验（先校验后进 DB）。
	if req.BalanceExpiringUSD != nil && (*req.BalanceExpiringUSD < 0 || *req.BalanceExpiringUSD > 1e9) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "balance_expiring_usd must be in [0, 1e9]; 0 clears it", nil)
		return
	}
	if req.BalancePeriodValueUSD != nil && (*req.BalancePeriodValueUSD < 0 || *req.BalancePeriodValueUSD > 1e9) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "balance_period_value_usd must be in [0, 1e9]; 0 clears it", nil)
		return
	}
	if req.BalanceExpiresAt != nil {
		trimmed := strings.TrimSpace(*req.BalanceExpiresAt)
		if trimmed != "" {
			parsed, pErr := time.Parse(time.RFC3339, trimmed)
			if pErr != nil {
				respPkg.WriteJSONError(w, http.StatusBadRequest, "balance_expires_at must be RFC3339 (or empty to clear)", nil)
				return
			}
			norm := parsed.UTC().Format(time.RFC3339)
			req.BalanceExpiresAt = &norm
		} else {
			req.BalanceExpiresAt = &trimmed
		}
	}
	if req.BalanceSpendMode != nil {
		mode := strings.ToLower(strings.TrimSpace(*req.BalanceSpendMode))
		if !balancenorm.ValidSpendMode(mode) {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid balance_spend_mode; allowed: fast, balanced, deferred", nil)
			return
		}
		req.BalanceSpendMode = &mode
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		writeInternalErr(w, "begin update failed", err)
		return
	}
	defer func() {
		if rbErr := tx.Rollback(ctx); rbErr != nil && !strings.Contains(rbErr.Error(), "tx is closed") {
			slog.Warn("credential update rollback failed", "credential_id", credID, "error", rbErr)
		}
	}()

	var currentConcurrency sql.NullInt32
	var currentFpSlot sql.NullInt32
	var previousPlan sql.NullString
	var currentStatus string
	var currentRevision int64
	var currentBalanceUSD sql.NullFloat64
	var currentBalanceExpiring sql.NullFloat64
	var currentMode sql.NullString
	var currentRPM sql.NullInt32
	if err := tx.QueryRow(ctx, `
		SELECT concurrency_limit, fp_slot_limit, plan_type, status, revision,
		       balance_usd::float8, balance_expiring_usd::float8,
		       concurrency_mode, rpm_limit
		FROM credentials
		WHERE id = $1 AND provider_id = $2
		FOR UPDATE`, credID, providerID).Scan(
		&currentConcurrency, &currentFpSlot, &previousPlan, &currentStatus, &currentRevision,
		&currentBalanceUSD, &currentBalanceExpiring,
		&currentMode, &currentRPM,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found", nil)
		} else {
			writeInternalWriteErr(w, "load credential failed", err)
		}
		return
	}
	// 2026-08-31: 'deleted' 是终态。凭据抽屉的状态下拉可以 PATCH 任意
	// status（含 active），不拦会把已删凭据复活回列表/路由。
	if currentStatus == "deleted" {
		respPkg.WriteJSONError(w, http.StatusConflict, "credential is deleted (terminal state); re-create it instead", nil)
		return
	}

	finalConcurrency := currentConcurrency
	if req.ConcurrencyLimit != nil {
		finalConcurrency = sql.NullInt32{Int32: int32(*req.ConcurrencyLimit), Valid: true}
	}
	finalFpSlot := currentFpSlot
	if req.FpSlotLimit != nil {
		finalFpSlot = sql.NullInt32{Int32: int32(*req.FpSlotLimit), Valid: true}
		if *req.FpSlotLimit < 1 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "fp_slot_limit must be >= 1", nil)
			return
		}
	}
	if finalConcurrency.Valid && finalFpSlot.Valid && finalFpSlot.Int32 > finalConcurrency.Int32 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, fmt.Sprintf("fp_slot_limit (%d) cannot exceed concurrency_limit (%d)", finalFpSlot.Int32, finalConcurrency.Int32), nil)
		return
	}
	if req.FpSlotLimit != nil {
		var sysMax sql.NullInt32
		_ = tx.QueryRow(ctx, `SELECT (value #>> '{}')::int4 FROM settings_kv WHERE key = 'llmgw_fp_slot_max_per_credential'`).Scan(&sysMax)
		maxAllowed := 100
		if sysMax.Valid {
			maxAllowed = int(sysMax.Int32)
		}
		if *req.FpSlotLimit > maxAllowed {
			respPkg.WriteJSONError(w, http.StatusBadRequest, fmt.Sprintf("fp_slot_limit (%d) exceeds system max (%d)", *req.FpSlotLimit, maxAllowed), nil)
			return
		}
	}
	// 2026-12-21（余额归一化路由）：限时余额不得超过总额（同时给出时以
	// 复合后状态校验；限时部分包含在 balance_usd 内）。
	finalBalanceUSD := currentBalanceUSD
	if req.BalanceUSD != nil {
		finalBalanceUSD = sql.NullFloat64{Float64: *req.BalanceUSD, Valid: true}
	}
	finalBalanceExpiring := currentBalanceExpiring
	if req.BalanceExpiringUSD != nil {
		if *req.BalanceExpiringUSD <= 0 {
			finalBalanceExpiring = sql.NullFloat64{}
		} else {
			finalBalanceExpiring = sql.NullFloat64{Float64: *req.BalanceExpiringUSD, Valid: true}
		}
	}
	if finalBalanceExpiring.Valid && finalBalanceExpiring.Float64 > 0 {
		if !finalBalanceUSD.Valid {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "balance_expiring_usd requires balance_usd to be set", nil)
			return
		}
		if finalBalanceExpiring.Float64 > finalBalanceUSD.Float64+1e-9 {
			respPkg.WriteJSONError(w, http.StatusBadRequest,
				fmt.Sprintf("balance_expiring_usd (%.6f) cannot exceed balance_usd (%.6f)", finalBalanceExpiring.Float64, finalBalanceUSD.Float64), nil)
			return
		}
	}

	sets := make([]string, 0, 16)
	args := make([]any, 0, 14)
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if req.Label != nil {
		sets = append(sets, "label = "+arg(*req.Label))
	}
	if req.Status != nil {
		sets = append(sets, "status = "+arg(*req.Status))
	}
	if req.ConcurrencyLimit != nil {
		sets = append(sets, "concurrency_limit = "+arg(*req.ConcurrencyLimit))
	}
	if req.FpSlotLimit != nil {
		sets = append(sets, "fp_slot_limit = "+arg(*req.FpSlotLimit))
	}
	if req.EffectiveAt != nil {
		sets = append(sets, "effective_at = "+arg(*req.EffectiveAt))
	}
	if req.ExpiresAt != nil {
		sets = append(sets, "expires_at = "+arg(*req.ExpiresAt))
	}
	if req.Tags != nil {
		tagsJSON, mErr := marshalCredentialTags(req.Tags)
		if mErr != nil {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid tags", nil)
			return
		}
		sets = append(sets, "tags = "+arg(tagsJSON)+"::jsonb")
	}
	if req.Notes != nil {
		sets = append(sets, "notes = "+arg(*req.Notes))
	}
	if req.BalanceUSD != nil {
		// Migration 721: a manual PATCH write is operator-calibrated evidence —
		// stamp it so balance_floor_guard.refreshBalance and probe_v2's
		// balance probe skip this row for the 24h manual-protection window
		// instead of silently overwriting the calibrated value with an API
		// read. Clearing balance_error mirrors "the operator just asserted a
		// known-good number".
		// R42 (2026-09-18 audit): stamp ONLY when the value actually changes.
		// The drawer form always carries balance_usd, so an unrelated edit
		// (tags/notes/label) used to flip source→manual and silently suspend
		// the automatic balance probes for 24h; re-asserting the unchanged
		// value keeps the row's existing provenance. The CASE compares the
		// OLD balance_usd (UPDATE SET right-hand sides see the pre-image).
		balArg := arg(*req.BalanceUSD)
		valueChanged := "balance_usd IS DISTINCT FROM " + balArg
		sets = append(sets,
			"balance_usd = "+balArg,
			"balance_source = CASE WHEN "+valueChanged+" THEN 'manual' ELSE balance_source END",
			"balance_last_checked_at = CASE WHEN "+valueChanged+" THEN NOW() ELSE balance_last_checked_at END",
			"balance_error = CASE WHEN "+valueChanged+" THEN NULL ELSE balance_error END",
		)
	}
	if req.PlanType != nil {
		sets = append(sets, "plan_type = "+arg(*req.PlanType), "plan_type_updated_at = NOW()")
	}
	if req.RoutingScope != nil {
		scope := normalizeRoutingScope(*req.RoutingScope)
		sets = append(sets, "routing_scope = "+arg(scope))
	}
	if req.ConcurrencyMode != nil {
		sets = append(sets, "concurrency_mode = "+arg(*req.ConcurrencyMode))
	}
	if req.RPMLimit != nil {
		sets = append(sets, "rpm_limit = "+arg(*req.RPMLimit))
	}
	if req.TPMLimit != nil {
		sets = append(sets, "tpm_limit = "+arg(*req.TPMLimit))
	}
	if req.MaxQueueDepth != nil {
		sets = append(sets, "max_queue_depth = "+arg(*req.MaxQueueDepth))
	}
	if req.MaxQueueWaitMS != nil {
		sets = append(sets, "max_queue_wait_ms = "+arg(*req.MaxQueueWaitMS))
	}
	if req.BalanceFloorUSD != nil {
		if *req.BalanceFloorUSD <= 0 {
			sets = append(sets, "balance_floor_usd = NULL")
		} else {
			sets = append(sets, "balance_floor_usd = "+arg(*req.BalanceFloorUSD))
		}
	}
	if req.QuotaFloorTokens != nil {
		if *req.QuotaFloorTokens <= 0 {
			sets = append(sets, "quota_floor_tokens = NULL")
		} else {
			sets = append(sets, "quota_floor_tokens = "+arg(*req.QuotaFloorTokens))
		}
	}
	if req.QuotaFloorPercent != nil {
		if *req.QuotaFloorPercent <= 0 {
			sets = append(sets, "quota_floor_percent = NULL")
		} else {
			sets = append(sets, "quota_floor_percent = "+arg(*req.QuotaFloorPercent))
		}
	}
	if req.BalanceExpiringUSD != nil {
		if *req.BalanceExpiringUSD <= 0 {
			sets = append(sets, "balance_expiring_usd = NULL")
			// Clearing the limited-time portion also clears a leftover expiry
			// unless the caller set an explicit one in the same PATCH. Without
			// this, balance_expires_at alone keeps HasBalanceSemantics() true
			// and silently switches a legacy credential to the new formula.
			// ★ Intentional (2027-01-01 audit P3-7): documented on the request
			// struct fields above; a PATCH without balance_expiring_usd leaves
			// balance_expires_at untouched.
			if req.BalanceExpiresAt == nil {
				sets = append(sets, "balance_expires_at = NULL")
			}
		} else {
			sets = append(sets, "balance_expiring_usd = "+arg(*req.BalanceExpiringUSD))
		}
	}
	if req.BalanceExpiresAt != nil {
		if *req.BalanceExpiresAt == "" {
			sets = append(sets, "balance_expires_at = NULL")
		} else {
			sets = append(sets, "balance_expires_at = "+arg(*req.BalanceExpiresAt)+"::timestamptz")
		}
	}
	if req.BalancePeriodValueUSD != nil {
		if *req.BalancePeriodValueUSD <= 0 {
			sets = append(sets, "balance_period_value_usd = NULL")
		} else {
			sets = append(sets, "balance_period_value_usd = "+arg(*req.BalancePeriodValueUSD))
		}
	}
	if req.BalanceSpendMode != nil {
		sets = append(sets, "balance_spend_mode = "+arg(*req.BalanceSpendMode))
	}
	if len(sets) == 0 {
		if err := tx.Commit(ctx); err != nil {
			writeInternalWriteErr(w, "commit", err)
			return
		}
		provider.InvalidateAllCandidateCache()
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{"credential_id": credID, "revision": currentRevision, "message": "updated"})
		return
	}

	// 2026-12-28: Composite mode validation for PATCH (partial update).
	// Determine the final mode and limits after this PATCH is applied.
	finalMode := currentMode.String
	if req.ConcurrencyMode != nil {
		finalMode = *req.ConcurrencyMode
	}
	if finalMode == "rpm_and_concurrent" {
		// Determine final rpm_limit
		finalRPM := int(0)
		if currentRPM.Valid {
			finalRPM = int(currentRPM.Int32)
		}
		if req.RPMLimit != nil {
			finalRPM = *req.RPMLimit
		}
		// Determine final concurrency_limit
		finalConc := int(0)
		if currentConcurrency.Valid {
			finalConc = int(currentConcurrency.Int32)
		}
		if req.ConcurrencyLimit != nil {
			finalConc = *req.ConcurrencyLimit
		}
		// Validate both > 0
		if finalRPM <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "rpm_and_concurrent mode requires rpm_limit > 0", nil)
			return
		}
		if finalConc <= 0 {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "rpm_and_concurrent mode requires concurrency_limit > 0", nil)
			return
		}
	}

	sets = append(sets, "updated_at = NOW()")
	args = append(args, credID, providerID)
	query := "UPDATE credentials SET " + strings.Join(sets, ", ") + fmt.Sprintf(" WHERE id = $%d AND provider_id = $%d RETURNING revision", len(args)-1, len(args))
	var revision int64
	if err := tx.QueryRow(ctx, query, args...).Scan(&revision); err != nil {
		writeInternalWriteErr(w, "update credential failed", err)
		return
	}
	if req.PlanType != nil && (!previousPlan.Valid || previousPlan.String != *req.PlanType) {
		if _, err := tx.Exec(ctx, `
			UPDATE credential_model_bindings cmb
			SET billing_mode = CASE WHEN $1 = 'token' THEN 'per_token' ELSE $1 END,
			    plan_type_origin = 'auto', updated_at = NOW()
			WHERE cmb.credential_id = $2 AND cmb.plan_type_origin = 'auto'`, *req.PlanType, credID); err != nil {
			writeInternalWriteErr(w, "cascade credential model bindings failed", err)
			return
		}
	}
	// Capture the fp_slot_limit change for the audit log. It is written
	// AFTER the main transaction commits (see below) so a failure in the
	// best-effort audit path can never roll back the credential update.
	// The previous code inserted into a non-existent `settings_history`
	// table inside the same transaction; that statement error aborted the
	// transaction and surfaced to the caller as "commit: ... rollback".
	var fpSlotAudit *settings.AuditEntry
	if req.FpSlotLimit != nil {
		actor := "admin"
		if v := r.Header.Get("X-Admin-User"); v != "" {
			actor = v
		}
		oldVal := "null"
		if currentFpSlot.Valid {
			oldVal = strconv.Itoa(int(currentFpSlot.Int32))
		}
		role := "admin"
		tenantID := "default"
		if ac := GetAuthContext(r); ac != nil {
			if ac.Role != "" {
				role = ac.Role
			}
			if ac.TenantID != "" {
				tenantID = ac.TenantID
			}
		}
		fpSlotAudit = &settings.AuditEntry{
			SettingKey:   fmt.Sprintf("credential:%d:fp_slot_limit", credID),
			TenantID:     tenantID,
			Action:       "update",
			OldValue:     json.RawMessage(fmt.Sprintf("%q", oldVal)),
			NewValue:     json.RawMessage(fmt.Sprintf("%q", strconv.Itoa(*req.FpSlotLimit))),
			OperatorUser: actor,
			OperatorRole: role,
			ClientIP:     clientIPFromRequest(r),
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeInternalWriteErr(w, "commit", err)
		return
	}
	if fpSlotAudit != nil {
		settings.WriteAudit(ctx, h.db, *fpSlotAudit)
	}
	provider.InvalidateAllCandidateCache()

	// 2026-08-26 hot-reload: when concurrency_limit changes, refresh the
	// in-process Limiter semaphore so the new capacity takes effect for
	// new in-flight requests within the same PATCH round-trip — no service
	// restart, no 30s candCache wait. Also clear every sticky binding that
	// points at this credential so new sessions can re-enter load
	// balancing (otherwise L2 sticky would still pin new sessions to the
	// previous credential for up to 60s).
	if h.limiter != nil && req.ConcurrencyLimit != nil {
		h.limiter.SetCredentialCapacity(providerID, credID, *req.ConcurrencyLimit)
	}
	if h.stickyCache != nil {
		if cleared, err := h.stickyCache.ClearForCredential(credID); err != nil {
			slog.Warn("sticky hot-reload: clear failed on credential PATCH",
				"credential_id", credID, "error", err)
		} else if cleared > 0 {
			slog.Info("sticky hot-reload: cleared bindings on credential PATCH",
				"credential_id", credID, "cleared", cleared)
		}
	}
	respPkg.WriteJSON(w, http.StatusOK, map[string]any{"credential_id": credID, "revision": revision, "message": "updated"})
}

// rotateCredentialPrimaryKey replaces one credential's primary secret without
// changing its identity or model bindings. The selected bound model is probed
// after commit so operators get immediate recovery evidence.
func (h *Handler) rotateCredentialPrimaryKey(w http.ResponseWriter, r *http.Request, providerID, credID int) {
	h.rotateCredentialPrimaryKeyWithOptions(w, r, providerID, credID, false)
}

func (h *Handler) rotateCredentialPrimaryKeyWithOptions(w http.ResponseWriter, r *http.Request, providerID, credID int, allowEmptyModel bool) {
	var req struct {
		APIKey       string `json:"api_key"`
		RawModelName string `json:"raw_model_name"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRotateCredentialPrimaryKeyBodyBytes)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(&req); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body", nil)
		return
	}
	apiKeyBlank := strings.TrimSpace(req.APIKey) == ""
	req.RawModelName = strings.TrimSpace(req.RawModelName)

	// 2026-09-07 本地托管供应商：占位凭据由系统自动管理，不允许轮转。
	// 放在入参校验之后 —— 无效输入的 400 语义与 DB 访问顺序保持与历史
	// 行为一致（TestRotateCredentialPrimaryKeyRejectsInvalidInputBeforeDB
	// 用 nil DB 验证"先校验后落库"契约）。
	if apiKeyBlank || (!allowEmptyModel && req.RawModelName == "") {
		if apiKeyBlank {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "api_key required", nil)
		} else {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "api_key and raw_model_name required", nil)
		}
		return
	}
	if isLocalKind(h.providerKindByID(r.Context(), providerID)) {
		respPkg.WriteJSONError(w, http.StatusBadRequest, errLocalCredentialImmutable, nil)
		return
	}

	encrypted, err := h.encryptCred([]byte(req.APIKey))
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "encryption failed", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "begin rotation failed", nil)
		return
	}
	defer func() {
		if rbErr := tx.Rollback(ctx); rbErr != nil && !strings.Contains(rbErr.Error(), "tx is closed") {
			slog.Warn("credential primary key rotation rollback failed", "credential_id", credID, "error", rbErr)
		}
	}()

	if req.RawModelName != "" {
		var bindingExists bool
		err = tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1
				FROM credentials c
				JOIN credential_model_bindings cmb ON cmb.credential_id = c.id
				JOIN provider_models pm ON pm.id = cmb.provider_model_id
				WHERE c.id = $1
				  AND c.provider_id = $2
				  AND pm.provider_id = c.provider_id
				  AND pm.raw_model_name = $3
				FOR UPDATE OF c, cmb, pm
			)`, credID, providerID, req.RawModelName).Scan(&bindingExists)
		if err != nil {
			writeInternalErr(w, "validate model binding failed", err)
			return
		}
		if !bindingExists {
			respPkg.WriteJSONError(w, http.StatusBadRequest, "raw_model_name is not bound to credential", nil)
			return
		}
	}

	tag, err := tx.Exec(ctx, `
		UPDATE credentials
		SET secret_ciphertext = $1, updated_at = NOW()
		WHERE id = $2
		  AND provider_id = $3
		  AND status NOT IN ('deleted', 'disabled')`, encrypted, credID, providerID)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "rotate primary key failed", nil)
		return
	}
	if tag.RowsAffected() == 0 {
		respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found", nil)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		respPkg.WriteJSONError(w, http.StatusInternalServerError, "commit rotation failed", nil)
		return
	}

	provider.InvalidateCredentialKeyCache(credID)
	provider.InvalidateCandidateCacheForCredential(credID)
	provider.ResetKeyRotatorForCredential(credID)
	h.writeAuditLog(r, "credential.primary_key_rotated", "credential", credID, map[string]any{
		"provider_id":         providerID,
		"raw_model_name":      req.RawModelName,
		"primary_key_rotated": true,
	})

	probeStatus := h.queueCredentialRotationProbe(credID, req.RawModelName)
	respPkg.WriteJSON(w, http.StatusAccepted, map[string]any{
		"message":      "primary key rotated",
		"probe_status": probeStatus,
		"probe_queued": probeStatus == "queued",
	})
}

func (h *Handler) queueCredentialRotationProbe(credID int, rawModelName string) string {
	if h.modelProbe == nil {
		return "not_configured"
	}
	if err := h.modelProbe.SubmitManualProbe(credID, rawModelName); err != nil {
		slog.Warn("credential primary key rotation probe submission failed",
			"credential_id", credID,
			"model", rawModelName,
			"error", err,
		)
		return "queue_unavailable"
	}
	return "queued"
}

// deleteCredential 软删除凭据（status → 'deleted'）。
//
// 2026-08-31 operator request: 凭据删除后将状态置为 'deleted'，在所有
// 列表中不再出现。区别于 updateCredential 将 status 置为 'disabled'：
// 'disabled' 仍可在 UI 的"已停用"分组内恢复；'deleted' 是终态，列表
// 端点（listCredentials / listProviders / v_routable_credential_models）
// 一律通过 status = 'active' 过滤自然排除它。model_offers、credential_keys
// 等子表保留行以维持 FK 与历史日志完整。
//
// 同步失效候选缓存、清理 sticky 路由、并写一条 routing_audit_log 记录
// 终态来源（管理员 / API key / 触发的具体路径）。
func (h *Handler) deleteCredential(w http.ResponseWriter, r *http.Request, providerID, credID int) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// 2026-08-31: 软删除 → status='deleted' + lifecycle_status='retired'。
	// 只改 status 不够：domains/credential、providerprofile 等域代码以
	// lifecycle_status='active' 为存活判据，batchRecover 等后台任务也按
	// lifecycle 过滤。两轴同时置终态，任一过滤路径都不会再命中。
	// 仅当当前 status 不是 'deleted' 时执行 UPDATE，避免重复点击产生
	// 空 audit 行。
	tag, err := h.db.Exec(ctx, `
		UPDATE credentials
		SET status = 'deleted',
		    lifecycle_status = 'retired',
		    updated_at = NOW()
		WHERE id = $1
		  AND provider_id = $2
		  AND status <> 'deleted'
	`, credID, providerID)
	if err != nil {
		writeInternalWriteErr(w, "delete failed", err)
		return
	}
	if tag.RowsAffected() == 0 {
		// 已是 'deleted' 状态；幂等返回 200，避免前端重复点按钮报错。
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{
			"message":       "already deleted",
			"credential_id": credID,
		})
		return
	}

	provider.InvalidateAllCandidateCache()
	provider.InvalidateCredentialKeyCache(credID)
	provider.ResetKeyRotatorForCredential(credID)
	if h.stickyCache != nil {
		if cleared, scErr := h.stickyCache.ClearForCredential(credID); scErr != nil {
			slog.Warn("deleteCredential: clear sticky failed", "credential_id", credID, "error", scErr)
		} else if cleared > 0 {
			slog.Info("deleteCredential: cleared sticky bindings", "credential_id", credID, "cleared", cleared)
		}
	}

	h.writeAuditLog(r, "credential.deleted", "credential", credID, map[string]any{
		"provider_id":  providerID,
		"soft_deleted": true,
		"new_status":   "deleted",
	})

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"message":       "deleted",
		"credential_id": credID,
		"new_status":    "deleted",
	})
}

// resetCredentialFpSlots clears all fingerprint slots for a credential.
// POST /api/providers/{provider_id}/credentials/{cred_id}/reset-fp-slots
func (h *Handler) resetCredentialFpSlots(w http.ResponseWriter, r *http.Request, providerID, credID int) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	if h.fpSlots == nil || !h.fpSlots.Enabled() {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "fingerprint slots not enabled", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	// Fetch credential to get fp_slot_limit (the fingerprint pool size).
	// This is conceptually independent from concurrency_limit — see
	// EffectiveFpSlotLimit for the distinction.
	var fpSlotLimit *int
	var tenantID string
	err := h.db.QueryRow(ctx, `
		SELECT fp_slot_limit, COALESCE(tenant_id, 'default')
		FROM credentials
		WHERE id = $1 AND provider_id = $2
	`, credID, providerID).Scan(&fpSlotLimit, &tenantID)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found", nil)
		return
	}

	// Reset all slots
	deletedSlots, deletedPins, err := h.fpSlots.ResetSlotsForTenant(ctx, credID, fpSlotLimit, tenantID)
	if err != nil {
		slog.Error("reset fp slots failed", "credential_id", credID, "error", err)
		writeInternalErr(w, "reset failed", err)
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"message":       "reset completed",
		"deleted_slots": deletedSlots,
		"deleted_pins":  deletedPins,
	})
}

// releaseCredentialFpSlot releases a single fingerprint slot (and its pin)
// for a credential. Used by the admin UI "释放槽位" button to free up a
// specific occupied slot without affecting other slots.
//
// POST /api/providers/{provider_id}/credentials/{cred_id}/release-fp-slot
func (h *Handler) releaseCredentialFpSlot(w http.ResponseWriter, r *http.Request, providerID, credID int) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	if h.fpSlots == nil || !h.fpSlots.Enabled() {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "fingerprint slots not enabled", nil)
		return
	}

	var body struct {
		SlotIndex int `json:"slot_index"`
	}
	if err := readJSONRequired(r, &body); err != nil {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "invalid body: "+err.Error(), nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var tenantID string
	if err := h.db.QueryRow(ctx, `
		SELECT COALESCE(tenant_id, 'default')
		FROM credentials
		WHERE id = $1 AND provider_id = $2
	`, credID, providerID).Scan(&tenantID); err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found", nil)
		return
	}

	released, err := h.fpSlots.ReleaseSlotForTenant(ctx, credID, body.SlotIndex, tenantID)
	if err != nil {
		slog.Error("release fp slot failed", "credential_id", credID, "slot_index", body.SlotIndex, "error", err)
		writeInternalErr(w, "release failed", err)
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"message":    "slot released",
		"released":   released,
		"slot_index": body.SlotIndex,
	})
}

// getCredentialFpSlotStats returns detailed fingerprint slot statistics for
// monitoring and diagnostics.
//
// GET /api/providers/{provider_id}/credentials/{cred_id}/fp-slot-stats
//
// Returns per-slot details including holder identifier, remaining TTL, and
// the session title (if known) for human-readable display. Used to diagnose
// issues like the "minimax-m3 alternating success/failure" pattern where
// a session repeatedly bounces between credentials.
func (h *Handler) getCredentialFpSlotStats(w http.ResponseWriter, r *http.Request, providerID, credID int) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	if h.fpSlots == nil || !h.fpSlots.Enabled() {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "fingerprint slots not enabled", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	var fpSlotLimit *int
	var tenantID string
	err := h.db.QueryRow(ctx, `
		SELECT fp_slot_limit, COALESCE(tenant_id, 'default')
		FROM credentials
		WHERE id = $1 AND provider_id = $2
	`, credID, providerID).Scan(&fpSlotLimit, &tenantID)
	if err != nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found", nil)
		return
	}

	limit, holders, details, healthySlots := h.fpSlots.DetailedStatsForTenant(ctx, credID, fpSlotLimit, tenantID)

	if limit == nil {
		respPkg.WriteJSON(w, http.StatusOK, map[string]any{
			"credential_id": credID,
			"unlimited":     true,
			"message":       "credential has no fingerprint slot limit",
		})
		return
	}

	// Look up session titles for each holder (best-effort; missing title
	// means the session has not generated one yet — show the holder ID).
	titleMap := h.lookupSessionTitles(ctx, holders)

	// Enrich details with session titles so the UI can render readable tooltips.
	type enrichedDetail struct {
		credentialfpslot.SlotDetail
		SessionTitle string `json:"session_title,omitempty"`
		SessionID    string `json:"session_id,omitempty"`
	}
	enrichedDetails := make([]enrichedDetail, len(details))
	for i, d := range details {
		ed := enrichedDetail{SlotDetail: d}
		if d.Holder != "" {
			ed.SessionID = d.Holder
			if title, ok := titleMap[d.Holder]; ok && title != "" {
				ed.SessionTitle = title
			}
		}
		enrichedDetails[i] = ed
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"credential_id":  credID,
		"slot_limit":     *limit,
		"healthy_slots":  healthySlots,
		"occupied_slots": len(holders),
		"free_slots":     *limit - healthySlots,
		"holders":        holders,
		"details":        enrichedDetails,
	})
}

// lookupSessionTitles queries session_titles in bulk for the given holders
// (typically 1-5 entries per credential) so the UI can render readable
// tooltips. Returns holder -> title mapping; missing entries are simply
// absent from the map.
func (h *Handler) lookupSessionTitles(ctx context.Context, holders []string) map[string]string {
	result := make(map[string]string, len(holders))
	if len(holders) == 0 || h.db == nil {
		return result
	}
	rows, err := h.db.Query(ctx, `
		SELECT scoped_session_id, title
		FROM session_titles
		WHERE scoped_session_id = ANY($1)
	`, holders)
	if err != nil {
		slog.Debug("lookupSessionTitles query failed", "error", err)
		return result
	}
	defer rows.Close()
	for rows.Next() {
		var sid, title string
		if err := rows.Scan(&sid, &title); err != nil {
			warnRowSkip("credentials.lookupSessionTitles", err)
			continue
		}
		result[sid] = title
	}
	// 显式 best-effort（函数头注：缺失条目只是不出现）：标题富化降级留痕。
	if rerr := rows.Err(); rerr != nil {
		slog.Debug("lookupSessionTitles iteration aborted; titles incomplete", "error", rerr)
	}
	return result
}

// getProviderErrorStats 返回指定 provider 的错误统计。
// 审计修复 (2026-08-30)：P1-8 - Admin API 错误统计展示
//
// GET /admin/providers/{id}/error-stats?hours=24&limit=100
//
// 查询参数：
//   - hours: 统计时间范围（小时），默认 24
//   - limit: 返回记录数限制，默认 100
//   - resolved: 是否只显示已解决的错误（true/false/all），默认 all
func (h *Handler) getProviderErrorStats(w http.ResponseWriter, r *http.Request, providerID int) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}

	// 解析查询参数（带边界校验）
	hours := 24
	if hoursStr := r.URL.Query().Get("hours"); hoursStr != "" {
		if parsed, err := strconv.Atoi(hoursStr); err == nil && parsed > 0 && parsed <= 720 {
			hours = parsed
		} else {
			slog.Debug("getProviderErrorStats: invalid hours, using default",
				"input", hoursStr, "default", 24)
		}
	}

	limit := 100
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if parsed, err := strconv.Atoi(limitStr); err == nil && parsed > 0 && parsed <= 1000 {
			limit = parsed
		} else {
			slog.Debug("getProviderErrorStats: invalid limit, using default",
				"input", limitStr, "default", 100)
		}
	}

	resolvedFilter := r.URL.Query().Get("resolved") // "true", "false", "all"
	if resolvedFilter == "" {
		resolvedFilter = "all"
	}

	// 2026-09-01 (P0-1 24h-audit round2): optional credential attribution
	// filter. provider_error_details.credential_id was added by migration 639.
	// Empty / invalid / "all" → aggregate every credential (previous
	// behaviour). Valid ints narrow the result to that credential only.
	//
	// R75（2026-10-01）更正：本注释原文写「which is what the credential-detail
	// panel needs ("this credential's errors")」——**这句是错的**，读端曾据此
	// 被认定已闭环。实际前端凭据详情页（web/src/views/provider-detail/
	// ErrorDetailTab.vue → api/vendor-credential-error.ts）调的是
	// GET /api/vendors/credentials/{id}/error-detail，SQL 读 supplier_errors_unified
	// 与 candidate_failure_logs_unified，从不调用本端点。
	// 全仓检索确认本端点零调用方（非测试代码中 "error-stats" 仅出现在
	// providers.go 的路由 case 与本注释）。因此 provider_error_details 的
	// 唯一生产读端就是这里，而它当前没有 UI 消费方——聚合管线本身在跑、
	// 数据在写、但没有面板读。是否下线聚合器、或把本端点接进凭据详情页，
	// 属产品裁决（见 45 号报告 §8），此处只把事实钉准，不擅自删接口。
	credentialFilter := r.URL.Query().Get("credential_id")
	if credentialFilter != "" && credentialFilter != "all" {
		if parsed, err := strconv.Atoi(credentialFilter); err != nil || parsed <= 0 {
			slog.Debug("getProviderErrorStats: invalid credential_id, aggregating all",
				"input", credentialFilter)
			credentialFilter = ""
		}
	} else {
		credentialFilter = ""
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	// 验证 provider 存在性（与 getProvider 保持一致语义）
	var exists bool
	if err := h.db.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM providers WHERE id = $1 AND tenant_id = 'default' AND deleted_at IS NULL)`,
		providerID).Scan(&exists); err != nil {
		slog.Error("getProviderErrorStats: provider existence check failed",
			"provider_id", providerID, "error", err)
		writeInternalErr(w, "query failed", err)
		return
	}
	if !exists {
		respPkg.WriteJSONError(w, http.StatusNotFound, "provider not found", nil)
		return
	}

	// 参数化 SQL：所有用户输入通过 $N 传递，无字符串拼接
	// credential_id 过滤（2026-09-01 P0-1）：$5 为空时聚合全部凭据；非空时
	// 按 provider_error_details.credential_id::text 精确匹配（迁移 639 新列，
	// TEXT 类型，来源 candidate_failure_logs_hot.credential_id::text）。
	//
	// RLS Phase 2 适配 (R41 P1-3): provider_error_details 的 policy 是
	// `(current_role=super_admin OR bypass_rls=true OR tenant_id=current_tenant)`，
	// 但 admin handler 是跨租户面板（provider 维度非租户维度），必须显式事务 +
	// super_admin/bypass 旁路（setAllTenantGUC）。
	query := `
		SELECT
			model_name,
			endpoint,
			credential_id::text,
			error_type,
			error_code,
			error_message,
			aggregation_bucket,
			occurrences,
			first_seen_at,
			last_seen_at,
			resolved,
			created_at,
			updated_at
		FROM provider_error_details
		WHERE provider_id = $1
		  AND aggregation_bucket >= NOW() - ($3 * INTERVAL '1 hour')
		  AND ($4 = 'all' OR resolved = ($4 = 'true'))
		  AND ($5 = '' OR credential_id::text = $5)
		ORDER BY last_seen_at DESC, occurrences DESC
		LIMIT $2
	`

	type errorStat struct {
		ModelName         string    `json:"model_name"`
		Endpoint          string    `json:"endpoint"`
		CredentialID      *string   `json:"credential_id"` // 迁移639前的历史行为 NULL
		ErrorType         string    `json:"error_type"`
		ErrorCode         *string   `json:"error_code"`
		ErrorMessage      string    `json:"error_message"`
		AggregationBucket time.Time `json:"aggregation_bucket"`
		Occurrences       int       `json:"occurrences"`
		FirstSeenAt       time.Time `json:"first_seen_at"`
		LastSeenAt        time.Time `json:"last_seen_at"`
		Resolved          bool      `json:"resolved"`
		CreatedAt         time.Time `json:"created_at"`
		UpdatedAt         time.Time `json:"updated_at"`
	}

	var stats []errorStat
	err := withAllTenantReadOnlyTx(ctx, h.db, func(tx pgx.Tx) error {
		rows, qerr := tx.Query(ctx, query, providerID, limit, hours, resolvedFilter, credentialFilter)
		if qerr != nil {
			return qerr
		}
		defer rows.Close()

		for rows.Next() {
			var s errorStat
			if serr := rows.Scan(
				&s.ModelName,
				&s.Endpoint,
				&s.CredentialID,
				&s.ErrorType,
				&s.ErrorCode,
				&s.ErrorMessage,
				&s.AggregationBucket,
				&s.Occurrences,
				&s.FirstSeenAt,
				&s.LastSeenAt,
				&s.Resolved,
				&s.CreatedAt,
				&s.UpdatedAt,
			); serr != nil {
				slog.Warn("getProviderErrorStats scan failed", "error", serr)
				continue
			}
			stats = append(stats, s)
		}

		// 审计修复 (2026-08-30)：检查迭代过程中的错误
		// R16 (2026-09-12)：升级为 500——与 provider_models.go:129 确立的
		// "500 优于静默截断"约定一致，凭据错误统计不完整时不得伪装为完整。
		if rerr := rows.Err(); rerr != nil {
			slog.Error("getProviderErrorStats rows iteration error",
				"provider_id", providerID, "error", rerr)
			return rerr
		}
		return nil
	})
	if err != nil {
		// SQL 错误或迭代错误都映射为 500——与原行为一致（保持原错误日志口径）。
		slog.Error("getProviderErrorStats failed", "provider_id", providerID, "error", err)
		writeInternalErr(w, "provider error stats query failed", err)
		return
	}

	if stats == nil {
		stats = []errorStat{}
	}

	// 统计汇总
	var totalOccurrences int64
	resolvedCount := 0
	for _, s := range stats {
		totalOccurrences += int64(s.Occurrences)
		if s.Resolved {
			resolvedCount++
		}
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"provider_id":       providerID,
		"time_range_hours":  hours,
		"credential_id":     nilIfEmpty(credentialFilter),
		"total_errors":      len(stats),
		"total_occurrences": totalOccurrences,
		"resolved_count":    resolvedCount,
		"unresolved_count":  len(stats) - resolvedCount,
		"errors":            stats,
	})
}
