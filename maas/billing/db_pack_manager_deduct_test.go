package billing

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ★ ★ 而【★ 这份单测存在的理由 ★】★★★：★ 本轮修的那道缺陷是【★ 并发语义 ★】
// ★ 而【★ 并发语义在真库门里【★ 无 DSN 时静默 SKIP ★】★★ ★ ⇒ ⇒ 「折叠掉的
// SKIP 与通过无法区分」⇒ ⇒ **门在大多数环境里给不出任何证据** ★ ⇒ ⇒ 所以把
// 扣减核心接到**最小 DB 能力面**（★ packDeductStore ★）上、★ 用 fake store 在
// 纯单测里逐条判它 ★ ｜｜★★ ★ **而【★ fake store 必须复刻 Postgres 的关键语义 ★】**：
// ★ ① 守卫失配返回 **0 行**（★ 而不是报错 ★）★；★ ② **行级原子**（★ 同一行的
// 守卫校验与扣减是一个不可分割的临界区 ★）★；★ ③ 已 depleted／expired 的包
// **读出来是 0 行**（★ 而不是读出余额 ★）★ ⇒ ⇒ 只有这样、★ 单测里的并发结论
// 才与真库一致 ★ ｜｜★★ ★ 【★ 而【★ 「改回去必须翻红」是本门的第一职责 ★】★★★：
// ★ 下面每一条判据都对着「**旧实现（失配即换下一包）**」写成 ⇒ ⇒ 旧实现跑到
// 这份单测上必须红 ★

// fakePackRow 是 pgx.Row 的最小实现（★ 只支持本门用到的「读一个 int64」形态 ★）。
type fakePackRow struct {
	value int64
	found bool
}

func (r fakePackRow) Scan(dest ...any) error {
	if !r.found {
		return pgx.ErrNoRows
	}
	if len(dest) != 1 {
		return fmt.Errorf("fakePackRow: 期望 1 个目标参数、实得 %d", len(dest))
	}
	d, ok := dest[0].(*int64)
	if !ok {
		return fmt.Errorf("fakePackRow: 期望 *int64 目标参数、实得 %T", dest[0])
	}
	*d = r.value
	return nil
}

// fakePackStore 是 packDeductStore 的 fake 实现：内存里一张 booster_packs，
// 用一把互斥锁复刻 Postgres 的行级原子性。
type fakePackStore struct {
	mu       sync.Mutex
	balances map[int64]int64
	active   map[int64]bool

	execCalls []int64 // 每次 Exec 的扣减额度（按调用顺序）
	readCalls int
	execErr   error

	// beforeExec 在守卫校验**之前**被调用（★ 在锁内 ⇒ 可安全地注入「另一个
	// worker 抢走了一部分余额」★）—— 用它复刻真实并发里「快照与扣减之间
	// 余额被抢走」的时序。
	beforeExec func(packID int64, amount int64)
}

func newFakePackStore(packs ...*Pack) *fakePackStore {
	f := &fakePackStore{
		balances: make(map[int64]int64, len(packs)),
		active:   make(map[int64]bool, len(packs)),
	}
	for _, p := range packs {
		f.balances[p.PackID] = p.RemainingAmount
		f.active[p.PackID] = p.Status == "" || p.Status == "active"
	}
	return f
}

func (f *fakePackStore) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	amount, _ := args[0].(int64)
	packID, _ := args[1].(int64)

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.execErr != nil {
		return pgconn.CommandTag{}, f.execErr
	}
	f.execCalls = append(f.execCalls, amount)
	if f.beforeExec != nil {
		f.beforeExec(packID, amount)
	}
	bal, ok := f.balances[packID]
	if !ok {
		return pgconn.NewCommandTag("UPDATE 0"), nil
	}
	// ★ ★ 【★ 关键：★ 守卫【★ 只按收到的 SQL 里实际写了什么 ★】施加 ★】★★★：
	// ★ ★ 这不是装饰 —— ★ ★ **先前这一版 fake 把 SQL 整个忽略、★ 自己硬塞了
	// 守卫** ⇒ ⇒ **而那会让「★ 有人把守卫从 SQL 里删掉 ★」这件事【★ 完全测不到 ★】**
	// （★ 实测：★ 删掉 `remaining_amount >= $1` 后、★ 无库腿【★ 16 条全绿 ★】★
	// ⇒ ★ ⇒ **假绿 ★**）★ ⇒ ⇒ 所以这里改成：**SQL 里没有的守卫、fake 就不施加** ★
	// ⇒ ⇒ **放松守卫 ⇒ 无库腿当场打红** ★ ｜｜★★ ★ 【★ 三条守卫的判据 ★】★★：
	// ★ ① 余额守卫 `remaining_amount >= $1` ★；★ ② 状态守卫 `status = 'active'` ★；
	// ★ ③ 扣空置 `'depleted'` ★
	if strings.Contains(sql, "status = 'active'") && !f.active[packID] {
		return pgconn.NewCommandTag("UPDATE 0"), nil
	}
	if strings.Contains(sql, "remaining_amount >= $1") && bal < amount {
		// ★ 守卫失配 ⇒ 0 行（★ Postgres 的 UPDATE 语义 ★）
		return pgconn.NewCommandTag("UPDATE 0"), nil
	}
	f.balances[packID] = bal - amount
	if strings.Contains(sql, "'depleted'") && f.balances[packID] <= 0 {
		f.active[packID] = false
	}
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func (f *fakePackStore) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	packID, _ := args[0].(int64)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.readCalls++
	// ★ 同上：★ 只按收到的 SQL 里实际写了什么施加 ★
	if strings.Contains(sql, "status = 'active'") && !f.active[packID] {
		// ★ 已 depleted／expired 的包读出来是 0 行 ★
		return fakePackRow{found: false}
	}
	return fakePackRow{value: f.balances[packID], found: true}
}

func (f *fakePackStore) balance(packID int64) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.balances[packID]
}

func (f *fakePackStore) execAmounts() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]int64, len(f.execCalls))
	copy(out, f.execCalls)
	return out
}

// TestPackDeductSQLKeepsGuards 把两条 SQL 的守卫**钉成文本指纹**。
//
// ★ 【★ 为什么需要这条 ★】★★★：★ fake store 现在**按收到的 SQL 里实际写了
// 什么**施加守卫 ⇒ ⇒ 「放松守卫 ⇒ 无库腿打红」这件事已经由 fake 承担 ★
// ⇒ ⇒ 而**这条**把「★ 守卫确实就写在 SQL 里 ★」也变成**逐字可判**的读数 ★
// ⇒ ⇒ 两道合起来 ⇒ **扣减 SQL 的守卫被谁动过、这条腿都会红** ★
//
// ★ 【★ 而【★ 它的实测依据 ★】★★：★ 顾问复核用 `go test -overlay` 做过四个
// 变异体 ★ ⇒ ★ 删掉 `AND remaining_amount >= $1`（★ 变异体 B ★）时、★ **旧版
// fake 的无库腿 16 条全绿**（★ 假绿 ★）★ ⇒ ★ 而**真库腿**会红（★ 表上的
// `CHECK (remaining_amount >= 0)` 兜住、★ 于是扣成负数前就报错 ★）★ ⇒ ⇒
// **无库腿当时对「守卫被放松」是瞎的** ★ ⇒ ★ ⇒ 本条＋fake 的守卫生效化就是
// 为补这个洞 ★ ★★
func TestPackDeductSQLKeepsGuards(t *testing.T) {
	assert.Contains(t, packDeductSQL, "remaining_amount >= $1",
		"★ 扣减语句必须带余额守卫（★ 放松它＝放松超卖不变量 ★）★")
	assert.Contains(t, packDeductSQL, "status = 'active'",
		"★ 扣减语句必须带状态守卫（★ 否则已 depleted 的包会被再扣 ★）★")
	assert.Contains(t, packDeductSQL, "'depleted'",
		"★ 扣空必须置 depleted（★ 否则 GetPacks 仍会把它当有效包 ★）★")
	assert.Contains(t, packReadRemainingSQL, "status = 'active'",
		"★ 重读只看仍 active 的包（★ 否则已 depleted 的包会读出余额 ★）★")
}

// TestNextDeductAfterMiss 钉住「失配之后下一次扣多少」的三档口径。
//
// ★ 而【★ 这条判据的第三档（★ observed >= requested ⇒ 放弃该包 ★）是「不自旋」
// 的保证 ★】★ ⇒ ★ 改掉它、★ 扣减核心就会在「状态变了」那一族上**无限重试** ★
// ⇒ ⇒ 这条单测会红 ★
func TestNextDeductAfterMiss(t *testing.T) {
	cases := []struct {
		name      string
		requested int64
		observed  int64
		want      int64
		why       string
	}{
		{"余额为 0 ⇒ 换下一包", 30000, 0, 0, "该包已无可用余额"},
		{"读到负数 ⇒ 换下一包", 30000, -1, 0, "负余额不可为扣减额度"},
		{"余额未变 ⇒ 不重试", 30000, 30000, 0, "余额没被抢、状态又没变 ⇒ 重试多少次都失配"},
		{"余额反而变大 ⇒ 不重试", 30000, 40000, 0, "同上：不是「余额被抢」造成的失配"},
		{"余额被抢走一部分 ⇒ 以实际余额重试", 30000, 20000, 20000, "尾款还在 ⇒ 必须吃掉"},
		{"差 1 ⇒ 以实际余额重试", 30000, 29999, 29999, "同上"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := nextDeductAfterMiss(tc.requested, tc.observed)
			assert.Equal(t, tc.want, got, tc.why)
			if tc.want > 0 {
				assert.Less(t, got, tc.requested, "★ 重试额度必须严格小于上一次 ⇒ 循环才会终止 ★")
			}
		})
	}
}

// TestDeductOnePack_TailRetriedWithSmallerAmount 核心缺陷的正向判据：
// 快照说这个包还有 30000、并发者抢走 20000 ⇒ 只剩 10000 ⇒
// **必须以 10000 重试并扣成功**（★ 而旧实现在这里直接换下一包、扣成 0 ★）。
func TestDeductOnePack_TailRetriedWithSmallerAmount(t *testing.T) {
	store := newFakePackStore(&Pack{PackID: 1, RemainingAmount: 30000, Status: "active"})
	// 第一次 UPDATE 时，余额已被并发者抢走 20000 ⇒ 守卫失配
	store.beforeExec = func(packID int64, amount int64) {
		if amount == 30000 {
			store.balances[packID] = 10000
		}
	}

	got, err := deductOnePack(context.Background(), store, 1, 30000)
	require.NoError(t, err)
	assert.Equal(t, int64(10000), got, "★ 尾款必须被吃掉、而不是整段跳过 ★")
	assert.Equal(t, int64(0), store.balance(1), "★ 扣成功 ⇒ 该包被扣空 ★")
	assert.Equal(t, []int64{30000, 10000}, store.execAmounts(),
		"★ 必须是「原额度失配 → 以实际余额重试」两拍 ★")
}

// TestDeductOnePack_FirstTrySucceeds 首击即中时不得多做任何一次查询。
func TestDeductOnePack_FirstTrySucceeds(t *testing.T) {
	store := newFakePackStore(&Pack{PackID: 1, RemainingAmount: 30000, Status: "active"})

	got, err := deductOnePack(context.Background(), store, 1, 30000)
	require.NoError(t, err)
	assert.Equal(t, int64(30000), got)
	assert.Equal(t, int64(0), store.balance(1))
	assert.Equal(t, []int64{30000}, store.execAmounts(), "★ 首击即中 ⇒ 只该有一次 UPDATE ★")
	assert.Equal(t, 0, store.readCalls, "★ 首击即中 ⇒ 不该有重读 ★")
}

// TestDeductOnePack_EmptyPackGivesUp 空包：读一次就放弃、不得重试。
func TestDeductOnePack_EmptyPackGivesUp(t *testing.T) {
	store := newFakePackStore(&Pack{PackID: 1, RemainingAmount: 0, Status: "active"})
	store.active[1] = false // 已 depleted ⇒ 读出来是 0 行

	got, err := deductOnePack(context.Background(), store, 1, 30000)
	require.NoError(t, err)
	assert.Equal(t, int64(0), got)
	assert.Equal(t, []int64{30000}, store.execAmounts(), "★ 空包不该反复重试 ★")
	assert.Equal(t, 1, store.readCalls, "★ 只该读一次 ★")
}

// TestDeductOnePack_StatusChangedDoesNotSpin 「状态变了」那一族：失配后读到的
// 余额并不小于原额度 ⇒ 必须**放弃该包**（★ 而不是在它上面自旋 ★）。
func TestDeductOnePack_StatusChangedDoesNotSpin(t *testing.T) {
	store := newFakePackStore(&Pack{PackID: 1, RemainingAmount: 30000, Status: "active"})
	// 守卫失配、但余额其实没被抢（★ 状态变了那一族 ★）
	store.beforeExec = func(packID int64, amount int64) {
		if amount == 30000 {
			store.active[packID] = false
		}
	}

	got, err := deductOnePack(context.Background(), store, 1, 30000)
	require.NoError(t, err)
	assert.Equal(t, int64(0), got)
	assert.Equal(t, []int64{30000}, store.execAmounts(), "★ 不得反复重试同一个额度 ★")
	assert.Equal(t, 1, store.readCalls, "★ 只该读一次 ★")
}

// TestDeductOnePack_ExecErrorPropagates DB 错误必须原样上抛（★ 不得被当成
// 「扣不到」而静默吞掉 ★）。
func TestDeductOnePack_ExecErrorPropagates(t *testing.T) {
	store := newFakePackStore(&Pack{PackID: 1, RemainingAmount: 30000, Status: "active"})
	store.execErr = fmt.Errorf("boom")

	_, err := deductOnePack(context.Background(), store, 1, 30000)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
}

// TestDeductFromPacksCore_TailIsConsumed 核心级正向判据：
// 快照余额 30000、实际只剩 10000 ⇒ 扣减必须是 10000（★ 旧实现是 0 ★）。
func TestDeductFromPacksCore_TailIsConsumed(t *testing.T) {
	store := newFakePackStore(&Pack{PackID: 1, RemainingAmount: 30000, Status: "active"})
	store.beforeExec = func(packID int64, amount int64) {
		if amount == 30000 {
			store.balances[packID] = 10000
		}
	}
	// 快照：包里还有 30000（★ 与真实并发里「读到快照后才被抢」一致 ★）
	snapshot := []*Pack{{PackID: 1, RemainingAmount: 30000, Status: "active"}}

	deducted, remaining, err := deductFromPacksCore(context.Background(), store, snapshot, 30000)
	require.NoError(t, err)
	assert.Equal(t, int64(10000), deducted, "★ 尾款必须被扣到 ★")
	assert.Equal(t, int64(20000), remaining, "★ 扣不到的余额仍由调用方走 fallback ★")
	assert.Equal(t, int64(30000), deducted+remaining, "★ deducted + remaining ≡ amount 的恒等式不变 ★")
}

// TestDeductFromPacksCore_ConcurrentScarceStockFullyConsumed 并发抢稀缺库存：
// 10 个 worker 各要 30000、库存只有 100000 ⇒ 总扣减必须**恰好 100000**
// （★ 这正是 L166 `f020403abb` 写下的既有断言「scarce stock fully consumed by
// racing workers」★）★ ｜｜★★ ★ 而【★ 旧实现在这里扣成 90000 ★】★★：★ 抢到最后
// 那个 10000 的 worker 守卫失配 ⇒ 直接换下一包 ⇒ **尾款 10000 整段留在包里** ★
func TestDeductFromPacksCore_ConcurrentScarceStockFullyConsumed(t *testing.T) {
	const stock = int64(100000)
	const workers = 10
	const each = int64(30000)

	store := newFakePackStore(&Pack{PackID: 1, RemainingAmount: stock, Status: "active"})
	// ★ 所有 worker 都在**扣减发生之前**读到同一份快照 ★（★ 真实并发里正是
	// 如此：★ GetPacks 各自读、★ 扣减各自发生 ★）
	snapshot := func() []*Pack {
		return []*Pack{{PackID: 1, RemainingAmount: stock, Status: "active"}}
	}

	var wg sync.WaitGroup
	results := make([]int64, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			deducted, _, err := deductFromPacksCore(context.Background(), store, snapshot(), each)
			assert.NoError(t, err)
			results[idx] = deducted
		}(i)
	}
	wg.Wait()

	total := int64(0)
	for _, d := range results {
		assert.GreaterOrEqual(t, d, int64(0), "★ 扣减量不得为负 ★")
		total += d
	}
	assert.LessOrEqual(t, total, stock, "★ 绝不超卖 ★")
	assert.Equal(t, stock, total, "★ scarce stock fully consumed by racing workers ★")
	assert.Equal(t, int64(0), store.balance(1), "★ 库存必须被抢干净 ★")
}

// TestDeductFromPacksCore_NoOversellUnderContention 高压形态下的不超卖不变量：
// 20 个 worker 各要 700、库存 5000 ⇒ 总扣减 ≤ 5000（★ 且库存不为负 ★）。
func TestDeductFromPacksCore_NoOversellUnderContention(t *testing.T) {
	const stock = int64(5000)
	const workers = 20
	const each = int64(700)

	store := newFakePackStore(&Pack{PackID: 1, RemainingAmount: stock, Status: "active"})

	var wg sync.WaitGroup
	var mu sync.Mutex
	total := int64(0)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			deducted, _, err := deductFromPacksCore(context.Background(), store,
				[]*Pack{{PackID: 1, RemainingAmount: stock, Status: "active"}}, each)
			assert.NoError(t, err)
			mu.Lock()
			total += deducted
			mu.Unlock()
		}()
	}
	wg.Wait()

	assert.LessOrEqual(t, total, stock, "★ 绝不超卖 ★")
	assert.GreaterOrEqual(t, store.balance(1), int64(0), "★ 余额不负 ★")
}

// TestDeductFromPacksCore_MultiplePacks 多包形态：第一个包被并发抢空后仍要
// 继续扣第二个包（★ 扣减的策略顺序语义没变 ★）。
func TestDeductFromPacksCore_MultiplePacks(t *testing.T) {
	store := newFakePackStore(
		&Pack{PackID: 1, RemainingAmount: 10000, Status: "active"},
		&Pack{PackID: 2, RemainingAmount: 20000, Status: "active"},
	)
	// 第一个包在扣减瞬间被抢空
	store.beforeExec = func(packID int64, amount int64) {
		if packID == 1 {
			store.balances[1] = 0
			store.active[1] = false
		}
	}

	snapshot := []*Pack{
		{PackID: 1, RemainingAmount: 10000, Status: "active"},
		{PackID: 2, RemainingAmount: 20000, Status: "active"},
	}
	deducted, remaining, err := deductFromPacksCore(context.Background(), store, snapshot, 15000)
	require.NoError(t, err)
	assert.Equal(t, int64(15000), deducted, "★ 第一个包被抢空后、第二个包要接上并扣满 ★")
	assert.Equal(t, int64(0), remaining)
	assert.Equal(t, int64(5000), store.balance(2), "★ 第二个包扣掉 15000、余 5000 ★")
}
