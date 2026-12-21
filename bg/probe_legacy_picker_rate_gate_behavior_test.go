package bg

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pashagolub/pgxmock/v4"
)

// (2026-12-21 L451 轮 · 探针自我放大根修 —— legacy picker 的凭据级速率闸)
//
// ★ 这组是**行为**门（不是文本门）★
//
// ★ 为什么要行为门：文本门只能钉住「代码长什么样」，钉不住「判据算得对不对」。
//   而本轮的真缺陷恰恰是**判据面**：
//   · 闸读哪个面（执行面 vs 排期面）—— 读错 ⇒ 把「排了但没发」算成占用；
//   · 闸是否并上「已入队未执行」的量 —— 不并 ⇒ 窗口内可「先放 20 个、
//     还没跑完、再放 20 个」⇒ 闸不是硬上限；
//   · 读不到时放行还是拒绝 —— 拒绝 ⇒ 度量失败会阻塞恢复。
//
// ★ 对照：bg/probe_legacy_picker_rate_gate_test.go 是**文本**门
//   （钉「闸必须被问到、trigger_kind 必须是 periodic、authoritative 必须接线」）★
//   ⇒ 两者互补：文本门挡「被绕过」，行为门挡「算错」。

// TestLegacyPickerCredentialRateOK_CountsExecutionPlusQueued 钉住判据面：
// ① 读执行面 node_probe_runs；② 并上「已入队未执行」的量；③ 两段之和与闸值比较。
func TestLegacyPickerCredentialRateOK_CountsExecutionPlusQueued(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatalf("pgxmock.NewPool: %v", err)
	}
	defer mock.Close()

	w := &NodeProbeWorker{stateQueryDB: mock}

	// 窗口参数：nodeProbeCredentialRateWindow 的秒数。
	winSec := int(nodeProbeCredentialRateWindow.Seconds())

	t.Run("占用低于闸值 ⇒ 放行", func(t *testing.T) {
		mock.ExpectQuery("FROM node_probe_runs").
			WithArgs(99023, winSec).
			WillReturnRows(pgxmock.NewRows([]string{"used"}).AddRow(3))
		if !w.legacyPickerCredentialRateOK(context.Background(), 99023) {
			t.Fatalf("★ 占用 3 < 闸值 %d ⇒ 必须放行", nodeProbeCredentialRateCap)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("mock 期望未满足: %v", err)
		}
	})

	t.Run("占用达到闸值 ⇒ 拒绝", func(t *testing.T) {
		mock.ExpectQuery("FROM node_probe_runs").
			WithArgs(99023, winSec).
			WillReturnRows(pgxmock.NewRows([]string{"used"}).AddRow(nodeProbeCredentialRateCap))
		if w.legacyPickerCredentialRateOK(context.Background(), 99023) {
			t.Fatalf("★ 占用 = 闸值 %d ⇒ 必须拒绝（闸是硬上限）", nodeProbeCredentialRateCap)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("mock 期望未满足: %v", err)
		}
	})

	t.Run("占用超过闸值 ⇒ 拒绝", func(t *testing.T) {
		mock.ExpectQuery("FROM node_probe_runs").
			WithArgs(99023, winSec).
			WillReturnRows(pgxmock.NewRows([]string{"used"}).AddRow(nodeProbeCredentialRateCap + 7))
		if w.legacyPickerCredentialRateOK(context.Background(), 99023) {
			t.Fatalf("★ 占用 %d > 闸值 %d ⇒ 必须拒绝", nodeProbeCredentialRateCap+7, nodeProbeCredentialRateCap)
		}
	})
}

// TestLegacyPickerCredentialRateSQL_ReadsExecutionAndQueueSurfaces 钉住 SQL 形态：
// ① 必须读 node_probe_runs（执行面）；② 必须并上 credential_probe_queue 的
// ready/running 行；③ 必须带 expires_at > now() 的占用上界。
//
// ★ 为什么第三项是 load-bearing：ReviveExpiredReady（bg/probe_queue.go）
//
//	会把 attempt < max_attempts 的 'ready' 行**无限复活**（只续 TTL、不置 expired）
//	⇒ 没有 expires_at 上界 ⇒ 僵尸行把某凭据的闸**永久压成假**
//	⇒ 恢复路径对它的过期绑定永久 defer ⇒ 该凭据的 cmb.available 永远回不来。
func TestLegacyPickerCredentialRateSQL_ReadsExecutionAndQueueSurfaces(t *testing.T) {
	sql := legacyPickerCredentialRateSQL

	if !strings.Contains(sql, "FROM node_probe_runs") {
		t.Fatalf("★ 闸必须读执行面 node_probe_runs（真发过几轮）")
	}
	if !strings.Contains(sql, "FROM credential_probe_queue") {
		t.Fatalf("★ 闸必须并上「已入队未执行」的量（credential_probe_queue）")
	}
	if !strings.Contains(sql, "status IN ('ready', 'running')") {
		t.Fatalf("★ 闸的队列侧只计「仍在占用」的行（ready/running）")
	}
	if !strings.Contains(sql, "expires_at > now()") {
		t.Fatalf("★ 闸的队列侧必须有 expires_at 上界 —— 没有它，僵尸 'ready' 行" +
			"会把某凭据的闸永久压成假 ⇒ 该凭据永久不可路由")
	}
}

// TestLegacyPickerCredentialRateOK_FailOpen 钉住「读不到 ⇒ 放行」。
//
// ★ 为什么必须放行：度量失败不该阻塞恢复。与 L445 轮 SQL 侧闸、
//
//	credential_recovery 的闸（bg/credential_recovery.go#recoveryCredentialRateOK）
//	同一口径。
func TestLegacyPickerCredentialRateOK_FailOpen(t *testing.T) {
	t.Run("查询出错 ⇒ 放行", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		if err != nil {
			t.Fatalf("pgxmock.NewPool: %v", err)
		}
		defer mock.Close()
		w := &NodeProbeWorker{stateQueryDB: mock}
		mock.ExpectQuery("FROM node_probe_runs").
			WithArgs(99023, int(nodeProbeCredentialRateWindow.Seconds())).
			WillReturnError(errors.New("db down"))
		if !w.legacyPickerCredentialRateOK(context.Background(), 99023) {
			t.Fatalf("★ 度量失败必须放行（fail-open）—— 把读不到当成拒绝会阻塞恢复")
		}
	})

	t.Run("无行 ⇒ 放行", func(t *testing.T) {
		mock, err := pgxmock.NewPool()
		if err != nil {
			t.Fatalf("pgxmock.NewPool: %v", err)
		}
		defer mock.Close()
		w := &NodeProbeWorker{stateQueryDB: mock}
		mock.ExpectQuery("FROM node_probe_runs").
			WithArgs(99023, int(nodeProbeCredentialRateWindow.Seconds())).
			WillReturnRows(pgxmock.NewRows([]string{"used"}))
		if !w.legacyPickerCredentialRateOK(context.Background(), 99023) {
			t.Fatalf("★ 读不到（无行）必须放行（fail-open）")
		}
	})

	t.Run("nil worker / nil db ⇒ 放行", func(t *testing.T) {
		var nilWorker *NodeProbeWorker
		if !nilWorker.legacyPickerCredentialRateOK(context.Background(), 1) {
			t.Fatalf("★ nil worker 必须放行（不得 panic）")
		}
		w := &NodeProbeWorker{}
		if !w.legacyPickerCredentialRateOK(context.Background(), 1) {
			t.Fatalf("★ nil db 必须放行（不得 panic）")
		}
	})
}
