package credential

// writer_restore_report_test.go —— 2026-12-06（L381 轮 · S12 修法③）
//
// 钉住 RestoreOnSuccess 的新契约：★ 它额外回报「本次是否**真改了计划可见
// 状态**」★（changed）。
//
// 「计划可见状态」的判据取自路由资格视图 v_routable_credential_models：
//
//	· credentials.availability_state（资格合取里有 availability_state='ready'）
//	· credential_model_bindings.available（资格合取里有 cmb.available=true）
//
// ★ 而 consecutive_failures / probe_consecutive_failures 这两列是**账本类**
// ★ 复位、★ **不参与**候选计划的可路由性判定 ★ ⇒ ★ 它们变了**不算**
// ★ 「真改了计划可见状态」★。

import (
	"testing"

	"github.com/pashagolub/pgxmock/v4"
)

// expectRestoreOnSuccess 按 RestoreOnSuccess 的固定语句顺序摆好 pgxmock 期望：
// availability_state 复位 → 熔断计数复位 → 探测退避阶梯复位 → 绑定可用位复位。
func expectRestoreOnSuccess(mockDB pgxmock.PgxPoolIface, credentialID int, availabilityRows, circuitRows, probeRows, bindingRows int64) {
	mockDB.ExpectBegin()
	mockDB.ExpectExec(`UPDATE credentials`).
		WithArgs(credentialID).
		WillReturnResult(pgxmock.NewResult("UPDATE", availabilityRows))
	mockDB.ExpectExec(`UPDATE credentials`).
		WithArgs(credentialID).
		WillReturnResult(pgxmock.NewResult("UPDATE", circuitRows))
	mockDB.ExpectExec(`UPDATE credentials .* probe_consecutive_failures = 0`).
		WithArgs(credentialID).
		WillReturnResult(pgxmock.NewResult("UPDATE", probeRows))
	mockDB.ExpectExec(`UPDATE credential_model_bindings`).
		WithArgs(credentialID).
		WillReturnResult(pgxmock.NewResult("UPDATE", bindingRows))
	mockDB.ExpectCommit()
}

// TestRestoreOnSuccessReportsWhetherPlanVisibleStateChanged 覆盖四种组合：
//
//	① 全 0 行 ⇒ changed=false（★ 常规成功：什么都没改 ★）
//	② availability_state 命中 ⇒ changed=true
//	③ 绑定可用位命中 ⇒ changed=true
//	④ **只有账本类**复位命中 ⇒ changed=false（★ 不参与可路由性判定 ★）
func TestRestoreOnSuccessReportsWhetherPlanVisibleStateChanged(t *testing.T) {
	for _, tc := range []struct {
		name         string
		availability int64
		circuit      int64
		probe        int64
		binding      int64
		wantChanged  bool
	}{
		{name: "nothing changed", wantChanged: false},
		{name: "availability state changed", availability: 1, wantChanged: true},
		{name: "binding availability changed", binding: 1, wantChanged: true},
		{
			name:        "bookkeeping only does not count",
			circuit:     1,
			probe:       1,
			wantChanged: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockDB := newSQLOnlyMock()
			defer mockDB.Close()
			w := &Writer{dbPool: mockDB}

			expectRestoreOnSuccess(mockDB, 31, tc.availability, tc.circuit, tc.probe, tc.binding)

			changed, err := w.RestoreOnSuccess(t.Context(), 31, "")
			if err != nil {
				t.Fatalf("RestoreOnSuccess failed: %v", err)
			}
			if changed != tc.wantChanged {
				t.Fatalf("changed = %v, want %v", changed, tc.wantChanged)
			}
			if err := mockDB.ExpectationsWereMet(); err != nil {
				t.Fatalf("RestoreOnSuccess SQL mismatch: %v", err)
			}
		})
	}
}
