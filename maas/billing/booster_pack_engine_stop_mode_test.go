package billing

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ★ ★ 而【★ 这份测试存在的理由 ★】★★★：★ L380 轮把「并发扣减的尾款」修成
// 「失配 → 重读实际余额 → 以更小额度重试」⇒ ★ ⇒ 而那个修法多了一条【★ 并发下
// **部分扣减** ★】的路 ★ ｜｜★★ ★ **而【★ 而【★ 那条后果必须【★ 用
// 证据说清 ★】★★】★★】：★ `stop` 模式下、★ 若扣减只覆盖了一部分（★ `deducted`
// > 0、★ `remaining` > 0 ★）⇒ ★ `buildResult` 会**直接返回错误** ★ ⇒ ★ ⇒ 而
// `SettleConsumption` 是【★ 先扣减、★ 后建结果 ★】★ ⇒ ★ ⇒ **请求报错、★ 而
// 那部分扣减已经提交到库里了** ★ ★
//
// ★ 【★ 而【★ 这条测试【★ 钉的是什么 ★】★★★】：★ 它钉的是**机制**（★ stop
// 模式下部分扣减 ⇒ 报错、而扣减已提交 ★）★ ⇒ ★ **它【★ 不证明 ★】任何
// 「★ 本轮改变了这个中间态 ★」的断言** ★ ｜｜★★ ★ **而【★ 一条顾问复核实测
// 出来的【★ 订正 ★】★★】★★：★ **该中间态【★ 先于 ★】L380 轮就存在** ★ ——
// ★ **旧实现在「快照新鲜、但余额小于请求」时同样产生它**（★ 实测逐字
// `(deducted=10000, remaining=20000)`、★ 库里余额归零、★ 同样报
// `insufficient pack balance` ★）★ ⇒ ★ ⇒ **所以它【★ 不是 ★】L380 轮新造的
// 类别、★ 而**任何**扣减覆盖不足请求的形态（★ 含单包 ★）都会产生它** ★
// ｜｜★★ ★ **而【★ L380 轮真正新增的是【★ 一条通往它的路径 ★】★★】**：★ 只有
// 在【★ 快照过期 ★】（★ 余额在 GetPacks 与扣减之间被并发者抢走 ★）时 ★ ⇒ ★
// 旧实现扣 0（★ **不产生**中间态 ★）★ 而新实现扣掉尾款（★ **产生**中间态 ★）
// ⇒ ★ ⇒ **所以「本轮扩大了发生面」这句话要成立、★ 必须靠两条证据合起来**：
// ★ ① `maas/billing/db_pack_manager_deduct_test.go` 里那条（★ 旧实现扣 0 ／
// ★ 新实现扣 10000 ★）★ **证明路径存在** ★；★ ② **本条**（★ 证明部分扣减 ⇒
// ★ 报错且已提交 ★）★ ⇒ ★ ⇒ **两条合起来才是完整证据** ★ ★★
//
// ★ 【★ 而【★ 为什么这条要写成测试、★ 而不是只写进台账 ★】★★★：★ 台账里写
// 「★ 推演 ★」只能登记、★ 而**写进测试**才把它变成【★ 可复算的读数 ★】★
// ★ ⇒ ⇒ 而它同时也是【★ 一条【★ 现状契约 ★】的钉子 ★】★ ⇒ ★ 若将来 owner
// 裁决要把它改成「要么全扣要么不扣」（★ 那需要跨包事务或回滚 ★）⇒ ★ ⇒
// **这条测试就会红**、★ 提醒改它的人：★ 语义变了 ★ ★★

// stopModePartialPackManager 是一个【★ 只按剧本演 ★】的 PackManager：
// 预演说「余额充足」（★ 于是 Calculate 这一路不报错 ★）★ 而真实扣减只扣到
// 一部分（★ 模拟并发抢走余额 ★）★。
type stopModePartialPackManager struct {
	previewDeducted  int64
	previewRemaining int64

	deducted  int64
	remaining int64

	deductCalls int
}

func (f *stopModePartialPackManager) GetPacks(ctx context.Context, tenantID string) ([]*Pack, error) {
	return nil, nil
}

func (f *stopModePartialPackManager) DeductFromPacks(ctx context.Context, tenantID string, amount int64, strategy string) (int64, int64, error) {
	f.deductCalls++
	return f.deducted, f.remaining, nil
}

func (f *stopModePartialPackManager) PreviewDeduction(ctx context.Context, tenantID string, amount int64, strategy string) (int64, int64, error) {
	return f.previewDeducted, f.previewRemaining, nil
}

func (f *stopModePartialPackManager) GetTotalRemaining(ctx context.Context, tenantID string) (int64, error) {
	return 0, nil
}

func (f *stopModePartialPackManager) AddPack(ctx context.Context, pack *Pack) error { return nil }

func (f *stopModePartialPackManager) ExpirePacks(ctx context.Context, tenantID string) error {
	return nil
}

// TestBoosterPackEngine_StopMode_PartialDeductionCommitsThenErrors 把 L380 轮
// 登记的那条「★ stop 模式在并发下的中间态 ★」从**推演**变成**实测**：
//
// ★ **预演说够**（★ 30000 全部能扣 ★）★ ⇒ ★ `Calculate` 这一路不报错 ★
// ★ **真实扣减只扣到一部分**（★ 扣了 10000、★ 还差 20000 ★）★
// ★ ⇒ ★ `SettleConsumption` **返回错误** ★
// ★ ⇒ ★ **而那次扣减已经发生**（★ `DeductFromPacks` 被调用过 ★）★
//
// ★ **⇒ ⇒ 这就是「★ 报错、★ 而钱已经扣了一部分 ★」那个中间态 ★** ★
// ★ ⇒ ★ 而它【★ 先于 ★】L380 轮就存在（★ 顾问复核实测：★ 旧实现在「快照新鲜、
// ★ 但余额小于请求」时同样产生它 ★）★ ⇒ ★ **所以本条【★ 不声称 ★】本轮扩大了
// ★ 它** ★（★ 那是文件头里那两条证据合起来才成立的断言 ★）★ ★★
func TestBoosterPackEngine_StopMode_PartialDeductionCommitsThenErrors(t *testing.T) {
	pm := &stopModePartialPackManager{
		previewDeducted:  30000, // ★ 预演：余额充足 ⇒ Calculate 不报错 ★
		previewRemaining: 0,
		deducted:         10000, // ★ 真实扣减：只扣到一部分（★ 并发抢走余额 ★）
		remaining:        20000,
	}
	engine := NewBoosterPackEngine("fifo", "stop", 0.015, "CNY", pm)

	now := time.Now()
	result, err := engine.SettleConsumption(context.Background(), &Consumption{
		TenantID:       "tenant_stop_mode",
		PeriodStart:    now,
		PeriodEnd:      now.Add(time.Minute),
		CreditsCharged: 30000,
	})

	// ★ stop 模式下余额不足 ⇒ 直接报错 ★
	require.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "insufficient pack balance")

	// ★ 而【★ 关键的那一条 ★】：★ 报错之前、★ 扣减已经发生 ★
	assert.Equal(t, 1, pm.deductCalls,
		"★ ★ 报错时扣减已经提交 ⇒ 这就是那个中间态（★ owner 待裁决 ★）★ ★")
}
