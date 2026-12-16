package distlock

// lock_pg_gate_test.go —— P1-4（PG advisory lock 兜底）的门。
//
// ★ 门的三条纪律（本仓既有教训）：
//
//	① **正控 + 负控两侧**：只断言「拿到锁」是不够的，必须同时断言
//	   「没拿到锁时**不许**发 unlock」「超预算时**一条连接都不许取**」。
//	② **判据指名形态**，不只是断言退出码：这里断言的是**发出去的 SQL 序列**
//	   与**池的取连接次数**，不是「没有报错」。
//	③ **接线门要能区分真分支与死分支**：`false &&` 类变异必须被抓住，
//	   且必须检测「结果写回」（赋给 gSweepDistLock 的值真的来自构造器）。
//
// ★ 为什么用假池而不是真库：211 的 PG17 是生产库，不能拿来跑门；
//
//	而 `pgxpool.Pool` 是具体类型 ⇒ 本轮已把最小面抽成 pgPool/pgConn 接口
//	（见 lock_pg.go 顶部注释）⇒ 门可以在**不连库**的前提下断言负控。

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// ───────────────────────── 假池 / 假连接 ─────────────────────────

type fakeRow struct {
	val bool
	err error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != 1 {
		return fmt.Errorf("fakeRow: unsupported dest arity %d", len(dest))
	}
	b, ok := dest[0].(*bool)
	if !ok {
		return fmt.Errorf("fakeRow: unsupported dest type %T", dest[0])
	}
	*b = r.val
	return nil
}

// fakeConn 记录**发出去的每一条 SQL**，供负控断言。
type fakeConn struct {
	mu sync.Mutex

	sqls []string

	tryResult bool
	tryErr    error
	unlockErr error
	pingErr   error

	released int
}

func (c *fakeConn) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sqls = append(c.sqls, sql)
	switch {
	case strings.Contains(sql, "pg_try_advisory_lock"):
		return fakeRow{val: c.tryResult, err: c.tryErr}
	case strings.Contains(sql, "pg_advisory_unlock"):
		return fakeRow{val: true, err: c.unlockErr}
	default:
		return fakeRow{err: fmt.Errorf("fakeConn: unexpected sql %q", sql)}
	}
}

func (c *fakeConn) Ping(context.Context) error { return c.pingErr }

func (c *fakeConn) Release() {
	c.mu.Lock()
	c.released++
	c.mu.Unlock()
}

func (c *fakeConn) snapshot() (sqls []string, released int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, len(c.sqls))
	copy(out, c.sqls)
	return out, c.released
}

func (c *fakeConn) countSQL(substr string) int {
	sqls, _ := c.snapshot()
	n := 0
	for _, s := range sqls {
		if strings.Contains(s, substr) {
			n++
		}
	}
	return n
}

type fakePool struct {
	mu sync.Mutex

	conns        []*fakeConn
	next         int
	acquireCount int
	acquireErr   error
}

func (p *fakePool) Acquire(context.Context) (pgConn, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.acquireCount++
	if p.acquireErr != nil {
		return nil, p.acquireErr
	}
	if p.next >= len(p.conns) {
		return nil, errors.New("fakePool: connection budget exhausted")
	}
	c := p.conns[p.next]
	p.next++
	return c, nil
}

func (p *fakePool) acquired() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.acquireCount
}

func newFakePool(n int, tryResult bool) (*fakePool, []*fakeConn) {
	conns := make([]*fakeConn, n)
	for i := range conns {
		conns[i] = &fakeConn{tryResult: tryResult}
	}
	return &fakePool{conns: conns}, conns
}

func autoOpts(key string) AcquireOpts {
	return AcquireOpts{Key: key, TTL: time.Minute, Mode: ModeWaitFollower, Scope: "auto"}
}

// ───────────────────────── 键映射 ─────────────────────────

// TestPGAdvisoryKeyStableAndNamespaced —— 正控：同键同值；负控：异键异值、
// 且与「不带前缀的裸 FNV」不同（证明前缀真的进了哈希，键空间不与仓内其它
// advisory lock 相撞）。
func TestPGAdvisoryKeyStableAndNamespaced(t *testing.T) {
	if PGAdvisoryKey("call_history_aggregate") != PGAdvisoryKey("call_history_aggregate") {
		t.Fatal("PGAdvisoryKey 必须对同一逻辑键返回同一 int64（跨进程互斥的前提）")
	}
	if PGAdvisoryKey("a") == PGAdvisoryKey("b") {
		t.Fatal("不同逻辑键必须映射到不同 advisory key")
	}
	bare := fnv.New64a()
	bare.Write([]byte("call_history_aggregate"))
	if int64(bare.Sum64()) == PGAdvisoryKey("call_history_aggregate") {
		t.Fatal("键必须带 llmgw:distlock:pg: 前缀，否则与仓内其它 advisory lock 键空间相撞")
	}
}

// ───────────────────────── leader / follower ─────────────────────────

// TestPGManagerLeaderAcquiresLocksAndReleasesOnce —— 正控：拿到锁 ⇒ leader，
// Release 发**恰好一条** unlock 且归还连接；负控：重复 Release **不得**再发 unlock。
func TestPGManagerLeaderAcquiresLocksAndReleasesOnce(t *testing.T) {
	pool, conns := newFakePool(1, true)
	mgr := newPGManagerFromPool(pool, 4)

	h, err := mgr.Acquire(context.Background(), autoOpts("k1"))
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if !h.IsLeader() {
		t.Fatal("pg_try_advisory_lock 返回 true 时必须是 leader")
	}
	if mgr.HeldCount() != 1 {
		t.Fatalf("HeldCount = %d，want 1", mgr.HeldCount())
	}
	if conns[0].countSQL("pg_try_advisory_lock") != 1 {
		t.Fatalf("必须恰好发一条 pg_try_advisory_lock，实际 %d", conns[0].countSQL("pg_try_advisory_lock"))
	}

	h.Release(context.Background())
	if conns[0].countSQL("pg_advisory_unlock") != 1 {
		t.Fatalf("Release 必须发恰好一条 pg_advisory_unlock，实际 %d", conns[0].countSQL("pg_advisory_unlock"))
	}
	if _, released := conns[0].snapshot(); released != 1 {
		t.Fatalf("连接必须归还池一次，实际 %d", released)
	}
	if mgr.HeldCount() != 0 {
		t.Fatalf("Release 后 HeldCount = %d，want 0", mgr.HeldCount())
	}

	// ★ 负控：重复 Release 幂等，不得再发第二条 unlock。
	h.Release(context.Background())
	if got := conns[0].countSQL("pg_advisory_unlock"); got != 1 {
		t.Fatalf("重复 Release 不得再发 unlock，实际累计 %d", got)
	}
}

// TestPGManagerFollowerIsTerminalAndNeverUnlocks —— 正控：没拿到锁 ⇒ 非 leader
// 且 Wait 立即返回非 nil（本轮不等待）；★负控：**绝不能**发 unlock，也**绝不能**
// 把连接留在手里。
func TestPGManagerFollowerIsTerminalAndNeverUnlocks(t *testing.T) {
	pool, conns := newFakePool(1, false)
	mgr := newPGManagerFromPool(pool, 4)

	h, err := mgr.Acquire(context.Background(), autoOpts("k1"))
	if err != nil {
		t.Fatalf("Acquire 不应报错（follower 是正常结果）：%v", err)
	}
	if h.IsLeader() {
		t.Fatal("pg_try_advisory_lock 返回 false 时不得是 leader")
	}
	if waitErr := h.Wait(context.Background()); waitErr == nil {
		t.Fatal("PG 兜底的 follower 必须是 terminal：Wait 必须立即返回非 nil（本轮不等待）")
	}
	if got := conns[0].countSQL("pg_advisory_unlock"); got != 0 {
		t.Fatalf("★ follower 绝不能发 unlock（它没持有锁），实际 %d", got)
	}
	if _, released := conns[0].snapshot(); released != 1 {
		t.Fatalf("follower 必须立刻归还连接，实际归还 %d 次", released)
	}
	if mgr.HeldCount() != 0 {
		t.Fatalf("follower 不得进持有表，HeldCount = %d", mgr.HeldCount())
	}
}

// TestPGManagerBudgetExhaustedSkipsWithoutTakingConnection —— ★ 本轮最关键的一条：
// 超出租约预算时必须**安全跳过**（terminal follower），且**一条连接都不许取**。
// 若退化成「取不到连接 ⇒ 报错」，上层 acquireSweepDistLock 会放行双跑。
func TestPGManagerBudgetExhaustedSkipsWithoutTakingConnection(t *testing.T) {
	pool, _ := newFakePool(4, true)
	mgr := newPGManagerFromPool(pool, 1)

	h1, err := mgr.Acquire(context.Background(), autoOpts("k1"))
	if err != nil || !h1.IsLeader() {
		t.Fatalf("第一把锁必须是 leader：err=%v", err)
	}
	if pool.acquired() != 1 {
		t.Fatalf("第一把锁应取 1 条连接，实际 %d", pool.acquired())
	}

	h2, err := mgr.Acquire(context.Background(), autoOpts("k2"))
	if err != nil {
		t.Fatalf("超预算不得报错（报错会被上层当成无互斥而放行）：%v", err)
	}
	if h2.IsLeader() {
		t.Fatal("超预算时不得成为 leader")
	}
	if h2.Wait(context.Background()) == nil {
		t.Fatal("超预算的 handle 必须是 terminal follower")
	}
	// ★ 负控：超预算时**不得**再取连接（不与请求路径抢池子）。
	if pool.acquired() != 1 {
		t.Fatalf("★ 超预算时不得取连接，实际累计取 %d 条", pool.acquired())
	}

	// 预算释放后，同一键可以重新成为 leader。
	h1.Release(context.Background())
	h3, err := mgr.Acquire(context.Background(), autoOpts("k2"))
	if err != nil || !h3.IsLeader() {
		t.Fatalf("预算释放后应能再拿锁：err=%v leader=%v", err, h3 != nil && h3.IsLeader())
	}
}

// TestPGManagerDuplicateKeyInSameProcessIsFollower —— 本进程已持有该键时，
// 另一条连接取不到同一把会话锁 ⇒ 必须是 follower，且不额外占预算。
func TestPGManagerDuplicateKeyInSameProcessIsFollower(t *testing.T) {
	pool, _ := newFakePool(4, true)
	mgr := newPGManagerFromPool(pool, 4)

	h1, err := mgr.Acquire(context.Background(), autoOpts("same"))
	if err != nil || !h1.IsLeader() {
		t.Fatalf("第一把必须是 leader：err=%v", err)
	}
	h2, err := mgr.Acquire(context.Background(), autoOpts("same"))
	if err != nil {
		t.Fatalf("重复键不得报错：%v", err)
	}
	if h2.IsLeader() {
		t.Fatal("同键第二次 Acquire 必须是 follower")
	}
	if pool.acquired() != 1 {
		t.Fatalf("重复键不得额外取连接，实际累计 %d", pool.acquired())
	}
	if mgr.HeldCount() != 1 {
		t.Fatalf("HeldCount = %d，want 1", mgr.HeldCount())
	}
}

// TestPGManagerUnlockFailureDropsLease —— 解锁失败必须：返回错误、把租约从持有表
// 摘掉、且把连接归还（★ 归还的是「坏连接」——pgxpool 会销毁它，否则锁会被
// 下一个使用者继承）。
func TestPGManagerUnlockFailureDropsLease(t *testing.T) {
	pool, conns := newFakePool(1, true)
	conns[0].unlockErr = errors.New("boom")
	mgr := newPGManagerFromPool(pool, 4)

	h, err := mgr.Acquire(context.Background(), autoOpts("k1"))
	if err != nil || !h.IsLeader() {
		t.Fatalf("必须是 leader：err=%v", err)
	}
	h.Release(context.Background())

	if mgr.HeldCount() != 0 {
		t.Fatalf("解锁失败后租约必须从持有表摘掉（否则预算被永久占用），HeldCount = %d", mgr.HeldCount())
	}
	if _, released := conns[0].snapshot(); released != 1 {
		t.Fatalf("解锁失败也必须归还/丢弃连接，实际 %d", released)
	}
}

// TestPGManagerCheckUsesPing —— leader 的 Check 走 Ping；Ping 失败 ⇒ ErrLeaseLost。
func TestPGManagerCheckUsesPing(t *testing.T) {
	pool, conns := newFakePool(1, true)
	mgr := newPGManagerFromPool(pool, 4)

	h, err := mgr.Acquire(context.Background(), autoOpts("k1"))
	if err != nil || !h.IsLeader() {
		t.Fatalf("必须是 leader：err=%v", err)
	}
	if err := h.Check(context.Background()); err != nil {
		t.Fatalf("连接健康时 Check 应为 nil：%v", err)
	}
	conns[0].pingErr = errors.New("conn dead")
	if err := h.Check(context.Background()); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("Ping 失败必须报 ErrLeaseLost，实际 %v", err)
	}
}

// TestPGManagerCloseReleasesEveryLease —— Close 必须解锁并归还**每一条**租约。
func TestPGManagerCloseReleasesEveryLease(t *testing.T) {
	pool, conns := newFakePool(3, true)
	mgr := newPGManagerFromPool(pool, 4)

	for _, k := range []string{"a", "b", "c"} {
		if h, err := mgr.Acquire(context.Background(), autoOpts(k)); err != nil || !h.IsLeader() {
			t.Fatalf("Acquire(%s) 必须是 leader：err=%v", k, err)
		}
	}
	mgr.Close()
	for i, c := range conns {
		if got := c.countSQL("pg_advisory_unlock"); got != 1 {
			t.Fatalf("conn[%d] Close 后必须发恰好一条 unlock，实际 %d", i, got)
		}
		if _, released := c.snapshot(); released != 1 {
			t.Fatalf("conn[%d] Close 后必须归还连接，实际 %d", i, released)
		}
	}
	if mgr.HeldCount() != 0 {
		t.Fatalf("Close 后 HeldCount = %d，want 0", mgr.HeldCount())
	}
	// ★ 负控：Close 之后再 Acquire 必须被拒（不得复活）。
	if _, err := mgr.Acquire(context.Background(), autoOpts("d")); !errors.Is(err, ErrNotEnabled) {
		t.Fatalf("Close 后 Acquire 必须返回 ErrNotEnabled，实际 %v", err)
	}
}

// TestPGManagerRejectsInvalidOpts —— 空键与非法模式必须报错，且**不得**取连接。
func TestPGManagerRejectsInvalidOpts(t *testing.T) {
	pool, _ := newFakePool(2, true)
	mgr := newPGManagerFromPool(pool, 4)

	if _, err := mgr.Acquire(context.Background(), AcquireOpts{Key: "", Mode: ModeWaitFollower}); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("空键必须返回 ErrInvalidKey，实际 %v", err)
	}
	if _, err := mgr.Acquire(context.Background(), AcquireOpts{Key: "k", Mode: Mode(99)}); !errors.Is(err, ErrUnsupportedMode) {
		t.Fatalf("非法模式必须返回 ErrUnsupportedMode，实际 %v", err)
	}
	if pool.acquired() != 0 {
		t.Fatalf("★ 参数非法时不得取连接，实际 %d", pool.acquired())
	}
}

// TestPGManagerDisabledWhenPoolNil —— nil 池 ⇒ ErrNotEnabled（调用方按「没有兜底」处理）。
func TestPGManagerDisabledWhenPoolNil(t *testing.T) {
	mgr := newPGManagerFromPool(nil, 4)
	if mgr.Enabled() {
		t.Fatal("nil 池时 Enabled 必须为 false")
	}
	if _, err := mgr.Acquire(context.Background(), autoOpts("k")); !errors.Is(err, ErrNotEnabled) {
		t.Fatalf("必须返回 ErrNotEnabled，实际 %v", err)
	}
}

// TestPGManagerPropagatesPoolAcquireError —— 取连接失败必须是**错误**（不是 follower）：
// 这条路径上层会放行，但它是「PG 真的不可用」⇒ 与「超预算」是两种形态，必须可区分。
func TestPGManagerPropagatesPoolAcquireError(t *testing.T) {
	pool, _ := newFakePool(1, true)
	pool.acquireErr = errors.New("pool exhausted")
	mgr := newPGManagerFromPool(pool, 4)

	h, err := mgr.Acquire(context.Background(), autoOpts("k"))
	if err == nil {
		t.Fatalf("取连接失败必须报错，实际拿到 handle=%v", h)
	}
	if mgr.HeldCount() != 0 {
		t.Fatalf("失败路径不得占持有表，HeldCount = %d", mgr.HeldCount())
	}
}

// ───────────────────────── 预算与环境开关 ─────────────────────────

func TestPGMaxLeasesFromEnv(t *testing.T) {
	if got := pgMaxLeasesFromEnv(); got != pgMaxLeasesDefault {
		t.Fatalf("未设置时应为默认 %d，实际 %d", pgMaxLeasesDefault, got)
	}
	t.Setenv(pgMaxLeasesEnv, "2")
	if got := pgMaxLeasesFromEnv(); got != 2 {
		t.Fatalf("显式 2 应被尊重，实际 %d", got)
	}
	for _, bad := range []string{"0", "-1", "abc", "1.5"} {
		t.Setenv(pgMaxLeasesEnv, bad)
		if got := pgMaxLeasesFromEnv(); got != pgMaxLeasesDefault {
			t.Fatalf("非法值 %q 应回落默认 %d，实际 %d", bad, pgMaxLeasesDefault, got)
		}
	}
}

func TestPGFallbackEnabledFromEnv(t *testing.T) {
	if !pgFallbackEnabledFromEnv() {
		t.Fatal("未设置时兜底必须默认开启")
	}
	for _, off := range []string{"false", "0", "no", "off", "FALSE", "Off"} {
		t.Setenv(pgFallbackEnv, off)
		if pgFallbackEnabledFromEnv() {
			t.Fatalf("%q 必须关掉兜底", off)
		}
	}
	t.Setenv(pgFallbackEnv, "true")
	if !pgFallbackEnabledFromEnv() {
		t.Fatal("true 必须保持开启")
	}
}

// ───────────────────────── FallbackManager ─────────────────────────

// TestFallbackManagerUsesPGWhenRedisAbsent —— 正控：无 Redis、有 PG ⇒ 走 PG。
func TestFallbackManagerUsesPGWhenRedisAbsent(t *testing.T) {
	pool, _ := newFakePool(1, true)
	m := &FallbackManager{pg: newPGManagerFromPool(pool, 4)}

	if !m.Enabled() || !m.HasPGFallback() {
		t.Fatal("有 PG 兜底时 Enabled/HasPGFallback 必须为 true")
	}
	h, err := m.Acquire(context.Background(), autoOpts("k"))
	if err != nil || !h.IsLeader() {
		t.Fatalf("必须经 PG 成为 leader：err=%v", err)
	}
}

// TestFallbackManagerFallsBackWhenRedisAcquireFails —— ★ 正控：Redis 可用但
// Acquire 失败（Redis 正在抖）⇒ 必须回落 PG，而不是把错误抛给上层（上层会放行）。
func TestFallbackManagerFallsBackWhenRedisAcquireFails(t *testing.T) {
	// 指向一个必然拒绝连接的端口 ⇒ RedisManager.Enabled() 为 true 但 Acquire 失败。
	dead := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	t.Cleanup(func() { _ = dead.Close() })

	pool, conns := newFakePool(1, true)
	m := &FallbackManager{redis: NewRedisManager(dead), pg: newPGManagerFromPool(pool, 4)}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	h, err := m.Acquire(ctx, autoOpts("k"))
	if err != nil {
		t.Fatalf("Redis 失败时必须回落 PG，不得把错误抛给上层：%v", err)
	}
	if !h.IsLeader() {
		t.Fatal("回落 PG 后应成为 leader")
	}
	if conns[0].countSQL("pg_try_advisory_lock") != 1 {
		t.Fatalf("必须真的向 PG 取锁，实际 %d 条", conns[0].countSQL("pg_try_advisory_lock"))
	}
}

// TestFallbackManagerPrefersRedisWhenHealthy —— 正控：Redis 健康 ⇒ 不碰 PG。
func TestFallbackManagerPrefersRedisWhenHealthy(t *testing.T) {
	mr := newMiniredisForPGGate(t)
	pool, conns := newFakePool(1, true)
	m := &FallbackManager{redis: NewRedisManager(mr), pg: newPGManagerFromPool(pool, 4)}

	h, err := m.Acquire(context.Background(), autoOpts("k"))
	if err != nil {
		t.Fatalf("Redis 健康时 Acquire 不应报错：%v", err)
	}
	if h == nil {
		t.Fatal("必须返回 handle")
	}
	if pool.acquired() != 0 || conns[0].countSQL("pg_try_advisory_lock") != 0 {
		t.Fatalf("★ Redis 健康时不得碰 PG：取连接 %d 次 / try_lock %d 条",
			pool.acquired(), conns[0].countSQL("pg_try_advisory_lock"))
	}
}

// TestFallbackManagerFailsClosedWhenAllBackendsFail —— ★★ P1-4 遗留缺口的门。
//
// 形态：Redis **已配置但不可用** + PG **已配置但不可用**（池取连接失败）。
// 期望：**terminal follower**（本轮安全跳过），**不是** (nil, err)。
//
// ★ 为什么必须是 follower 而不是错误：bg/auto_route_distlock.go:69-75 收到
//
//	非 ErrNotEnabled 的错误只记 Warn 然后返回 nil ⇒ 放行双跑 ⇒ 两个副本各带
//	独立 watermark 互相覆盖桶（call_history_aggregator.go:376-378 自述这是
//	正确性承重前提）。
//
// ★ 为什么这个改法安全：8 个 sweep 消费侧本来就是
//
//	`if h != nil { if !h.IsLeader() { 跳过本轮 } }`，且**没有一处**调 Wait()
//	（会调 Wait() 的 admin 标题锁被排除在 FallbackManager 之外）。
func TestFallbackManagerFailsClosedWhenAllBackendsFail(t *testing.T) {
	dead := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	t.Cleanup(func() { _ = dead.Close() })

	pool, _ := newFakePool(1, true)
	pool.acquireErr = errors.New("pg pool exhausted")

	m := &FallbackManager{redis: NewRedisManager(dead), pg: newPGManagerFromPool(pool, 4)}
	if !m.Enabled() {
		t.Fatal("两个后端都**已配置**时 Enabled 必须为 true（否则走的是「未配置」档）")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	h, err := m.Acquire(ctx, autoOpts("k"))
	if err != nil {
		t.Fatalf("★ 两后端都不可用时不得返回错误（错误会让上层放行双跑）：%v", err)
	}
	if h == nil {
		t.Fatal("★ 必须返回 terminal follower，不得返回 nil（nil = 放行）")
	}
	if h.IsLeader() {
		t.Fatal("两后端都不可用时不得成为 leader")
	}
	if waitErr := h.Wait(context.Background()); waitErr == nil {
		t.Fatal("★ 必须是 terminal：Wait 立即返回非 nil")
	}
}

// TestFallbackManagerUnconfiguredStillFailsOpen —— ★ 负控：「未配置」那一档
// **行为必须不变**（返回 ErrNotEnabled ⇒ 上层放行）。
//
// 这是两态降级的另一半：已配置但不可用 ⇒ fail-closed；未配置 ⇒ 既有行为。
func TestFallbackManagerUnconfiguredStillFailsOpen(t *testing.T) {
	m := NewFallbackManager(nil, nil)
	if _, err := m.Acquire(context.Background(), autoOpts("k")); !errors.Is(err, ErrNotEnabled) {
		t.Fatalf("★ 未配置时必须仍是 ErrNotEnabled（既有放行行为不变），实际 %v", err)
	}
}

// TestFallbackManagerBothBackendsUnavailable —— 负控：两个后端都没有 ⇒
// Enabled 为 false（上层按既有「无互斥」处理，★ 行为不变）。
func TestFallbackManagerBothBackendsUnavailable(t *testing.T) {
	m := NewFallbackManager(nil, nil)
	if m.Enabled() {
		t.Fatal("两个后端都没有时 Enabled 必须为 false")
	}
	if m.HasPGFallback() {
		t.Fatal("HasPGFallback 必须为 false")
	}
	if _, err := m.Acquire(context.Background(), autoOpts("k")); !errors.Is(err, ErrNotEnabled) {
		t.Fatalf("必须返回 ErrNotEnabled，实际 %v", err)
	}
}

// TestFallbackManagerKillSwitchDisablesPG —— 杀开关：显式 false ⇒ 不建 PG 后端。
func TestFallbackManagerKillSwitchDisablesPG(t *testing.T) {
	t.Setenv(pgFallbackEnv, "false")
	m := NewFallbackManager(nil, &pgxpool.Pool{})
	if m.HasPGFallback() {
		t.Fatal("杀开关关闭时不得装配 PG 兜底")
	}
	if m.Enabled() {
		t.Fatal("无 Redis + 杀开关关闭 ⇒ Enabled 必须为 false（行为与改造前一致）")
	}
}

// TestFallbackManagerNilReceiver —— typed-nil 安全：装配层若传入 nil 指针，
// 不得 panic。
func TestFallbackManagerNilReceiver(t *testing.T) {
	var m *FallbackManager
	if m.Enabled() || m.HasPGFallback() || m.HeldPGLeases() != 0 {
		t.Fatal("nil receiver 必须报告「不可用」")
	}
	if _, err := m.Acquire(context.Background(), autoOpts("k")); !errors.Is(err, ErrNotEnabled) {
		t.Fatalf("nil receiver 必须返回 ErrNotEnabled，实际 %v", err)
	}
	m.Close() // 不得 panic
}

// ───────────────────────── 接线门（读 cmd/gateway/main.go 源码） ─────────────────────────

// TestSweepDistLockWiringInMainGo —— 装配层的三条判据：
//
//	① **结果写回**：gSweepDistLock 必须真的被赋成 NewFallbackManager 的返回值
//	   （只声明不赋值 ⇒ 编译不过，但「赋成 nil」这类变异必须被抓住）；
//	② **恒假项检测**：赋值不得藏在 `false &&` 之类的死分支后面；
//	③ **排除清单**（★ 本轮实测读码后定的口径）：admin 标题锁与两个自带 PG 锁的
//	   worker **不得**接 PG 兜底，否则请求路径会把「无 Redis 照常生成」变成 409。
func TestSweepDistLockWiringInMainGo(t *testing.T) {
	path := filepath.Join("..", "..", "cmd", "gateway", "main.go")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", path, err)
	}
	src := string(raw)

	// ① 结果写回
	if !strings.Contains(src, "sweepDistLockMgr := distlock.NewFallbackManager(fpSlotRedis, pgPoolForSweepLock)") {
		t.Fatal("必须用 NewFallbackManager 构造 sweep 锁管理器")
	}
	if !strings.Contains(src, "gSweepDistLock = sweepDistLockMgr") {
		t.Fatal("★ 必须把构造结果写回 gSweepDistLock（只声明不赋值 ⇒ 11 处使用点拿到 nil）")
	}

	// ② 恒假项检测：赋值点前 25 行内不得出现死分支守卫
	idx := strings.Index(src, "gSweepDistLock = sweepDistLockMgr")
	if idx < 0 {
		t.Fatal("找不到赋值点")
	}
	start := idx - 1500
	if start < 0 {
		start = 0
	}
	window := src[start:idx]
	for _, dead := range []string{"false &&", "if false", "1 == 2", "0 == 1"} {
		if strings.Contains(window, dead) {
			t.Fatalf("★ 赋值点前不得有恒假守卫 %q（死分支会让兜底永不装配）", dead)
		}
	}

	// ③ 排除清单
	for _, forbidden := range []string{
		"adminHandler.SetTitleDistLock(gSweepDistLock)",
		"materializedViewRefresher.SetDistLock(gSweepDistLock)",
		"tuningViewRefresher.SetDistLock(gSweepDistLock)",
	} {
		if strings.Contains(src, forbidden) {
			t.Fatalf("★ %s 不得接 PG 兜底：前两者自带 PG advisory lock；后者是请求路径，terminal follower 会返 409", forbidden)
		}
	}
	if !strings.Contains(src, "adminHandler.SetTitleDistLock(distlock.NewRedisManager(fpSlotRedis))") {
		t.Fatal("admin 标题锁必须保持 Redis-only")
	}

	// ④ 覆盖面：恰好 8 个 sweep 作业接兜底
	if got := strings.Count(src, "SetDistLock(gSweepDistLock)"); got != 8 {
		t.Fatalf("接 PG 兜底的 sweep 作业数 = %d，want 8", got)
	}

	// ⑤ 关闭路径：必须注册 Close（否则进程退出前不主动解锁）
	if !strings.Contains(src, "defer sweepDistLockMgr.Close()") {
		t.Fatal("必须 defer sweepDistLockMgr.Close()")
	}
}

// ───────────────────────── 辅助 ─────────────────────────

func newMiniredisForPGGate(t *testing.T) *redis.Client {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return rdb
}

// 编译期断言：假池/假连接必须真的满足接口（否则门是空的）。
var (
	_ pgPool  = (*fakePool)(nil)
	_ pgConn  = (*fakeConn)(nil)
	_ pgx.Row = fakeRow{}
)
