package admin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// =============================================================================
// 2026-07-12: 应急诊断接口 — 连续异常时管理员手动恢复用
// 返回：错误现象 + 最近的 log + 同一 credential 的所有可用供应商 + 推荐恢复动作
// =============================================================================

type diagFailure struct {
	RequestID   string    `json:"request_id"`
	ClientModel string    `json:"client_model"`
	Ts          time.Time `json:"ts"`
	ErrorKind   string    `json:"error_kind"`
	Status      string    `json:"status"`
	Provider    int       `json:"provider_id"`
}

type diagBinding struct {
	RawModelName         string     `json:"raw_model_name"`
	ProviderID           int        `json:"provider_id"`
	ProviderCode         string     `json:"provider_code"`
	Available            bool       `json:"available"`
	UnavailableReason    string     `json:"unavailable_reason"`
	UnavailableRecoverAt *time.Time `json:"unavailable_recover_at,omitempty"`
}

type diagCredential struct {
	CredentialID        int           `json:"credential_id"`
	Label               string        `json:"label"`
	ProviderID          int           `json:"provider_id"`
	ProviderCode        string        `json:"provider_code"`
	AvailabilityState   string        `json:"availability_state"`
	HealthStatus        string        `json:"health_status"`
	StateReasonCode     string        `json:"state_reason_code"`
	StateReasonDetail   string        `json:"state_reason_detail"`
	CircuitState        string        `json:"circuit_state"`
	ConsecutiveFailures int           `json:"consecutive_failures"`
	BalanceUSD          *float64      `json:"balance_usd,omitempty"`
	Bindings            []diagBinding `json:"bindings"`
	RecentFailures      []diagFailure `json:"recent_failures"`
	RecentFailuresCount int           `json:"recent_failures_count"`
	Analysis            string        `json:"analysis"`
	Recommendation      string        `json:"recommendation"`
	Recoverable         bool          `json:"recoverable"`
}

// handleCredentialDiagnostic 诊断指定 credential 当前状态
// GET /api/admin/diagnostics/credential?id={credID}&minutes=15
func (h *Handler) handleCredentialDiagnostic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	q := r.URL.Query()
	credIDStr := q.Get("id")
	credID, err := strconv.Atoi(credIDStr)
	if err != nil || credID <= 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "missing or invalid id query parameter", nil)
		return
	}
	minutes := 15
	if m := q.Get("minutes"); m != "" {
		if v, err := strconv.Atoi(m); err == nil && v > 0 && v <= 1440 {
			minutes = v
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	diag, err := buildCredentialDiagnostic(ctx, h.db, credID, minutes)
	if err != nil {
		writeInternalErr(w, "diagnostic failed", err)
		return
	}
	if diag == nil {
		respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found", nil)
		return
	}
	respPkg.WriteJSON(w, http.StatusOK, diag)
}

func buildCredentialDiagnostic(ctx context.Context, db *pgxpool.Pool, credID, minutes int) (*diagCredential, error) {
	d := &diagCredential{
		CredentialID:   credID,
		Bindings:       []diagBinding{},
		RecentFailures: []diagFailure{},
	}
	// 1. credentials 表
	err := db.QueryRow(ctx, `
		SELECT c.label, c.provider_id, p.code, c.availability_state, c.health_status,
		       COALESCE(c.state_reason_code,''), COALESCE(c.state_reason_detail,''),
		       c.circuit_state, c.consecutive_failures, c.balance_usd
		FROM credentials c JOIN providers p ON p.id = c.provider_id
		WHERE c.id = $1
	`, credID).Scan(&d.Label, &d.ProviderID, &d.ProviderCode, &d.AvailabilityState,
		&d.HealthStatus, &d.StateReasonCode, &d.StateReasonDetail,
		&d.CircuitState, &d.ConsecutiveFailures, &d.BalanceUSD)
	if err != nil {
		return nil, fmt.Errorf("credential lookup: %w", err)
	}

	// 2. 同 credential 的所有 binding
	rows, err := db.Query(ctx, `
		SELECT pm.raw_model_name, cmb.provider_id, p.code,
		       cmb.available, COALESCE(cmb.unavailable_reason,''), cmb.unavailable_recover_at
		FROM credential_model_bindings cmb
		JOIN provider_models pm ON pm.id = cmb.provider_model_id
		JOIN providers p ON p.id = cmb.provider_id
		WHERE cmb.credential_id = $1
		ORDER BY pm.raw_model_name
	`, credID)
	// 查询失败/迭代中断都只降级（binding 缺席 → 恢复建议缺依据），但必须
	// 留痕：静默空 bindings 会让"只有一条 provider 坏了"的结论看起来成立。
	if err != nil {
		slog.Warn("credential diagnostic: bindings query failed; section absent", "credential_id", credID, "error", err)
	} else {
		defer rows.Close()
		for rows.Next() {
			var b diagBinding
			if err := rows.Scan(&b.RawModelName, &b.ProviderID, &b.ProviderCode,
				&b.Available, &b.UnavailableReason, &b.UnavailableRecoverAt); err == nil {
				d.Bindings = append(d.Bindings, b)
			} else {
				warnRowSkip("diagnostics.credential.bindings", err)
			}
		}
		if err := rows.Err(); err != nil {
			slog.Warn("credential diagnostic: bindings rows iteration aborted; section truncated", "credential_id", credID, "error", err)
		}
	}

	// 3. 最近失败记录
	// 2026-10-13 S3 波 2（停写切换）：原实现只读 _request_logs_hot，双重盲区
	// ——停写后新失败不进 hot；窗口 >8h 时本就超出 hot 保留期。改读
	// canonical 视图：request_status 在会话臂是派生表达式（success/error_kind
	// 口径，'failure' 语义与 v1 对齐），其余列全在 118 列契约内。
	frows, err := db.Query(ctx, `
		SELECT request_id, client_model, ts, error_kind, COALESCE(request_status::text,''), provider_id
		FROM request_logs_with_current_month
		WHERE credential_id = $1 AND lower(COALESCE(request_status, '')) = 'failure'
		  AND ts > now() - make_interval(mins => $2::int)
		ORDER BY ts DESC LIMIT 20
	`, credID, minutes)
	if err != nil {
		slog.Warn("credential diagnostic: recent failures query failed; section absent", "credential_id", credID, "error", err)
	} else {
		defer frows.Close()
		for frows.Next() {
			var f diagFailure
			if err := frows.Scan(&f.RequestID, &f.ClientModel, &f.Ts,
				&f.ErrorKind, &f.Status, &f.Provider); err == nil {
				d.RecentFailures = append(d.RecentFailures, f)
			} else {
				warnRowSkip("diagnostics.credential.recentFailures", err)
			}
		}
		// 同上：只降级不失败，但 RecentFailuresCount 会被低估成 0。
		if err := frows.Err(); err != nil {
			slog.Warn("credential diagnostic: recent failures rows iteration aborted; section truncated", "credential_id", credID, "error", err)
		}
	}
	d.RecentFailuresCount = len(d.RecentFailures)

	// 4. 推导分析与建议
	d.Analysis, d.Recommendation, d.Recoverable = analyzeDiag(d, minutes)

	return d, nil
}

func analyzeDiag(d *diagCredential, minutes int) (analysis, recommendation string, recoverable bool) {
	// 收集
	unavailBindings := 0
	for _, b := range d.Bindings {
		if !b.Available || b.UnavailableRecoverAt != nil {
			unavailBindings++
		}
	}

	switch {
	case d.AvailabilityState == "auth_failed":
		return "API key 无效或已被吊销（auth_failed）",
			"请检查 provider 后台是否提示 key 失效；更新 key 后调用 force-recover 重置。", false
	case strings.Contains(d.StateReasonDetail, "balance") || strings.Contains(d.StateReasonDetail, "billing"):
		return "上游余额/订阅耗尽（balance/billing）",
			"请充值或检查订阅；恢复后调用 force-recover。", true
	case d.AvailabilityState == "suspended":
		return "凭据被人工暂停（suspended）",
			"调用 admin suspend 端点解除暂停，或新建凭据替换。", false
	case d.AvailabilityState == "rate_limited":
		return "上游限流中（rate_limited）",
			"等待 provider 限流恢复（通常 1-5 分钟），或切换到其他供应商。", true
	case d.CircuitState == "open":
		return fmt.Sprintf("本地熔断已打开（consecutive_failures=%d）", d.ConsecutiveFailures),
			"如上游已恢复，调用 force-recover 立即重置。", true
	case d.CircuitState == "half_open":
		return "熔断器半开探测中",
			"等待下一次探测结果；如需立刻恢复，可调用 force-recover。", true
	case unavailBindings == len(d.Bindings) && len(d.Bindings) > 0:
		return "该凭据的所有模型绑定都被标记为不可用",
			"调用 force-recover 同时清空 credential 与 binding 状态。", true
	case d.RecentFailuresCount >= 5 && d.HealthStatus == "warning":
		return fmt.Sprintf("最近 %d 分钟内 %d 次失败，路由已触发冷却", minutes, d.RecentFailuresCount),
			"如上游实际可用，调用 force-recover 即可恢复；否则检查上游日志。", true
	case d.RecentFailuresCount >= 5:
		return fmt.Sprintf("最近 %d 分钟内 %d 次失败（高频异常）", minutes, d.RecentFailuresCount),
			"调用 force-recover 重置熔断与 binding；并查看上游可用性。", true
	case d.RecentFailuresCount >= 3:
		return fmt.Sprintf("最近 %d 分钟内 %d 次失败，疑似间歇性故障", minutes, d.RecentFailuresCount),
			"继续观察；如失败持续上升再 force-recover。", true
	default:
		return "凭据状态正常，无显著异常",
			"无需操作；如个别请求仍失败，请检查 request_id 的具体日志。", true
	}
}

// ForceRecoverCredential 是「单凭据立即恢复」的**单一真源**实现。
//
//	★ 2026-11-21 错误处理手册轮抽出：此前逻辑只活在 HTTP handler 里，
//	  错误处理手册的 call_admin_api 闭集要调同一套恢复链（credentials /
//	  bindings / probe_state / node_probe_state + 路由缓存失效 + 进程内
//	  key 缓存/熔断复位），再抄一份就是「同一条规定写两份」的漂移温床。
//
//	返回值 steps 是人类可读的步骤摘要（执行留痕用）；错误分两类：
//	  ErrForceRecoverNotFound = 凭据不存在 / 非 active（调用方可安全回显）。
//	★ 有意**不产旧值快照**：恢复类动作是幂等的「状态机重置」，运行时
//	  会再收敛；按时点快照回滚反而会把后来 legitimately 变化的运行态
//	  打回旧值（TOCTOU）⇒ 本动作声明为不可回滚（留痕照记）。
func (h *Handler) ForceRecoverCredential(ctx context.Context, credID int64) ([]string, error) {
	if h.db == nil {
		return nil, fmt.Errorf("admin handler has no db (not wired in this process)")
	}
	var steps []string

	// 1. 清 credential。R16 (2026-09-12): guard lifecycle_status — archived /
	// disabled credentials must not be resurrected by a diagnostic click.
	tag, err := h.db.Exec(ctx, `
		UPDATE credentials
		SET availability_state = 'ready',
		    availability_recover_at = NULL,
		    circuit_state = 'closed',
		    consecutive_failures = 0,
		    state_reason_code = NULL,
		    state_reason_detail = 'admin force-recover via diagnostic',
		    state_updated_at = now()
		WHERE id = $1 AND lifecycle_status = 'active'
	`, credID)
	if err != nil {
		return steps, fmt.Errorf("credential update failed: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return steps, ErrForceRecoverNotFound
	}
	steps = append(steps, fmt.Sprintf("credentials[%d] availability_state=ready, circuit closed", credID))

	// 2. 清该 credential 的所有 binding
	if _, err := h.db.Exec(ctx, `
		UPDATE credential_model_bindings SET
		    available = true,
		    unavailable_reason = NULL,
		    unavailable_at = NULL,
		    unavailable_recover_at = NULL,
		    updated_at = now()
		WHERE credential_id = $1
	`, credID); err != nil {
		return steps, fmt.Errorf("binding update failed: %w", err)
	}
	steps = append(steps, "credential_model_bindings reset available=true")

	// 3. 清 model_probe_state 中 recovering 状态
	if _, err := h.db.Exec(ctx, `
		UPDATE model_probe_state SET
		    state = 'healthy_confirmed',
		    consecutive_successes = 5,
		    consecutive_failures = 0,
		    next_retry_at = now() + interval '4 hours',
		    last_state_change_at = now()
		WHERE credential_id = $1 AND state IN ('recovering', 'unknown', 'suspicious')
	`, credID); err != nil {
		return steps, fmt.Errorf("probe state update failed: %w", err)
	}
	steps = append(steps, "model_probe_state recovering/unknown/suspicious -> healthy_confirmed")

	// 3.5 R36 (2026-09-17 audit): the reset must clear BOTH probe systems —
	// v_routable gates on node_probe_state (node_probe_failed), so resetting
	// only the legacy table left the binding blocked despite "修复成功".
	// Same dual-clear contract as force_enable (admin/routing.go).
	if _, err := h.db.Exec(ctx, `
		UPDATE node_probe_state SET
		    last_direct_ok    = TRUE,
		    last_gateway_ok   = TRUE,
		    last_err_code     = NULL,
		    last_err_detail   = NULL,
		    next_retry_at     = now(),
		    next_retry_seconds = 0,
		    consecutive_failures = 0,
		    paused            = FALSE,
		    in_flight_until   = NULL,
		    updated_at        = now()
		WHERE credential_id = $1 AND last_direct_ok = FALSE
	`, credID); err != nil {
		return steps, fmt.Errorf("node probe state update failed: %w", err)
	}
	steps = append(steps, "node_probe_state last_direct_ok=false rows cleared")

	// 4. invalidate routing caches (触发路由器重载)
	invalidateRoutingCaches(ctx, h.db, "credentials", int(credID))
	steps = append(steps, "routing caches invalidated")

	// R16 (2026-09-12): also drop the in-process key cache / key-rotator
	// health so the "已重置" promise is true immediately instead of waiting
	// ≤5min for the in-memory circuit + fpslot state to converge
	// (mirrors applyForceEnable's recovery chain).
	provider.InvalidateCredentialKeyCache(int(credID))
	provider.ResetKeyRotatorForCredential(int(credID))
	steps = append(steps, "in-process key cache / key rotator reset")

	// R21 (2026-09-13) audit P2: the comment above claimed to mirror
	// applyForceEnable's recovery chain but skipped resetInMemoryNodeState —
	// in-memory circuit cooling / fpslot cooldown kept filtering the node for
	// up to ~5 min after a "successful" recovery click.
	var providerID int
	if err := h.db.QueryRow(ctx, `SELECT provider_id FROM credentials WHERE id = $1`, credID).Scan(&providerID); err == nil {
		h.resetInMemoryNodeState(ctx, int(credID), providerID, "", true)
		steps = append(steps, "in-memory node circuit state reset")
	}
	return steps, nil
}

// ErrForceRecoverNotFound：凭据不存在或非 active（lifecycle_status 守卫）。
var ErrForceRecoverNotFound = errors.New("credential not found or not active")

// handleForceRecoverSingle 单凭据立即恢复
// POST /api/admin/diagnostics/credential/force-recover?id={credID}
func (h *Handler) handleForceRecoverSingle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		respPkg.WriteJSONError(w, http.StatusMethodNotAllowed, "method not allowed", nil)
		return
	}
	credID, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || credID <= 0 {
		respPkg.WriteJSONError(w, http.StatusBadRequest, "missing or invalid id query parameter", nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	steps, err := h.ForceRecoverCredential(ctx, int64(credID))
	if err != nil {
		if errors.Is(err, ErrForceRecoverNotFound) {
			respPkg.WriteJSONError(w, http.StatusNotFound, "credential not found or not active", nil)
			return
		}
		writeInternalWriteErr(w, "force-recover failed", err)
		return
	}

	respPkg.WriteJSON(w, http.StatusOK, map[string]any{
		"triggered":             true,
		"credential_id":         credID,
		"timestamp":             time.Now().UTC().Format(time.RFC3339),
		"message":               "凭据已强制恢复，credential / binding / probe_state 已重置",
		"steps":                 steps,
		"key_cache_invalidated": true,
		"key_rotator_reset":     true,
	})
}
