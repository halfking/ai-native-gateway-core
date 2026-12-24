package bg

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ★ 2026-12-25（L474）：PartitionManager 启动后不再立刻 promote。
// 旧实现 runPromote 在 ready 关闭后直接调用 promoteDefaultToPartitions ⇒
// 每次网关启动（蓝绿候选槽启动、副节点重启）都会立刻搬运 session_turns_hot
// （211 实测 18 万行 / 5 GB），把同库 V2 对账覆盖率查询拖过 30s 超时 ⇒
// 部署验收 503 回退。
type promoteStartupSpyDB struct {
	beginCalls atomic.Int32
}

type promoteStartupErrRow struct{}

func (promoteStartupErrRow) Scan(...any) error { return errors.New("fake row") }

func (d *promoteStartupSpyDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unexpected Exec")
}

func (d *promoteStartupSpyDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("unexpected Query")
}

func (d *promoteStartupSpyDB) QueryRow(context.Context, string, ...any) pgx.Row {
	return promoteStartupErrRow{}
}

func (d *promoteStartupSpyDB) Begin(context.Context) (pgx.Tx, error) {
	d.beginCalls.Add(1)
	return nil, errors.New("stop before tx")
}

func (d *promoteStartupSpyDB) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) {
	d.beginCalls.Add(1)
	return nil, errors.New("stop before tx")
}

func TestPartitionManagerPromoteWaitsForStartupDelay(t *testing.T) {
	spy := &promoteStartupSpyDB{}
	pm := NewPartitionManager(spy, time.Hour)
	pm.promoteStartupDelay = time.Hour
	// runPromote 正常由 Start 启动、等 run() 关闭 ready；这里绕过 run()，
	// 直接关闭 ready 只测 runPromote 的启动等待。
	close(pm.ready)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go pm.runPromote(ctx)

	time.Sleep(120 * time.Millisecond)
	if n := spy.beginCalls.Load(); n != 0 {
		t.Fatalf("启动延迟未到期不应开始 promote（Begin 调用 %d 次）", n)
	}

	cancel()
	select {
	case <-pm.promoteDone:
	case <-time.After(2 * time.Second):
		t.Fatal("ctx 取消后 runPromote 未退出")
	}
	if n := spy.beginCalls.Load(); n != 0 {
		t.Fatalf("ctx 取消后不应触发 promote（Begin 调用 %d 次）", n)
	}
}

func TestPartitionManagerPromoteDelayDefaultsToOneInterval(t *testing.T) {
	pm := NewPartitionManager(nil, time.Hour)
	if got := pm.promoteDelay(); got != DefaultPromoteInterval {
		t.Fatalf("promoteDelay() = %v, want %v", got, DefaultPromoteInterval)
	}
	pm.promoteStartupDelay = 0
	if got := pm.promoteDelay(); got != DefaultPromoteInterval {
		t.Fatalf("zero promoteStartupDelay should fall back to %v, got %v", DefaultPromoteInterval, got)
	}
}
