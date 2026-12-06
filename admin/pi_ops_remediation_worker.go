package admin

// PI 分析「运维面动作」的 HTTP 端点 + 后台自动应用 worker（2026-12-04 运维自动化轮）。
//
// ★ 状态存哪里（**零 schema 变更**）：
//
//	error_analysis_results 已有 metadata JSONB 列（971 建出），**全仓零写入方**
//	⇒ 本文件把运维动作的应用状态写在 metadata->'ops_remediation' 下：
//
//	  {
//	    "applied": true,
//	    "applied_at": "2026-12-04T10:00:00Z",
//	    "applied_by": "auto" | "manual:<user>",
//	    "records": [ {action, target, old, new, reason, applied_by}, ... ]
//	  }
//
//	★ 为什么不复用 auto_applied / applied_actions（979 那三列）：
//	  它们是**规则类**修复（ApplyFix/RevertFix）的账本。两个通道共用一组列
//	  ⇒ 「应用了 PI 规则」与「降级了生产凭据」在审计上再也分不开，
//	  且 revert 时分不清该恢复规则还是该恢复凭据 ⇒ 必须分开记账。
//	★ 为什么不新增迁移：新增一列要走「投递六点」（canonical + embeddata 副本
//	  + go:embed + embeddedSQLFiles map + dbinit StartupFiles + deploy files 数组
//	  + tsv 台账）+ 六点门；而 metadata 列已经在位且无人使用
//	  ⇒ 用已有列 = 零 schema 变更、零部署通道风险。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kaixuan/llm-gateway-go/bg"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// opsRemediationState 是 metadata->'ops_remediation' 的形状。
type opsRemediationState struct {
	Applied   bool               `json:"applied"`
	AppliedAt string             `json:"applied_at,omitempty"`
	AppliedBy string             `json:"applied_by,omitempty"`
	Records   []AppliedOpsRecord `json:"records,omitempty"`
}

// piOpsResp 是 apply-ops / revert-ops 的响应形状。
type piOpsResp struct {
	QueueID     int64                `json:"queue_id"`
	Applied     []AppliedOpsRecord   `json:"applied_actions,omitempty"`
	Note        string               `json:"note,omitempty"`
	Skipped     []string             `json:"skipped,omitempty"`
	Reverted    bool                 `json:"reverted,omitempty"`
	NotReverted []string             `json:"not_reverted,omitempty"`
	Confidence  float64              `json:"confidence_score,omitempty"`
	State       *opsRemediationState `json:"state,omitempty"`
}

// piOpsStateKey 是 metadata 里的键名。
const piOpsStateKey = "ops_remediation"

// piOpsResultRow 是一条结果的执行面材料。
type piOpsResultRow struct {
	opsRaw     []byte
	confidence float64
	metadata   []byte
	applied    bool
}

// loadPIOpsResult 读一条结果的运维动作材料。
//
//	★ ops_actions 落在 analysis_details->'fix_plan'->'ops_actions'
//	  （harvest 层保证；见 error_analyzer_harvest.go 的 buildFixPlan）。
//	★ ops_actions 缺席是**正常形态**（模型没给 / 存量数据）⇒ 返回空动作，
//	  由调用方给 422「无可执行动作」，而不是 500。
func loadPIOpsResult(ctx context.Context, db *sql.DB, queueID int64) (*piOpsResultRow, error) {
	var row piOpsResultRow
	err := db.QueryRowContext(ctx, `
		SELECT COALESCE(r.analysis_details->'fix_plan'->'ops_actions', 'null'::jsonb)::text,
		       COALESCE(r.confidence_score, 0),
		       COALESCE(r.metadata, '{}'::jsonb)::text
		FROM error_analysis_results r WHERE r.queue_id = $1`, queueID,
	).Scan(&row.opsRaw, &row.confidence, &row.metadata)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	row.applied = piOpsStateOf(row.metadata).Applied
	return &row, nil
}

// piOpsStateOf 从 metadata 文本里读出运维动作状态（读不到 ⇒ 未应用）。
func piOpsStateOf(metadata []byte) opsRemediationState {
	var st opsRemediationState
	if len(metadata) == 0 || string(metadata) == "null" {
		return st
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(metadata, &m); err != nil {
		return st
	}
	raw, ok := m[piOpsStateKey]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return st
	}
	_ = json.Unmarshal(raw, &st)
	return st
}

// piOpsWriteState 把运维动作状态写回 metadata（**只覆盖 ops_remediation 这一个键**）。
//
//	★ 用 jsonb_set 而不是整列赋值：metadata 里将来可能有别的键，
//	  整列赋值会把它们抹掉。
func piOpsWriteState(ctx context.Context, tx *sql.Tx, queueID int64, st opsRemediationState) error {
	stJSON, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("marshal ops state: %w", err)
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE error_analysis_results
		SET metadata = jsonb_set(COALESCE(metadata, '{}'::jsonb), $1, $2::jsonb, true),
		    updated_at = NOW()
		WHERE queue_id = $3`, "{"+piOpsStateKey+"}", string(stJSON), queueID)
	if err != nil {
		return fmt.Errorf("write ops state: %w", err)
	}
	// ★ 必须检查 RowsAffected：队列项不存在时静默 0 行 ⇒ 调用方会以为
	//   「写成功了」而返回 200（与 RevertFix 的 D14 同款缺陷）。
	if n, _ := res.RowsAffected(); n == 0 {
		return &piOpsBusinessError{msg: fmt.Sprintf("analysis result for queue_id %d not found", queueID)}
	}
	return nil
}

// lockAndAssertNotApplied 锁住分析结果行、并在**事务内**复核「未应用」。
//
//	★ 2026-12-04 12h 修订审计轮补（并发锁控制）。
//	★ SELECT ... FOR UPDATE ⇒ 同一 queue_id 的两个 apply 串行化；
//	★ 第二个到达时读到的 applied 已是 true ⇒ 直接拒绝、绝不取第二次快照。
//	★ 行不存在 ⇒ 业务错误（不是 500）：调用方给的是「这条结果不存在」。
func lockAndAssertNotApplied(ctx context.Context, tx *sql.Tx, queueID int64) error {
	var applied bool
	err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(metadata->'ops_remediation'->>'applied', 'false') = 'true'
		FROM error_analysis_results WHERE queue_id = $1 FOR UPDATE`, queueID,
	).Scan(&applied)
	if errors.Is(err, sql.ErrNoRows) {
		return &piOpsBusinessError{msg: fmt.Sprintf(
			"analysis result for queue_id %d not found", queueID)}
	}
	if err != nil {
		return fmt.Errorf("lock analysis result %d failed: %w", queueID, err)
	}
	if applied {
		return &piOpsBusinessError{msg: "ops actions already applied (revert first to re-apply)"}
	}
	return nil
}

// ApplyOpsFix 应用某条分析结果的运维面动作。
//
//	POST /api/admin/pi-analysis/results/{queue_id}/apply-ops
func (h *PIAnalysisHandler) ApplyOpsFix(w http.ResponseWriter, r *http.Request, queueID int64) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.db == nil {
		http.Error(w, "database not configured", http.StatusServiceUnavailable)
		return
	}

	row, err := loadPIOpsResult(r.Context(), h.db, queueID)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "analysis result not found (queue item may not be analyzed yet)", http.StatusNotFound)
		return
	}
	if err != nil {
		writeInternalTextErr(w, "query analysis result failed", err)
		return
	}
	if row.applied {
		http.Error(w, "ops actions already applied (revert first to re-apply)", http.StatusConflict)
		return
	}

	actions, note := NormalizeOpsActions(row.opsRaw)
	if len(actions) == 0 {
		reason := "ops_actions contains no executable whitelisted action"
		if note != "" {
			reason = note
		}
		if len(row.opsRaw) == 0 || string(row.opsRaw) == "null" || string(row.opsRaw) == "[]" {
			reason = "this result has no ops_actions (the analyzer produced none, or it predates the ops_actions contract)"
		}
		http.Error(w, reason, http.StatusUnprocessableEntity)
		return
	}
	if row.confidence < piOpsConfidenceFloor {
		http.Error(w, fmt.Sprintf(
			"confidence %.2f below ops floor %.2f: suggestion is view-only",
			row.confidence, piOpsConfidenceFloor), http.StatusUnprocessableEntity)
		return
	}

	appliedBy := piOpsAppliedBy(r)
	records, err := h.applyOpsInTx(r.Context(), queueID, actions, appliedBy)
	if err != nil {
		var bizErr *piOpsBusinessError
		if errors.As(err, &bizErr) {
			http.Error(w, bizErr.msg, http.StatusUnprocessableEntity)
			return
		}
		writeInternalTextErr(w, "apply ops actions failed", err)
		return
	}

	h.invalidateOpsCaches(records)
	logOpsApplied(queueID, records)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(piOpsResp{
		QueueID: queueID, Applied: records, Note: note, Confidence: row.confidence,
	})
}

// applyOpsInTx 在一个事务里应用动作 + 写状态（供 HTTP 与 worker 共用）。
func (h *PIAnalysisHandler) applyOpsInTx(ctx context.Context, queueID int64, actions []OpsAction, appliedBy string) ([]AppliedOpsRecord, error) {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin ops transaction: %w", err)
	}
	defer tx.Rollback()

	// ★★★ 【2026-12-04 12h 修订审计轮补】并发闸：★ 先锁住这条分析结果行并复核「是否已应用」 ★★★
	//
	// ★ **为什么必须在这里（而不是只靠调用方的事务外判定）**：
	//   ★ 「是否已应用」原先在【事务外】读（loadPIOpsResult 用 h.db）、
	//   ★ 而「旧值快照」在【动作执行时】才读 ⇒ 判-写之间存在窗口 ★
	//   ★ 窗口内 HTTP 端点与后台 worker（或两个 admin）可同时通过「未应用」判定 ★
	//
	// ★ **不锁的具体后果（实测推演、已写进审计档）**：
	//   ① 并发第二条在凭据的 FOR UPDATE 处排队 ⇒ 拿到锁时读到的是**第一条已改过的状态**
	//      ⇒ 旧值快照被污染（old 记成 cooling，而不是原始的 ready）
	//   ② revert 按这个被污染的快照恢复 ⇒ 凭据永远停在 cooling
	//   ③ 而 revert 返回 Reverted:true ⇒ **对运维谎报「已恢复」** ★
	//
	// ★ **锁行 + 复核** ⇒ 同一 queue_id 的 apply 串行化 ⇒ 快照只被取一次、且取自未被本通道污染的状态 ★
	if err := lockAndAssertNotApplied(ctx, tx, queueID); err != nil {
		return nil, err
	}

	records, err := applyOpsActions(ctx, tx, actions, appliedBy)
	if err != nil {
		return nil, err
	}
	st := opsRemediationState{
		Applied:   true,
		AppliedAt: time.Now().UTC().Format(time.RFC3339),
		AppliedBy: appliedBy,
		Records:   records,
	}
	if err := piOpsWriteState(ctx, tx, queueID, st); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit ops transaction: %w", err)
	}
	return records, nil
}

// RevertOpsFix 回滚已应用的运维动作（按快照逐条恢复）。
//
//	POST /api/admin/pi-analysis/results/{queue_id}/revert-ops
func (h *PIAnalysisHandler) RevertOpsFix(w http.ResponseWriter, r *http.Request, queueID int64) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.db == nil {
		http.Error(w, "database not configured", http.StatusServiceUnavailable)
		return
	}

	row, err := loadPIOpsResult(r.Context(), h.db, queueID)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "analysis result not found", http.StatusNotFound)
		return
	}
	if err != nil {
		writeInternalTextErr(w, "query analysis result failed", err)
		return
	}
	st := piOpsStateOf(row.metadata)
	if !st.Applied {
		http.Error(w, "ops actions were not applied; nothing to revert", http.StatusConflict)
		return
	}

	notReverted, err := h.revertOpsInTx(r.Context(), queueID, st.Records)
	if err != nil {
		var bizErr *piOpsBusinessError
		if errors.As(err, &bizErr) {
			http.Error(w, bizErr.msg, http.StatusUnprocessableEntity)
			return
		}
		writeInternalTextErr(w, "revert ops actions failed", err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(piOpsResp{
		QueueID: queueID, Reverted: true, NotReverted: notReverted,
	})
}

// revertOpsInTx 在一个事务里按快照恢复 + 清状态（供 HTTP 与 worker 共用）。
func (h *PIAnalysisHandler) revertOpsInTx(ctx context.Context, queueID int64, records []AppliedOpsRecord) ([]string, error) {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin revert transaction: %w", err)
	}
	defer tx.Rollback()

	notReverted, err := revertOpsRecords(ctx, tx, records)
	if err != nil {
		return nil, err
	}
	// ★ 有恢复不了的条目 ⇒ 整体回滚（不做半吊子回滚）——
	//   与 RevertFix 的 D14 同款：运维以为回滚成功、实际一半没恢复，是最坏的形态。
	if len(notReverted) > 0 {
		return notReverted, &piOpsBusinessError{msg: fmt.Sprintf(
			"revert aborted: %d target(s) could not be restored: %s",
			len(notReverted), strings.Join(notReverted, ", "))}
	}
	if err := piOpsWriteState(ctx, tx, queueID, opsRemediationState{Applied: false}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit revert transaction: %w", err)
	}
	return nil, nil
}

// invalidateOpsCaches 让路由候选缓存失效（改了 PG ≠ 改了路由行为）。
//
//	★ 与 handleNodeToggle 同款：逐凭据精细失效 + 跨实例广播，避免全量清空。
//	★ credential_demote 不需要缓存失效：availability_state='cooling' 由
//	  路由候选查询每次实时读（见 417 迁移的 availability_cooling 判据），
//	  而凭据降级自带 availability_recover_at ⇒ 到点自愈。
func (h *PIAnalysisHandler) invalidateOpsCaches(records []AppliedOpsRecord) {
	for _, rec := range records {
		if rec.Action != "disable_node" {
			continue
		}
		if raw, ok := rec.New["credentials_disabled"].([]int64); ok {
			for _, cid := range raw {
				// ★ 2026-12-06（L385 轮 · 保留区降级边界轮）：★ disable_node
				// ★ 是**降级**语义（★ 凭据被摘掉 ★）⇒ ★ 兜底保留区把该凭据
				// ★ **列入排除集** ★ ⇒ ★ 末次兜底**不会** serve 含它的旧计划 ★。
				provider.InvalidateCandidateCacheForCredentialDemoting(int(cid))
			}
		}
	}
}

// piOpsAppliedBy 从鉴权上下文取应用者标识。
func piOpsAppliedBy(r *http.Request) string {
	if ac := GetAuthContext(r); ac != nil && strings.TrimSpace(ac.Username) != "" {
		return "manual:" + strings.TrimSpace(ac.Username)
	}
	return "manual"
}

// ── 后台自动应用 worker ───────────────────────────────────────────────────

// OpsRemediationConfig 是自动应用的运行配置（装配侧每轮从 settings 读出注入）。
type OpsRemediationConfig struct {
	Enabled       bool
	MinConfidence float64
	MaxPerRound   int
	Interval      time.Duration
	// AutoRevertAfter 是「自动应用的凭据降级」多久后由本 worker 主动撤销。
	// 0 ⇒ 不自动撤销（依赖 availability_recover_at 自愈）。
	AutoRevertAfter time.Duration
}

// DefaultOpsRemediationConfig 是默认配置。
//
//	★ Enabled 默认 **false**：自动摘生产通道是运营决策，
//	  得由 owner 显式打开，而不是升级即生效。
func DefaultOpsRemediationConfig() OpsRemediationConfig {
	return OpsRemediationConfig{
		Enabled:         false,
		MinConfidence:   piOpsConfidenceFloor,
		MaxPerRound:     3,
		Interval:        5 * time.Minute,
		AutoRevertAfter: 0,
	}
}

// opsRemediationMaxPerRound 是单轮上限的硬顶（防一次把整池凭据摘光）。
const opsRemediationMaxPerRound = 10

// piOpsCandidate 是一条待自动应用的候选。
type piOpsCandidate struct {
	queueID    int64
	confidence float64
	opsRaw     []byte
	createdAt  time.Time
}

// opsAutoApplyCandidatesSQL 取「高置信度、有运维动作、尚未应用」的候选。
//
//	★ 三个谓词缺一不可：
//	  · confidence_score >= 门限 —— 低置信度只读；
//	  · fix_plan.ops_actions 非空数组 —— 没有动作就没有可执行的东西；
//	  · metadata 里 ops_remediation.applied 不是 true —— 幂等（已应用的不重复做）。
//	★ 只取 request_failed / 其它类型，**不排除** output_guard_blocked：
//	  规则类 apply 对它有类型闸（view-only），运维动作不受那条闸约束
//	  （那条闸针对的是 prompt_injection_rules 表，与 credentials 无关）。
//	★ ORDER BY confidence DESC, created_at ASC：先做最有把握的，同分先做老的。
const opsAutoApplyCandidatesSQL = `
	SELECT r.queue_id, COALESCE(r.confidence_score, 0),
	       COALESCE(r.analysis_details->'fix_plan'->'ops_actions', 'null'::jsonb)::text,
	       r.created_at
	FROM error_analysis_results r
	WHERE r.confidence_score >= $1
	  AND jsonb_typeof(r.analysis_details->'fix_plan'->'ops_actions') = 'array'
	  AND jsonb_array_length(r.analysis_details->'fix_plan'->'ops_actions') > 0
	  AND COALESCE(r.metadata->'ops_remediation'->>'applied', 'false') <> 'true'
	ORDER BY r.confidence_score DESC, r.created_at ASC
	LIMIT $2`

// OpsRemediationWorker 周期性地自动应用高置信度的运维动作。
type OpsRemediationWorker struct {
	h     *PIAnalysisHandler
	cfgFn func() OpsRemediationConfig
	// startOnce 承载 Start 的幂等（2026-12-05 批判式审计轮 §4.4 收口）：
	// 普通 bool 的「检查-置位」在并发 Start 下可起两个循环（-race 不友好）。
	// DB 侧 applied 谓词虽提供最终幂等，但双循环意味着双倍查询与日志噪音。
	startOnce sync.Once
}

// NewOpsRemediationWorker 创建 worker。cfgFn 可为 nil（用默认配置）。
func NewOpsRemediationWorker(h *PIAnalysisHandler, cfgFn func() OpsRemediationConfig) *OpsRemediationWorker {
	return &OpsRemediationWorker{h: h, cfgFn: cfgFn}
}

// Start 启动 worker 循环（幂等，并发安全）。
func (w *OpsRemediationWorker) Start(ctx context.Context) {
	if w == nil || w.h == nil || w.h.db == nil {
		return
	}
	w.startOnce.Do(func() {
		slog.Info("pi_ops_remediation_worker started")
		bg.SpawnLoop(ctx, "pi_ops_remediation.loop", func(ctx context.Context) {
			w.runOnce(ctx)
			for {
				cfg := w.config()
				interval := cfg.Interval
				if interval <= 0 {
					interval = 5 * time.Minute
				}
				ticker := time.NewTicker(interval)
				select {
				case <-ctx.Done():
					ticker.Stop()
					slog.Info("pi_ops_remediation_worker stopping")
					return
				case <-ticker.C:
					ticker.Stop()
					w.runOnce(ctx)
				}
			}
		})
	})
}

func (w *OpsRemediationWorker) config() OpsRemediationConfig {
	cfg := DefaultOpsRemediationConfig()
	if w.cfgFn != nil {
		cfg = w.cfgFn()
	}
	if cfg.MinConfidence < piOpsConfidenceFloor {
		// ★ 配置不能把门调得比硬门更低：settings 是运维旋钮，不是后门。
		cfg.MinConfidence = piOpsConfidenceFloor
	}
	if cfg.MaxPerRound < 1 {
		cfg.MaxPerRound = 1
	}
	if cfg.MaxPerRound > opsRemediationMaxPerRound {
		cfg.MaxPerRound = opsRemediationMaxPerRound
	}
	return cfg
}

// runOnce 跑一轮。
func (w *OpsRemediationWorker) runOnce(ctx context.Context) {
	if w == nil || w.h == nil || w.h.db == nil {
		return
	}
	cfg := w.config()
	if !cfg.Enabled {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	rows, err := w.h.db.QueryContext(ctx, opsAutoApplyCandidatesSQL, cfg.MinConfidence, cfg.MaxPerRound)
	if err != nil {
		slog.Warn("pi_ops_remediation: query candidates failed", "error", err)
		return
	}
	var cands []piOpsCandidate
	for rows.Next() {
		var c piOpsCandidate
		if err := rows.Scan(&c.queueID, &c.confidence, &c.opsRaw, &c.createdAt); err != nil {
			rows.Close()
			slog.Warn("pi_ops_remediation: scan candidate failed", "error", err)
			return
		}
		cands = append(cands, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		slog.Warn("pi_ops_remediation: iterate candidates failed", "error", err)
		return
	}
	rows.Close()
	if len(cands) == 0 {
		return
	}

	applied, skipped := 0, 0
	for _, c := range cands {
		actions, note := NormalizeOpsActions(c.opsRaw)
		if len(actions) == 0 {
			skipped++
			slog.Info("pi_ops_remediation: candidate has no whitelisted action",
				"queue_id", c.queueID, "note", note)
			continue
		}
		// ★ 逐动作过滤：不允许自动执行的（disable_node）跳过并如实记日志，
		//   其余照做。整条建议里既有可自动的又有需人工的 ⇒ 只做可自动的那部分。
		var auto []OpsAction
		var blocked []string
		for _, a := range actions {
			if ok, why := opsAutoApplyAllowed(a); ok {
				auto = append(auto, a)
			} else {
				blocked = append(blocked, a.Action+": "+why)
			}
		}
		if len(blocked) > 0 {
			slog.Info("pi_ops_remediation: some actions need manual confirmation",
				"queue_id", c.queueID, "blocked", blocked)
		}
		if len(auto) == 0 {
			skipped++
			continue
		}

		records, err := w.h.applyOpsInTx(ctx, c.queueID, auto, "auto")
		if err != nil {
			// ★ 单条失败不阻断本轮其余候选（一条坏建议不该卡住其它好的）。
			skipped++
			slog.Warn("pi_ops_remediation: apply failed",
				"queue_id", c.queueID, "confidence", c.confidence, "error", err)
			continue
		}
		w.h.invalidateOpsCaches(records)
		logOpsApplied(c.queueID, records)
		applied++
	}
	if applied > 0 || skipped > 0 {
		slog.Info("pi_ops_remediation: round completed",
			"candidates", len(cands), "applied", applied, "skipped", skipped)
	}
}
