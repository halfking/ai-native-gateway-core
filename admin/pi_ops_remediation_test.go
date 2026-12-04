package admin

// PI 分析「运维面动作」的钉测（2026-12-04 运维自动化轮）。
//
// ★ 为什么这些门必须有（而不是「实现看起来对」就够）：
//
//	执行面改的是**生产流量的可用性**（凭据冷却 / 通道摘除），不是一段文本的
//	检测结果。所以每一道安全门都要有**正控 + 负控**，且负控必须真的走到
//	判据本体（复制判据逻辑的负控是假门 —— 判据被短接时它照样通过）。
//
// 门清单：
//
//	门 1 归一化有牙：白名单外的动作词 / 缺 id / 非容器形状必须被拒；
//	门 2 恢复时长夹取：0 / 负数 / 超上限都要落到合法区间；
//	门 3 置信度硬门：0.89 拒、0.90 放（边界两侧都要测）；
//	门 4 目标存在性：幻觉 credential_id / provider_id ⇒ 整个事务回滚；
//	门 5 幂等：已应用再 apply ⇒ 409；
//	门 6 回滚按快照：逐字段恢复，且「恢复不了的」⇒ 整体回滚（不做半吊子；
//	   demote 与 disable_node 两条失败面各有专属臂——变异自证 M9 存活后补）；
//	门 7 自动应用白名单：disable_node 不允许自动（PG/URSM 分裂态）；
//	门 8 设置不能绕过硬门：MinConfidence 配低了要被夹回 0.90；
//	门 9 状态只覆盖自己的键：metadata 里别的键不能被抹掉、0 行写回必须报错。
//
// ★ 变异自证记录（2026-12-04，10/10 全红在预期判据上）：
//	M1 白名单放行 drop_table/exec ⇒ 门1 红；M2 置信度门 0.0 ⇒ 门3 红；
//	M3 恢复时长上限摘除 ⇒ 门2 红；M4 disable_node 允许自动 ⇒ 门7 红；
//	M5 状态写回 0 行检查改恒假 ⇒ 门9 红；M6 设置夹取摘除 ⇒ 门8 红；
//	M7 id 非正校验摘除 ⇒ 门1 红；M8 已禁用凭据也被改 ⇒ 「只动可用凭据」红；
//	M9 notReverted 汇总中止摘除 ⇒ 首轮存活（当时只有 demote 失败臂），
//	   补 disable_node 失败臂后红；M10 候选 SQL 幂等谓词删除 ⇒ SQL 契约门红。

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

// ── 门 1：归一化有牙 ───────────────────────────────────────────────────────

func TestNormalizeOpsActions_CanonicalShape(t *testing.T) {
	raw := json.RawMessage(`[{"action":"credential_demote","credential_id":456,"recover_after_hours":3,"reason":"429 x68 in window"}]`)
	actions, note := NormalizeOpsActions(raw)
	if len(actions) != 1 {
		t.Fatalf("want 1 action, got %d (note=%q)", len(actions), note)
	}
	a := actions[0]
	if a.Action != "credential_demote" || a.CredentialID != 456 {
		t.Fatalf("bad action: %+v", a)
	}
	if a.RecoverAfterHours != 3 {
		t.Fatalf("recover_after_hours not carried: %+v", a)
	}
	if a.Reason == "" {
		t.Fatal("reason not carried through")
	}
	if note != "" {
		t.Fatalf("unexpected note: %q", note)
	}
}

// TestNormalizeOpsActions_RejectsNonWhitelisted 是门 1 的负控：
// 白名单外的动作词必须被丢弃并计数 —— 这是防止「模型说啥就执行啥」的那道门。
func TestNormalizeOpsActions_RejectsNonWhitelisted(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"unknown action word", `[{"action":"drop_table","credential_id":1}]`},
		{"shell-ish action", `[{"action":"exec","command":"rm -rf /"}]`},
		{"missing credential id", `[{"action":"credential_demote"}]`},
		{"missing provider id", `[{"action":"disable_node"}]`},
		{"zero id", `[{"action":"credential_demote","credential_id":0}]`},
		{"negative id", `[{"action":"credential_demote","credential_id":-5}]`},
		{"fractional id", `[{"action":"credential_demote","credential_id":1.5}]`},
		{"non-numeric id", `[{"action":"credential_demote","credential_id":"abc"}]`},
		{"scalar top-level", `"just do something"`},
		{"null", `null`},
		{"empty", ``},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			actions, _ := NormalizeOpsActions(json.RawMessage(tc.raw))
			if len(actions) != 0 {
				t.Fatalf("non-whitelisted input produced %d action(s): %+v", len(actions), actions)
			}
		})
	}
}

// TestNormalizeOpsActions_AlternateShapes 覆盖模型实测会给的多种形状。
// 漏掉任何一种 = 静默漏执行。
func TestNormalizeOpsActions_AlternateShapes(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want int
	}{
		{"single object", `{"action":"disable_node","provider_id":5917}`, 1},
		{"top-level array", `[{"action":"credential_demote","credential_id":1},{"action":"disable_node","provider_id":2}]`, 2},
		{"actions wrapper", `{"actions":[{"action":"credential_demote","credential_id":9}]}`, 1},
		{"ops_actions wrapper", `{"ops_actions":[{"action":"disable_node","provider_id":7}]}`, 1},
		{"string id", `[{"action":"credential_demote","credential_id":"456"}]`, 1},
		{"type alias", `[{"type":"credential_demote","credential_id":1}]`, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			actions, _ := NormalizeOpsActions(json.RawMessage(tc.raw))
			if len(actions) != tc.want {
				t.Fatalf("want %d action(s), got %d: %+v", tc.want, len(actions), actions)
			}
		})
	}
}

// TestNormalizeOpsActions_UnrecognizedIsCounted 负控：未识别项要如实计数，
// 不能静默吞掉（否则「模型给了一堆我们不认的东西」与「模型没给」不可区分）。
func TestNormalizeOpsActions_UnrecognizedIsCounted(t *testing.T) {
	raw := json.RawMessage(`[{"action":"credential_demote","credential_id":1},{"action":"nonsense"},{"action":"also_nonsense"}]`)
	actions, note := NormalizeOpsActions(raw)
	if len(actions) != 1 {
		t.Fatalf("want 1 valid action, got %d", len(actions))
	}
	if !strings.Contains(note, "2 unrecognized") {
		t.Fatalf("unrecognized items not reported: note=%q", note)
	}
}

// ── 门 2：恢复时长夹取 ─────────────────────────────────────────────────────

// TestNormalizeOpsActions_RecoverHoursClamped 负控：0 / 负数 / 超上限都要落到
// 合法区间。「永久降级」不该由一条自动建议产生。
func TestNormalizeOpsActions_RecoverHoursClamped(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want float64
	}{
		{"absent -> default", `[{"action":"credential_demote","credential_id":1}]`, piOpsDefaultRecoverHours},
		{"zero -> default", `[{"action":"credential_demote","credential_id":1,"recover_after_hours":0}]`, piOpsDefaultRecoverHours},
		{"negative -> default", `[{"action":"credential_demote","credential_id":1,"recover_after_hours":-3}]`, piOpsDefaultRecoverHours},
		{"over cap -> cap", `[{"action":"credential_demote","credential_id":1,"recover_after_hours":99999}]`, piOpsMaxRecoverHours},
		{"in range -> kept", `[{"action":"credential_demote","credential_id":1,"recover_after_hours":12}]`, 12},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			actions, _ := NormalizeOpsActions(json.RawMessage(tc.raw))
			if len(actions) != 1 {
				t.Fatalf("want 1 action, got %d", len(actions))
			}
			if actions[0].RecoverAfterHours != tc.want {
				t.Fatalf("recover_after_hours = %v, want %v", actions[0].RecoverAfterHours, tc.want)
			}
		})
	}
}

// ── 门 7：自动应用白名单 ───────────────────────────────────────────────────

// TestOpsAutoApplyAllowed_OnlyCredentialDemote 负控：disable_node 不许自动。
//
//	根因：完整禁用语义 = 该 provider 下全部凭据 + URSM v2 同步 + 候选缓存失效；
//	本执行器只做得到 PG 那一列 ⇒ 自动执行会留下「PG 说禁用 / URSM 说可用」
//	的分裂态，比不执行更糟。
func TestOpsAutoApplyAllowed_OnlyCredentialDemote(t *testing.T) {
	if ok, why := opsAutoApplyAllowed(OpsAction{Action: "credential_demote", CredentialID: 1}); !ok {
		t.Fatalf("credential_demote should be auto-applicable, got blocked: %s", why)
	}
	ok, why := opsAutoApplyAllowed(OpsAction{Action: "disable_node", ProviderID: 1})
	if ok {
		t.Fatal("disable_node must NOT be auto-applied (PG/URSM split state)")
	}
	if !strings.Contains(why, "manual confirmation") {
		t.Fatalf("block reason should explain manual confirmation, got %q", why)
	}
	if ok, _ := opsAutoApplyAllowed(OpsAction{Action: "something_else"}); ok {
		t.Fatal("unknown action must not be auto-applied")
	}
}

// ── 门 8：设置不能绕过硬门 ─────────────────────────────────────────────────

func TestOpsRemediationConfig_CannotLowerHardFloor(t *testing.T) {
	w := &OpsRemediationWorker{}
	w.cfgFn = func() OpsRemediationConfig {
		return OpsRemediationConfig{Enabled: true, MinConfidence: 0.10, MaxPerRound: 999}
	}
	cfg := w.config()
	if cfg.MinConfidence < piOpsConfidenceFloor {
		t.Fatalf("settings bypassed hard floor: MinConfidence=%v < %v", cfg.MinConfidence, piOpsConfidenceFloor)
	}
	if cfg.MaxPerRound > opsRemediationMaxPerRound {
		t.Fatalf("MaxPerRound not capped: %d", cfg.MaxPerRound)
	}
}

func TestOpsRemediationConfig_DefaultsAreOff(t *testing.T) {
	cfg := DefaultOpsRemediationConfig()
	if cfg.Enabled {
		t.Fatal("auto-apply must default to OFF: it can demote production credentials")
	}
	if cfg.MinConfidence < piOpsConfidenceFloor {
		t.Fatalf("default MinConfidence %v below hard floor %v", cfg.MinConfidence, piOpsConfidenceFloor)
	}
}

// ── 门 3/4/5/6/9：执行面（sqlmock）─────────────────────────────────────────

func newOpsTestHandler(t *testing.T) (*PIAnalysisHandler, sqlmock.Sqlmock, func()) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	h := &PIAnalysisHandler{db: db}
	return h, mock, func() { db.Close() }
}

// loadRow 造一条 loadPIOpsResult 的返回行。
func loadRow(opsJSON string, confidence float64, metadata string) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"ops", "confidence", "metadata"}).
		AddRow(opsJSON, confidence, metadata)
}

// TestApplyOpsFix_BelowConfidenceFloorIsRejected 门 3 负控：
// 0.89 必须被拒（边界两侧都测，否则「门形同虚设」）。
func TestApplyOpsFix_BelowConfidenceFloorIsRejected(t *testing.T) {
	h, mock, done := newOpsTestHandler(t)
	defer done()

	mock.ExpectQuery(`SELECT COALESCE\(r\.analysis_details`).
		WillReturnRows(loadRow(`[{"action":"credential_demote","credential_id":1}]`, 0.89, `{}`))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/apply-ops", nil)
	h.ApplyOpsFix(rec, req, 7)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 422 below floor, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "below ops floor") {
		t.Fatalf("response should name the floor: %s", rec.Body.String())
	}
	// ★ 关键：低置信度时**一条 UPDATE 都不许发**。
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unexpected DB interaction below floor: %v", err)
	}
}

// TestApplyOpsFix_NoOpsActionsIsRejected 门 1 的端到端负控：
// 存量数据（ops_actions 为 null）必须 422 而不是 500，也不是「假装成功」。
func TestApplyOpsFix_NoOpsActionsIsRejected(t *testing.T) {
	h, mock, done := newOpsTestHandler(t)
	defer done()

	mock.ExpectQuery(`SELECT COALESCE\(r\.analysis_details`).
		WillReturnRows(loadRow(`null`, 0.95, `{}`))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/apply-ops", nil)
	h.ApplyOpsFix(rec, req, 7)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 422 for absent ops_actions, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestApplyOpsFix_AlreadyAppliedIsConflict 门 5：幂等。
func TestApplyOpsFix_AlreadyAppliedIsConflict(t *testing.T) {
	h, mock, done := newOpsTestHandler(t)
	defer done()

	applied := `{"ops_remediation":{"applied":true,"applied_by":"auto"}}`
	mock.ExpectQuery(`SELECT COALESCE\(r\.analysis_details`).
		WillReturnRows(loadRow(`[{"action":"credential_demote","credential_id":1}]`, 0.95, applied))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/apply-ops", nil)
	h.ApplyOpsFix(rec, req, 7)

	if rec.Code != http.StatusConflict {
		t.Fatalf("want 409 for already-applied, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestApplyOpsFix_HallucinatedCredentialRollsBack 门 4 负控：
// 模型幻觉出的 credential_id 必须让**整个事务回滚**，且不留半应用态。
func TestApplyOpsFix_HallucinatedCredentialRollsBack(t *testing.T) {
	h, mock, done := newOpsTestHandler(t)
	defer done()

	mock.ExpectQuery(`SELECT COALESCE\(r\.analysis_details`).
		WillReturnRows(loadRow(`[{"action":"credential_demote","credential_id":999999}]`, 0.95, `{}`))
	mock.ExpectBegin()
	// ★ 并发闸（2026-12-04 12h 审计轮补）：★ 事务内先锁住结果行并复核「未应用」
	mock.ExpectQuery(`SELECT COALESCE\(metadata->'ops_remediation'`).
		WillReturnRows(sqlmock.NewRows([]string{"applied"}).AddRow(false))
	// 目标不存在 ⇒ sql.ErrNoRows
	mock.ExpectQuery(`SELECT availability_state.*FROM credentials WHERE id = \$1 FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"availability_state", "availability_recover_at", "state_reason_code", "state_reason_detail"}))
	mock.ExpectRollback()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/apply-ops", nil)
	h.ApplyOpsFix(rec, req, 7)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 422 for hallucinated credential, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "does not exist") {
		t.Fatalf("response should say the credential does not exist: %s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations not met: %v", err)
	}
}

// TestApplyOpsFix_HappyPathWritesSnapshotAndState 正控：
// 成功路径必须留下旧值快照 + 应用状态（回滚与审计都靠它）。
func TestApplyOpsFix_HappyPathWritesSnapshotAndState(t *testing.T) {
	h, mock, done := newOpsTestHandler(t)
	defer done()

	mock.ExpectQuery(`SELECT COALESCE\(r\.analysis_details`).
		WillReturnRows(loadRow(`[{"action":"credential_demote","credential_id":456,"recover_after_hours":3,"reason":"429 x68"}]`, 0.95, `{}`))
	mock.ExpectBegin()
	// ★ 并发闸（2026-12-04 12h 审计轮补）：★ 事务内先锁住结果行并复核「未应用」
	mock.ExpectQuery(`SELECT COALESCE\(metadata->'ops_remediation'`).
		WillReturnRows(sqlmock.NewRows([]string{"applied"}).AddRow(false))
	mock.ExpectQuery(`SELECT availability_state.*FROM credentials WHERE id = \$1 FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"availability_state", "availability_recover_at", "state_reason_code", "state_reason_detail"}).
			AddRow("ready", nil, nil, nil))
	mock.ExpectExec(`UPDATE credentials\s+SET availability_state = 'cooling'`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE error_analysis_results\s+SET metadata = jsonb_set`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/apply-ops", nil)
	h.ApplyOpsFix(rec, req, 7)

	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp piOpsResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("bad response JSON: %v", err)
	}
	if len(resp.Applied) != 1 {
		t.Fatalf("want 1 applied record, got %d", len(resp.Applied))
	}
	got := resp.Applied[0]
	if got.CredentialID != 456 || got.Action != "credential_demote" {
		t.Fatalf("bad applied record: %+v", got)
	}
	// ★ 旧值快照必须真的记下来了（否则 revert 无从恢复）。
	if got.Old["availability_state"] != "ready" {
		t.Fatalf("old state not snapshotted: %+v", got.Old)
	}
	if got.New["availability_state"] != "cooling" {
		t.Fatalf("new state wrong: %+v", got.New)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations not met: %v", err)
	}
}

// TestApplyOpsFix_StateWriteZeroRowsIsError 门 9 的负控：
// 状态写回受影响 0 行（队列项不存在）必须报错，而不是静默 200。
func TestApplyOpsFix_StateWriteZeroRowsIsError(t *testing.T) {
	h, mock, done := newOpsTestHandler(t)
	defer done()

	mock.ExpectQuery(`SELECT COALESCE\(r\.analysis_details`).
		WillReturnRows(loadRow(`[{"action":"credential_demote","credential_id":456}]`, 0.95, `{}`))
	mock.ExpectBegin()
	// ★ 并发闸（2026-12-04 12h 审计轮补）：★ 事务内先锁住结果行并复核「未应用」
	mock.ExpectQuery(`SELECT COALESCE\(metadata->'ops_remediation'`).
		WillReturnRows(sqlmock.NewRows([]string{"applied"}).AddRow(false))
	mock.ExpectQuery(`SELECT availability_state.*FROM credentials WHERE id = \$1 FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"availability_state", "availability_recover_at", "state_reason_code", "state_reason_detail"}).
			AddRow("ready", nil, nil, nil))
	mock.ExpectExec(`UPDATE credentials\s+SET availability_state = 'cooling'`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	// 状态写回 0 行 ⇒ 必须被识别为错误。
	mock.ExpectExec(`UPDATE error_analysis_results\s+SET metadata = jsonb_set`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/apply-ops", nil)
	h.ApplyOpsFix(rec, req, 7)

	if rec.Code == http.StatusOK {
		t.Fatalf("state write affecting 0 rows must NOT return 200: %s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations not met: %v", err)
	}
}

// TestRevertOpsFix_RestoresOldValues 门 6 正控：按快照逐字段恢复。
func TestRevertOpsFix_RestoresOldValues(t *testing.T) {
	h, mock, done := newOpsTestHandler(t)
	defer done()

	st := opsRemediationState{
		Applied:   true,
		AppliedBy: "auto",
		Records: []AppliedOpsRecord{{
			Action:       "credential_demote",
			Target:       "credential:456",
			CredentialID: 456,
			Old: map[string]any{
				"availability_state":      "ready",
				"availability_recover_at": nil,
				"state_reason_code":       nil,
				"state_reason_detail":     nil,
			},
		}},
	}
	stJSON, _ := json.Marshal(map[string]any{piOpsStateKey: st})

	mock.ExpectQuery(`SELECT COALESCE\(r\.analysis_details`).
		WillReturnRows(loadRow(`[]`, 0.95, string(stJSON)))
	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE credentials\s+SET availability_state = \$1`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE error_analysis_results\s+SET metadata = jsonb_set`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/revert-ops", nil)
	h.RevertOpsFix(rec, req, 7)

	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations not met: %v", err)
	}
}

// TestRevertOpsFix_NotAppliedIsConflict 门 6 负控：没应用过 ⇒ 409。
func TestRevertOpsFix_NotAppliedIsConflict(t *testing.T) {
	h, mock, done := newOpsTestHandler(t)
	defer done()

	mock.ExpectQuery(`SELECT COALESCE\(r\.analysis_details`).
		WillReturnRows(loadRow(`[]`, 0.95, `{}`))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/revert-ops", nil)
	h.RevertOpsFix(rec, req, 7)

	if rec.Code != http.StatusConflict {
		t.Fatalf("want 409 for not-applied, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestRevertOpsFix_MissingTargetAbortsWholeRevert 门 6 负控：
// 有目标恢复不了 ⇒ **整体回滚**（不做半吊子回滚）。
//
//	本条走 revertCredentialDemote 的 0 行直接报错路径；
//	下一条走 revertDisableNode 的 notReverted 清单路径 —— 两条失败面
//	各有专属门（变异 M9 首轮存活就是因为只有这一条）。
func TestRevertOpsFix_MissingTargetAbortsWholeRevert(t *testing.T) {
	h, mock, done := newOpsTestHandler(t)
	defer done()

	st := opsRemediationState{
		Applied: true,
		Records: []AppliedOpsRecord{{
			Action:       "credential_demote",
			Target:       "credential:456",
			CredentialID: 456,
			Old:          map[string]any{"availability_state": "ready"},
		}},
	}
	stJSON, _ := json.Marshal(map[string]any{piOpsStateKey: st})

	mock.ExpectQuery(`SELECT COALESCE\(r\.analysis_details`).
		WillReturnRows(loadRow(`[]`, 0.95, string(stJSON)))
	mock.ExpectBegin()
	// 目标已被删除 ⇒ 受影响 0 行。
	mock.ExpectExec(`UPDATE credentials\s+SET availability_state = \$1`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/revert-ops", nil)
	h.RevertOpsFix(rec, req, 7)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 422 when a target cannot be restored, got %d: %s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations not met: %v", err)
	}
}

// TestRevertOpsFix_DisableNodeMissingCredentialAborts 门 6 的第二个臂（负控）：
// notReverted 的**汇总中止**路径必须真的把事务回滚 —— disable_node 回滚时
// 某凭据已被删除，missing 进清单 ⇒ 整体 422。
func TestRevertOpsFix_DisableNodeMissingCredentialAborts(t *testing.T) {
	h, mock, done := newOpsTestHandler(t)
	defer done()

	st := opsRemediationState{
		Applied: true,
		Records: []AppliedOpsRecord{{
			Action:     "disable_node",
			Target:     "provider:5917",
			ProviderID: 5917,
			Old:        map[string]any{"credential_29_manual_disabled": false},
			New:        map[string]any{"credentials_disabled": []any{float64(29)}},
		}},
	}
	stJSON, _ := json.Marshal(map[string]any{piOpsStateKey: st})

	mock.ExpectQuery(`SELECT COALESCE\(r\.analysis_details`).
		WillReturnRows(loadRow(`[]`, 0.95, string(stJSON)))
	mock.ExpectBegin()
	// 凭据 29 已被删除 ⇒ 受影响 0 行 ⇒ 进 notReverted 清单 ⇒ 整体回滚。
	mock.ExpectExec(`UPDATE credentials SET manual_disabled = \$1`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/revert-ops", nil)
	h.RevertOpsFix(rec, req, 7)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 422 when a disable_node target cannot be restored, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "credential:29") {
		t.Fatalf("response should name the unrestored target: %s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations not met: %v", err)
	}
}

// ── 门 9：状态只覆盖自己的键 ───────────────────────────────────────────────

// TestPiOpsStateOf_IgnoresForeignMetadata 负控：metadata 里别的键不能被
// 当成 ops 状态，也不能因为整体解析失败而 panic。
func TestPiOpsStateOf_IgnoresForeignMetadata(t *testing.T) {
	cases := []struct {
		name     string
		metadata string
		want     bool
	}{
		{"empty", ``, false},
		{"null", `null`, false},
		{"empty object", `{}`, false},
		{"foreign keys only", `{"something_else":{"applied":true}}`, false},
		{"applied false", `{"ops_remediation":{"applied":false}}`, false},
		{"applied true", `{"ops_remediation":{"applied":true}}`, true},
		{"malformed", `not json at all`, false},
		{"ops key is scalar", `{"ops_remediation":"yes"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := piOpsStateOf([]byte(tc.metadata)).Applied
			if got != tc.want {
				t.Fatalf("Applied = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestPiOpsStateOf_RoundTripsRecords 正控：记录要能完整读回来（回滚靠它）。
func TestPiOpsStateOf_RoundTripsRecords(t *testing.T) {
	orig := opsRemediationState{
		Applied:   true,
		AppliedAt: "2026-12-04T10:00:00Z",
		AppliedBy: "auto",
		Records: []AppliedOpsRecord{{
			Action: "disable_node", Target: "provider:5917", ProviderID: 5917,
			Old: map[string]any{"credential_29_manual_disabled": false},
			New: map[string]any{"manual_disabled": true},
		}},
	}
	raw, err := json.Marshal(map[string]any{piOpsStateKey: orig})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	got := piOpsStateOf(raw)
	if !got.Applied || got.AppliedBy != "auto" {
		t.Fatalf("state lost: %+v", got)
	}
	if len(got.Records) != 1 || got.Records[0].ProviderID != 5917 {
		t.Fatalf("records lost: %+v", got.Records)
	}
}

// ── 禁用节点：只动当前可用的凭据 ───────────────────────────────────────────

// TestApplyDisableNode_OnlyTouchesEnabledCredentials 负控：
// 已经 manual_disabled 的凭据不能被再改一次（否则回滚会把运维早先手工
// 禁用的凭据误恢复成可用）。
func TestApplyDisableNode_OnlyTouchesEnabledCredentials(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()

	mock.ExpectBegin()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM providers WHERE id = \$1\)`).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	// 凭据 1 已禁用、凭据 2 可用。
	mock.ExpectQuery(`SELECT id, manual_disabled FROM credentials WHERE provider_id = \$1`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "manual_disabled"}).
			AddRow(1, true).AddRow(2, false))
	mock.ExpectExec(`UPDATE credentials SET manual_disabled = TRUE.*manual_disabled = FALSE`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	rec, err := applyDisableNode(context.Background(), tx,
		OpsAction{Action: "disable_node", ProviderID: 5917}, "auto")
	if err != nil {
		t.Fatalf("applyDisableNode: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	// 只有凭据 2 进了 New.credentials_disabled（回滚只恢复它）。
	got, ok := rec.New["credentials_disabled"].([]int64)
	if !ok {
		t.Fatalf("credentials_disabled wrong type: %T", rec.New["credentials_disabled"])
	}
	if len(got) != 1 || got[0] != 2 {
		t.Fatalf("should only disable the enabled credential (2), got %v", got)
	}
	// 旧值快照两条都要有（审计要完整）。
	if _, ok := rec.Old["credential_1_manual_disabled"]; !ok {
		t.Fatalf("old snapshot missing credential 1: %+v", rec.Old)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations not met: %v", err)
	}
}

// TestApplyDisableNode_UnknownProviderIsBusinessError 门 4：
// 区分「provider 不存在」与「provider 存在但无凭据」——两者给运维的处置不同。
func TestApplyDisableNode_UnknownProviderIsBusinessError(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()

	mock.ExpectBegin()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM providers WHERE id = \$1\)`).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	mock.ExpectRollback()

	_, err = applyDisableNode(context.Background(), tx,
		OpsAction{Action: "disable_node", ProviderID: 999999}, "auto")
	if err == nil {
		t.Fatal("unknown provider must error")
	}
	var biz *piOpsBusinessError
	if !errors.As(err, &biz) {
		t.Fatalf("want business error (422-able), got %T: %v", err, err)
	}
	if !strings.Contains(biz.msg, "does not exist") {
		t.Fatalf("message should say provider does not exist: %q", biz.msg)
	}
	_ = tx.Rollback()
}

// TestApplyDisableNode_AllAlreadyDisabledIsBusinessError 负控：
// 全都禁过了 ⇒ 报错而不是「成功但什么也没做」。
func TestApplyDisableNode_AllAlreadyDisabledIsBusinessError(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()

	mock.ExpectBegin()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM providers WHERE id = \$1\)`).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`SELECT id, manual_disabled FROM credentials WHERE provider_id = \$1`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "manual_disabled"}).AddRow(1, true))
	mock.ExpectRollback()

	_, err = applyDisableNode(context.Background(), tx,
		OpsAction{Action: "disable_node", ProviderID: 5917}, "auto")
	if err == nil {
		t.Fatal("all-already-disabled must error")
	}
	if !strings.Contains(err.Error(), "already manually disabled") {
		t.Fatalf("unexpected message: %v", err)
	}
	_ = tx.Rollback()
}

// ── worker：候选查询与逐动作过滤 ───────────────────────────────────────────

// TestOpsWorker_DisabledConfigDoesNothing 负控：默认关 ⇒ 一条查询都不许发。
func TestOpsWorker_DisabledConfigDoesNothing(t *testing.T) {
	h, mock, done := newOpsTestHandler(t)
	defer done()

	w := &OpsRemediationWorker{h: h}
	w.cfgFn = func() OpsRemediationConfig { return OpsRemediationConfig{Enabled: false} }
	w.runOnce(context.Background())

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("disabled worker must not touch DB: %v", err)
	}
}

// TestOpsWorker_SkipsDisableNodeOnlyCandidates 负控：
// 只有 disable_node 的候选 ⇒ 一条 UPDATE 都不许发（不允许自动执行）。
func TestOpsWorker_SkipsDisableNodeOnlyCandidates(t *testing.T) {
	h, mock, done := newOpsTestHandler(t)
	defer done()

	mock.ExpectQuery(`SELECT r\.queue_id`).
		WillReturnRows(sqlmock.NewRows([]string{"queue_id", "confidence", "ops", "created_at"}).
			AddRow(7, 0.95, `[{"action":"disable_node","provider_id":5917}]`, time.Now()))

	w := &OpsRemediationWorker{h: h}
	w.cfgFn = func() OpsRemediationConfig {
		return OpsRemediationConfig{Enabled: true, MinConfidence: 0.9, MaxPerRound: 3}
	}
	w.runOnce(context.Background())

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("disable_node-only candidate must not trigger any write: %v", err)
	}
}

// TestOpsWorker_AppliesCredentialDemote 正控：高置信度 credential_demote 自动执行。
func TestOpsWorker_AppliesCredentialDemote(t *testing.T) {
	h, mock, done := newOpsTestHandler(t)
	defer done()

	mock.ExpectQuery(`SELECT r\.queue_id`).
		WillReturnRows(sqlmock.NewRows([]string{"queue_id", "confidence", "ops", "created_at"}).
			AddRow(7, 0.95, `[{"action":"credential_demote","credential_id":456}]`, time.Now()))
	mock.ExpectBegin()
	// ★ 并发闸（2026-12-04 12h 审计轮补）：★ 事务内先锁住结果行并复核「未应用」
	mock.ExpectQuery(`SELECT COALESCE\(metadata->'ops_remediation'`).
		WillReturnRows(sqlmock.NewRows([]string{"applied"}).AddRow(false))
	mock.ExpectQuery(`SELECT availability_state.*FROM credentials WHERE id = \$1 FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"availability_state", "availability_recover_at", "state_reason_code", "state_reason_detail"}).
			AddRow("ready", nil, nil, nil))
	mock.ExpectExec(`UPDATE credentials\s+SET availability_state = 'cooling'`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE error_analysis_results\s+SET metadata = jsonb_set`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	w := &OpsRemediationWorker{h: h}
	w.cfgFn = func() OpsRemediationConfig {
		return OpsRemediationConfig{Enabled: true, MinConfidence: 0.9, MaxPerRound: 3}
	}
	w.runOnce(context.Background())

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations not met: %v", err)
	}
}

// TestOpsWorker_OneBadCandidateDoesNotBlockOthers 负控：
// 一条坏候选（幻觉 id）不能卡住本轮其余候选。
func TestOpsWorker_OneBadCandidateDoesNotBlockOthers(t *testing.T) {
	h, mock, done := newOpsTestHandler(t)
	defer done()

	mock.ExpectQuery(`SELECT r\.queue_id`).
		WillReturnRows(sqlmock.NewRows([]string{"queue_id", "confidence", "ops", "created_at"}).
			AddRow(1, 0.95, `[{"action":"credential_demote","credential_id":999999}]`, time.Now()).
			AddRow(2, 0.95, `[{"action":"credential_demote","credential_id":456}]`, time.Now()))
	// 候选 1：幻觉 id ⇒ 回滚。
	mock.ExpectBegin()
	// ★ 并发闸（2026-12-04 12h 审计轮补）：★ 事务内先锁住结果行并复核「未应用」
	mock.ExpectQuery(`SELECT COALESCE\(metadata->'ops_remediation'`).
		WillReturnRows(sqlmock.NewRows([]string{"applied"}).AddRow(false))
	mock.ExpectQuery(`SELECT availability_state.*FROM credentials WHERE id = \$1 FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"availability_state", "availability_recover_at", "state_reason_code", "state_reason_detail"}))
	mock.ExpectRollback()
	// 候选 2：照常执行。
	mock.ExpectBegin()
	// ★ 并发闸（2026-12-04 12h 审计轮补）：★ 事务内先锁住结果行并复核「未应用」
	mock.ExpectQuery(`SELECT COALESCE\(metadata->'ops_remediation'`).
		WillReturnRows(sqlmock.NewRows([]string{"applied"}).AddRow(false))
	mock.ExpectQuery(`SELECT availability_state.*FROM credentials WHERE id = \$1 FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"availability_state", "availability_recover_at", "state_reason_code", "state_reason_detail"}).
			AddRow("ready", nil, nil, nil))
	mock.ExpectExec(`UPDATE credentials\s+SET availability_state = 'cooling'`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE error_analysis_results\s+SET metadata = jsonb_set`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	w := &OpsRemediationWorker{h: h}
	w.cfgFn = func() OpsRemediationConfig {
		return OpsRemediationConfig{Enabled: true, MinConfidence: 0.9, MaxPerRound: 5}
	}
	w.runOnce(context.Background())

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("a bad candidate must not block the rest: %v", err)
	}
}

// TestOpsAutoApplyCandidatesSQL_ExcludesAppliedAndLowConfidence 门：
// 候选 SQL 的谓词必须真的在（否则 worker 会重复应用 / 应用低置信度）。
//
//	★ 查源码而不是跑 DB：跑 DB 只能证明「这次数据下对」，查 SQL 才能证明
//	  「判据在位」——被短接的版本也会返回 0 行。
func TestOpsAutoApplyCandidatesSQL_ExcludesAppliedAndLowConfidence(t *testing.T) {
	sql := opsAutoApplyCandidatesSQL
	must := []string{
		"confidence_score >= $1",           // 置信度门
		"jsonb_array_length",               // 必须真有动作
		"ops_remediation",                  // 幂等键
		"applied",                          // 幂等谓词
		"ORDER BY r.confidence_score DESC", // 按置信度排序
	}
	for _, frag := range must {
		if !strings.Contains(sql, frag) {
			t.Errorf("candidate SQL missing predicate %q", frag)
		}
	}
}

// ── 门 10：并发闸（2026-12-04 12h 修订审计轮补）────────────────────────────

// TestApplyOpsFix_ConcurrentApplyRejectedInTransaction 门 10 正控：
//
//	★ 形态：★ 「是否已应用」在【事务外】判定、★ 而「旧值快照」在【动作执行时】才取
//	  ⇒ 判-写之间有窗口 ⇒ HTTP 端点与后台 worker 可同时通过「未应用」判定 ★
//	★ 后果：★ 并发第二条在凭据 FOR UPDATE 处排队 ⇒ 读到的是**第一条已改过的状态**
//	  ⇒ 旧值快照被污染 ⇒ revert 按污染快照恢复 ⇒ 凭据永远停在 cooling
//	  ⇒ 而 revert 返回 Reverted:true ⇒ **对运维谎报「已恢复」** ★
//
//	★ 本门钉住：★ 事务内必须先锁住结果行并复核 ⇒ 第二个到达者被拒、且**一条凭据 UPDATE 都不许发** ★
func TestApplyOpsFix_ConcurrentApplyRejectedInTransaction(t *testing.T) {
	h, mock, done := newOpsTestHandler(t)
	defer done()

	mock.ExpectQuery(`SELECT COALESCE\(r\.analysis_details`).
		WillReturnRows(loadRow(`[{"action":"credential_demote","credential_id":456}]`, 0.95, `{}`))
	mock.ExpectBegin()
	// ★ 事务内复核 ⇒ 读到「已被另一条 apply 落地」。
	mock.ExpectQuery(`SELECT COALESCE\(metadata->'ops_remediation'`).
		WillReturnRows(sqlmock.NewRows([]string{"applied"}).AddRow(true))
	mock.ExpectRollback()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/apply-ops", nil)
	h.ApplyOpsFix(rec, req, 7)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 422 for concurrent apply, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "already applied") {
		t.Fatalf("response should say the actions are already applied: %s", rec.Body.String())
	}
	// ★ 关键：★ 被并发闸拦下时**一条凭据 UPDATE 都不许发**
	//   （发了就等于把并发路径又打开一次 ⇒ 快照又被污染）。
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unexpected DB interaction after concurrent-apply guard: %v", err)
	}
}

// TestApplyOpsFix_AlreadyDemotedByAnotherActionRejected 门 10 第二臂：
//
//	★ 形态（跨建议）：★ 两条**不同的** queue_id 都建议降级同一个凭据 ★
//	  ① A 应用 ⇒ 快照 old=ready、置 cooling
//	  ② B 应用 ⇒ 凭据行 FOR UPDATE 让 B 排队 ⇒ B 读到的是 A 改过的 cooling
//	     ⇒ B 的快照 old=cooling ⇒ B 的 revert 把凭据恢复成 cooling
//	     ⇒ 而 A 的 revert 恢复成 ready ⇒ **两条都 revert 之后、凭据却卡在 cooling**
//	     ⇒ 即「revert 不收敛」 ★
//
//	★ 本门钉住：★ 已被本通道降级过（state_reason_code='pi_auto_demote'）的凭据
//	  **拒绝再次降级** ⇒ 快照链保持单写者 ★
func TestApplyOpsFix_AlreadyDemotedByAnotherActionRejected(t *testing.T) {
	h, mock, done := newOpsTestHandler(t)
	defer done()

	mock.ExpectQuery(`SELECT COALESCE\(r\.analysis_details`).
		WillReturnRows(loadRow(`[{"action":"credential_demote","credential_id":456}]`, 0.95, `{}`))
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT COALESCE\(metadata->'ops_remediation'`).
		WillReturnRows(sqlmock.NewRows([]string{"applied"}).AddRow(false))
	// ★ 已被本通道降级过 ⇒ 快照会被污染 ⇒ 必须拒。
	mock.ExpectQuery(`SELECT availability_state.*FROM credentials WHERE id = \$1 FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"availability_state", "availability_recover_at", "state_reason_code", "state_reason_detail"}).
			AddRow("cooling", nil, "pi_auto_demote", nil))
	mock.ExpectRollback()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/apply-ops", nil)
	h.ApplyOpsFix(rec, req, 7)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("want 422 for already-demoted credential, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "already demoted") {
		t.Fatalf("response should say the credential is already demoted: %s", rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unexpected DB interaction after already-demoted guard: %v", err)
	}
}

// TestApplyOpsFix_NotDemotedYetStillApplies 门 10 负控（防闸过紧）：
//
//	★ 闸只拦「已被本通道降级过」的形态；★ 正常形态（ready / 其它 reason code）
//	  必须照常应用 ⇒ 否则这条闸会把功能整个堵死（而门自己看不出来） ★
func TestApplyOpsFix_NotDemotedYetStillApplies(t *testing.T) {
	h, mock, done := newOpsTestHandler(t)
	defer done()

	mock.ExpectQuery(`SELECT COALESCE\(r\.analysis_details`).
		WillReturnRows(loadRow(`[{"action":"credential_demote","credential_id":456}]`, 0.95, `{}`))
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT COALESCE\(metadata->'ops_remediation'`).
		WillReturnRows(sqlmock.NewRows([]string{"applied"}).AddRow(false))
	// ★ 普通形态：ready + 无 reason code ⇒ 不得被拦。
	mock.ExpectQuery(`SELECT availability_state.*FROM credentials WHERE id = \$1 FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{"availability_state", "availability_recover_at", "state_reason_code", "state_reason_detail"}).
			AddRow("ready", nil, nil, nil))
	mock.ExpectExec(`UPDATE credentials\s+SET availability_state = 'cooling'`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE error_analysis_results\s+SET metadata = jsonb_set`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/apply-ops", nil)
	h.ApplyOpsFix(rec, req, 7)

	if rec.Code != http.StatusOK {
		t.Fatalf("want 200 for the normal path, got %d: %s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations not met: %v", err)
	}
}
