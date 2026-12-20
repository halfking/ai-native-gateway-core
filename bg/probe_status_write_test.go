package bg

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/pashagolub/pgxmock/v4"
)

// (2026-12-21 L445 轮 · 探测状态不更新根修)
//
// ★ 缺陷：探针的**状态写面**（credential / binding 面）用 `_, _ = w.db.Exec(...)`
//   —— **写失败被完全吞掉**：没有日志、没有指标、没有重试。
//
// ★ 直接后果（与 owner 投诉「探测执行了但状态经常不更新」逐字对应）：
//   探针跑过了、结果**丢了** ⇒ 凭据行保留陈旧的 health_status /
//   availability_state ⇒ 管理台与供应商状态页读的就是这一面 ⇒
//   运维看到「探针跑了，状态没动」，而探针其实成功了。
//
// ★ 同一仓内已有反面先例并已修过：bg/probe_service.go:1314 明确写着
//   「The pre-fix version swallowed the pgx Exec error (_, _ = ...). 2026-08-18」
//   —— 这个坑在本仓**被踩过一次**，但 node_probe 这条面没跟上。
//
// ★ 另一条不可区分的失败形态：**写成功但命中 0 行**（WHERE 守卫挡下，例如
//   balance_floor 属主守卫）⇒ 与写成功**不可区分** ⇒ 同样是「静默不更新」。
//   本轮把这两者分开计量（result=error / result=zero_rows）。

// TestWriteProbeStatus_SurfacesWriteError 验证：写失败时
// writeProbeStatus **返回 error**（不再被吞掉），且能观测到。
func TestWriteProbeStatus_SurfacesWriteError(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock: %v", err)
	}
	defer mock.Close()

	wantErr := errors.New("connection reset by peer")
	mock.ExpectExec("UPDATE credentials").
		WithArgs(int64(7)).
		WillReturnError(wantErr)

	res, err := writeProbeStatus(context.Background(), mock, "credential_healthy", "UPDATE credentials SET x = 1 WHERE id = $1", int64(7))
	if err == nil {
		t.Fatalf("★ 写失败必须返回 error —— 被吞掉就是「探针跑了但状态不更新」的机制")
	}
	if !errors.Is(err, wantErr) {
		t.Fatalf("返回的 error 必须包裹原始错误；got %v", err)
	}
	if res.Rows != 0 {
		t.Fatalf("写失败时 Rows 必须为 0；got %d", res.Rows)
	}
	if res.ZeroRows {
		t.Fatalf("写失败**不是** zero_rows（两者语义不同：error=没落库，zero_rows=落库但没改动）")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock expectations: %v", err)
	}
}

// TestWriteProbeStatus_DistinguishesZeroRows 验证：写成功但命中 0 行时
// 返回 ZeroRows=true 且 error=nil —— 与「写失败」可区分。
func TestWriteProbeStatus_DistinguishesZeroRows(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock: %v", err)
	}
	defer mock.Close()

	mock.ExpectExec("UPDATE credential_model_bindings").
		WithArgs(int64(7)).
		WillReturnResult(pgxmock.NewResult("UPDATE", 0))

	res, err := writeProbeStatus(context.Background(), mock, "binding_unavailable", "UPDATE credential_model_bindings SET available = FALSE WHERE id = $1", int64(7))
	if err != nil {
		t.Fatalf("写成功不应返回 error；got %v", err)
	}
	if !res.ZeroRows {
		t.Fatalf("★ 命中 0 行必须被标记 ZeroRows（守卫挡下 vs 没脏数据必须能分开看）")
	}
	if res.Rows != 0 {
		t.Fatalf("Rows 必须为 0；got %d", res.Rows)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock expectations: %v", err)
	}
}

// TestWriteProbeStatus_ReportsRowsOnSuccess 验证：写成功且命中行时
// 返回真实行数、ZeroRows=false。
func TestWriteProbeStatus_ReportsRowsOnSuccess(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock: %v", err)
	}
	defer mock.Close()

	mock.ExpectExec("UPDATE credentials").
		WithArgs(int64(7)).
		WillReturnResult(pgxmock.NewResult("UPDATE", 3))

	res, err := writeProbeStatus(context.Background(), mock, "credential_healthy", "UPDATE credentials SET x = 1 WHERE id = $1", int64(7))
	if err != nil {
		t.Fatalf("写成功不应返回 error；got %v", err)
	}
	if res.Rows != 3 {
		t.Fatalf("Rows 必须等于实际更新行数 3；got %d", res.Rows)
	}
	if res.ZeroRows {
		t.Fatalf("命中 3 行时 ZeroRows 必须为 false")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("pgxmock expectations: %v", err)
	}
}

// TestProbeStatusWriteCallSitesDoNotSwallowError 源码级门：
// 探针状态写面**不得**再出现 `_, _ = w.db.Exec(...)` 形态
// （那正是被吞掉的形态）。
//
// ★ 覆盖三个本轮修掉的调用点：
//
//	· updateBindingAvailability 的成功分支（binding_available）
//	· updateBindingAvailability 的失败分支（binding_unavailable）
//	· updateCredentialHealth（credential_healthy）
//	· Submit 的排期写（probe_rearm）—— 写失败 ⇒ 该对永远不再被探针复检
func TestProbeStatusWriteCallSitesDoNotSwallowError(t *testing.T) {
	src, err := os.ReadFile("node_probe.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)

	// ★ 反向断言：探针状态写面不得再用「丢弃返回值 + 丢弃错误」的形态。
	//   判据只看 w.db.Exec（探针自己的池）——其它库（cfg 等）的 Exec 不在此列。
	//   ★ 逐行扫描并跳过注释行：本仓的注释会引用旧形态（说明「修前是
	//   `_, _ = w.db.Exec(...)`」）⇒ 不跳过注释就会误报。
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}
		if strings.Contains(trimmed, "_, _ = w.db.Exec(") {
			t.Fatalf("★ node_probe.go 仍有 `_, _ = w.db.Exec(...)` 形态（行：%s）—— 探针状态写面的错误被吞掉，"+
				"「探测执行了但状态不更新」的机制还在", trimmed)
		}
	}

	// ★ 正向断言：四个写面都必须走 writeProbeStatus。
	for _, want := range []string{
		`writeProbeStatus(ctx, w.db, "binding_available"`,
		`writeProbeStatus(ctx, w.db, "binding_unavailable"`,
		`writeProbeStatus(ctx, w.db, "credential_healthy"`,
		`writeProbeStatus(ctx, w.db, "probe_rearm"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("node_probe.go 缺少探针状态写面调用 %q —— 四个写面（绑定可用/绑定不可用/凭据健康/排期 re-arm）必须全部走不吞错的 writeProbeStatus", want)
		}
	}
}
