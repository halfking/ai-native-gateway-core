package distlock

// lock_pg.go —— PG advisory lock 兜底后端（2026-12-16 P1-4）。
//
// ★ 为什么需要这个后端（多副本形态）：
//
//	`LocalManager`（lock_local.go）是**单进程**兜底 ⇒ 它的互斥表是**进程内
//	map** ⇒ N 个副本各有各的表 ⇒ **跨副本完全无效**。
//
//	而 distlock 在这些 sweep 作业里是**正确性的承重前提**，不只是"省点
//	出网成本"——call_history_aggregator.go:376-378 自述：
//
//		"correctness rests on the replace semantics PLUS the R36 single-writer
//		 distlock (two instances with independent watermarks would clobber
//		 each other's buckets despite the replace)"
//
//	⇒ Redis 一挂（Redis 与 PG 是**两个独立**的共享后端）⇒ 两个副本同时跑
//	  同一族 sweep ⇒ 各自带**独立 watermark** ⇒ 互相覆盖对方的桶 ⇒ 数据丢失。
//
// ★ 为什么用 PG 做兜底（而不是要求运维保证 Redis 不挂）：
//
//	① PG 在这个部署形态里是**必需的**（会话/凭据/账本都在它上面）⇒
//	   它的可用性要求**高于** Redis（后者只是互斥与缓存）。
//	② 仓内已有大量 `pg_try_advisory_xact_lock` / `pg_try_advisory_lock` 的
//	   既成范式（bg/partition_manager.go、db/db.go、bg/materialized_view_refresher.go）
//	   ⇒ 复用同一把尺子，不引入新的互斥语义。
//
// ★ 会话级锁 vs 事务级锁：
//
//	本后端必须用**会话级** `pg_try_advisory_lock` —— 因为锁要跨**多个
//	事务**存活（sweep 作业的每一批写入都是独立事务）⇒ 事务级锁在事务提交
//	时就释放了，起不到互斥作用。
//	⇒ 代价：必须**显式解锁**，且每把锁**独占一条池连接**（锁随连接生死）。
//
// ★★ 租约预算（★ 本轮补的、缺了就等于没兜底的一条）：
//
//	每把会话级锁独占一条连接 ⇒ 若不设上限，池子被锁占满 ⇒
//	`pool.Acquire` 超时 ⇒ `acquireSweepDistLock` 记 Warn 后**返回 nil**
//	（bg/auto_route_distlock.go:69-75）⇒ **放行双跑** ⇒ 正是要堵的缺口。
//	⇒ ★ 所以超预算时必须返回**terminal follower**（安全跳过本轮），
//	**而不是**错误（错误会被上层当成"没有互斥"而放行）。
//	⇒ 默认上限 4（211 实测每副本池上限 16 ⇒ 锁最多占 25%），
//	`LLM_GATEWAY_DISTLOCK_PG_MAX_LEASES` 可覆盖。
//
// ★ 与 Redis Manager 的关系：**并列的兜底**，不是替代。
//	装配层（cmd/gateway）负责在 Redis Manager 不可用时选本后端。

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// ───────────────────────── 可测性：最小接口面 ─────────────────────────
//
// ★ 为什么抽接口：`pgxpool.Pool` / `pgxpool.Conn` 是具体类型 ⇒ 门测试
//
//	无法在**不连真库**的前提下断言「没拿到锁时不得发 unlock」「超预算时
//	根本不许取连接」这类**负控**。仓内没有可用的 PG 测试实例（211 的
//	PG17 是生产库，不能拿来跑门）。
type pgConn interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Ping(ctx context.Context) error
	Release()
}

type pgPool interface {
	Acquire(ctx context.Context) (pgConn, error)
}

// realPGPool 把 *pgxpool.Pool 适配到 pgPool。
type realPGPool struct{ p *pgxpool.Pool }

func (r realPGPool) Acquire(ctx context.Context) (pgConn, error) {
	c, err := r.p.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// ───────────────────────── 常量与环境开关 ─────────────────────────

// pgReleaseScope 是 PG 兜底后端在释放指标上用的 scope 标签。
const pgReleaseScope = "pg"

// pgMaxLeasesEnv 覆盖「本进程最多同时持有几把 PG 会话锁」。
const pgMaxLeasesEnv = "LLM_GATEWAY_DISTLOCK_PG_MAX_LEASES"

// pgMaxLeasesDefault 是默认上限。
//
// ★ 依据：211 实测每副本池上限 16（实例 500 槽 ⇒ cap 32 ⇒ 按 2 副本
//
//	floor 分摊 ⇒ 16）⇒ 锁最多占 4/16 = 25% ⇒ 给请求路径留 12 条。
const pgMaxLeasesDefault = 4

// pgFallbackEnv 是 PG 兜底的**杀开关**（运维不改代码就能退回旧行为）。
const pgFallbackEnv = "LLM_GATEWAY_DISTLOCK_PG_FALLBACK"

// pgMaxLeasesFromEnv 解析租约上限。
//
// ★ 非法值 / 非正整数 ⇒ 记 Warn 并回落默认值（★ 不阻断启动）。
func pgMaxLeasesFromEnv() int {
	raw := strings.TrimSpace(os.Getenv(pgMaxLeasesEnv))
	if raw == "" {
		return pgMaxLeasesDefault
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		slog.Warn("distlock: invalid "+pgMaxLeasesEnv+", keeping default",
			"value", raw, "default", pgMaxLeasesDefault)
		return pgMaxLeasesDefault
	}
	return n
}

// pgFallbackEnabledFromEnv 解析杀开关。
//
// ★ 语义：**未设置 ⇒ true**（兜底默认开）⇒ 只有显式 false/0/no/off 才关。
func pgFallbackEnabledFromEnv() bool {
	raw := strings.TrimSpace(os.Getenv(pgFallbackEnv))
	if raw == "" {
		return true
	}
	switch strings.ToLower(raw) {
	case "false", "0", "no", "off":
		return false
	default:
		slog.Warn("distlock: invalid "+pgFallbackEnv+", keeping default (enabled)",
			"value", raw)
		return true
	}
}

// ───────────────────────── PGManager ─────────────────────────

// PGManager 是 distlock 的 PostgreSQL 兜底后端。
//
// ★ 用**会话级** advisory lock（pg_try_advisory_lock）⇒ 锁跨事务存活 ⇒
//
//	可以真正互斥「跨进程的多个独立事务」。
//
// ★ 孤儿锁的兜底：try 语义（拿不到就当 follower，不等待）+ 调用方必须
//
//	Release() ⇒ 正常路径不留孤儿；崩溃路径由 PG 的连接断开自动释放
//	（★ 这一点比 Redis 的 TTL 更好：PG 在后端连接断开时会释放会话锁）。
type PGManager struct {
	pool      pgPool
	maxLeases int

	mu       sync.Mutex
	held     map[string]*pgLease
	inflight int // 已通过预算检查、正在取连接/取锁的槽位（★ 防并发超预算）
	closed   bool
}

// pgLease 记录一次已持有的会话级锁（用于 Release 时解锁）。
type pgLease struct {
	conn pgConn
	key  int64
}

// NewPGManager 用给定的连接池构造 PG 兜底后端。
//
// ★ pool 为 nil ⇒ Enabled() 为 false ⇒ 调用方按「没有兜底」处理。
func NewPGManager(pool *pgxpool.Pool) *PGManager {
	if pool == nil {
		return newPGManagerFromPool(nil, pgMaxLeasesFromEnv())
	}
	return newPGManagerFromPool(realPGPool{p: pool}, pgMaxLeasesFromEnv())
}

// newPGManagerFromPool 是供门测试注入假池的构造入口。
func newPGManagerFromPool(pool pgPool, maxLeases int) *PGManager {
	if maxLeases <= 0 {
		maxLeases = pgMaxLeasesDefault
	}
	return &PGManager{pool: pool, maxLeases: maxLeases, held: make(map[string]*pgLease)}
}

// Enabled 报告 PG 兜底是否可用。
func (m *PGManager) Enabled() bool { return m != nil && m.pool != nil }

// MaxLeases 返回本 Manager 的租约上限（供门与运维观测）。
func (m *PGManager) MaxLeases() int {
	if m == nil {
		return 0
	}
	return m.maxLeases
}

// PGAdvisoryKey 把逻辑键映射成稳定的 int64 advisory lock key。
//
// ★ 用 FNV-1a（与 bg/partition_manager.go 的 promoteLockKey / analyzeLockKey
//
//	同款）⇒ 多副本/多进程算出的键**逐字节相同**⇒ 互斥才成立。
//
// ★ 键空间：前缀 "llmgw:distlock:pg:" ⇒ 与 Redis 键空间
//
//	（"llmgw:distlock:{ns:key}:lock"）**不冲突**，也不与仓内其它
//	advisory lock 键（promote / analyze / ensure / archive）冲突。
func PGAdvisoryKey(logicalKey string) int64 {
	const prefix = "llmgw:distlock:pg:"
	h := fnv.New64a()
	h.Write([]byte(prefix + logicalKey))
	return int64(h.Sum64())
}

// Acquire 尝试取得跨进程互斥锁。
//
// ★ 语义与 Redis Manager 对齐：
//   - 拿到锁 ⇒ leader（返回带 backend 的 Handle）
//   - 没拿到 ⇒ follower（返回 terminal follower，**不等待**）
//   - 后端不可用 ⇒ ErrNotEnabled
//   - ★ 超出租约预算 ⇒ **同样**返回 terminal follower（安全跳过本轮），
//     且**一条连接都不取**（不与请求路径抢池子）
//
// ★ 与 Redis 的 follower 语义有一处**有意**的差别：Redis 的 follower 会
//
//	**等**到 leader 释放（pub/sub 唤醒）⇒ 而 PG 版**不等**（本轮即释放）⇒
//	⇒ 这是**更保守**的方向：宁可这一轮不跑，也不要两个副本同时跑。
//	⇒ sweep 作业本来就按周期轮询 ⇒ 下一轮自然重试 ⇒ 无正确性代价。
//
// ★★ 因此本后端**只能**用于后台 sweep，**不能**用于请求路径的单飞
//
//	（admin 标题生成那三处会 `Wait()` 后返 409 ⇒ 用户可见回归）。
func (m *PGManager) Acquire(ctx context.Context, opts AcquireOpts) (*Handle, error) {
	scope := normalizeLockScope(opts.Scope)
	result := "error"
	defer func() { distlockAcquireTotal.WithLabelValues(scope, result).Inc() }()

	if !m.Enabled() {
		result = "disabled"
		return nil, ErrNotEnabled
	}
	if opts.Key == "" {
		result = "invalid"
		return nil, ErrInvalidKey
	}
	if !validMode(opts.Mode) {
		result = "invalid"
		return nil, ErrUnsupportedMode
	}

	// ★ 预算闸门：先在锁内占槽，**再**取连接 ⇒ 并发也不会超预算。
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		result = "disabled"
		return nil, ErrNotEnabled
	}
	if m.held == nil {
		m.held = make(map[string]*pgLease)
	}
	if _, dup := m.held[opts.Key]; dup {
		// ★ 本进程已持有该键 ⇒ 另一条连接取不到同一把会话锁 ⇒ 直接 follower。
		m.mu.Unlock()
		result = "follower"
		return newTerminalFollower(opts.Key, scope, ErrLeaseLost), nil
	}
	if len(m.held)+m.inflight >= m.maxLeases {
		m.mu.Unlock()
		slog.Warn("distlock: pg lease budget exhausted, skipping this cycle",
			"key", opts.Key, "scope", opts.Scope, "max_leases", m.maxLeases)
		result = "budget"
		return newTerminalFollower(opts.Key, scope, ErrLeaseLost), nil
	}
	m.inflight++
	m.mu.Unlock()

	releaseSlot := func() {
		m.mu.Lock()
		if m.inflight > 0 {
			m.inflight--
		}
		m.mu.Unlock()
	}

	lockKey := PGAdvisoryKey(opts.Key)

	// ★ 会话级锁必须**固定在一条连接**上 ⇒ 从池里取一条**独占**连接，
	//   并在整个租约期间持有它 ⇒ 锁与连接同生共死。
	conn, err := m.pool.Acquire(ctx)
	if err != nil {
		releaseSlot()
		result = "error"
		return nil, fmt.Errorf("distlock: pg acquire conn: %w", err)
	}

	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, lockKey).Scan(&got); err != nil {
		conn.Release()
		releaseSlot()
		result = "error"
		return nil, fmt.Errorf("distlock: pg_try_advisory_lock %q: %w", opts.Key, err)
	}
	if !got {
		// ★ 没拿到 ⇒ 当 follower，且**立即**结束（不等待）。
		conn.Release()
		releaseSlot()
		result = "follower"
		return newTerminalFollower(opts.Key, scope, ErrLeaseLost), nil
	}

	lease := &pgLease{conn: conn, key: lockKey}
	m.mu.Lock()
	m.inflight--
	if m.closed {
		m.mu.Unlock()
		// ★ 已在关闭中 ⇒ 立刻解锁并放弃。
		var unlocked bool
		_ = conn.QueryRow(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, lockKey).Scan(&unlocked)
		conn.Release()
		result = "error"
		return nil, ErrNotEnabled
	}
	if m.held == nil {
		m.held = make(map[string]*pgLease)
	}
	m.held[opts.Key] = lease
	m.mu.Unlock()

	backend := &pgBackend{mgr: m, key: opts.Key, lease: lease}
	result = "leader"
	return newLeaderHandle(opts.Key, normalizeTTL(opts.TTL), scope, backend), nil
}

// pgBackend 是 PG 会话级锁的后端实现。
type pgBackend struct {
	mgr   *PGManager
	key   string
	lease *pgLease
}

// leaderRelease 解锁并归还连接。
func (b *pgBackend) leaderRelease(ctx context.Context) error {
	if b == nil || b.mgr == nil || b.lease == nil {
		return nil
	}
	b.mgr.mu.Lock()
	cur, ok := b.mgr.held[b.key]
	if ok && cur == b.lease {
		delete(b.mgr.held, b.key)
	}
	b.mgr.mu.Unlock()
	if !ok {
		// ★ 已不在持有表里（重复 Release）⇒ 幂等返回。
		return nil
	}

	// ★ 解锁要用**不带 ctx 取消**的上下文 ⇒ 调用方的 ctx 可能已取消
	//   （那会把锁留在 PG 里 ⇒ 孤儿锁）。
	ctxUse, cancel := context.WithTimeout(context.WithoutCancel(ctx), handshakeTimeout)
	defer cancel()
	var unlocked bool
	err := b.lease.conn.QueryRow(ctxUse, `SELECT pg_advisory_unlock($1)`, b.lease.key).Scan(&unlocked)
	if err != nil {
		distlockReleaseTotal.WithLabelValues(pgReleaseScope, "error").Inc()
		slog.Warn("distlock: pg leader release failed", "key", b.key, "error", err)
		// ★ 解锁失败时**必须**把连接丢弃（否则这条连接上还挂着锁 ⇒
		//   归还池里会被别的使用者继承 ⇒ 锁泄漏）。
		//   pgxpool 的 Conn.Release() 会把坏连接标记为销毁；这里再显式置空
		//   防止二次使用。
		b.lease.conn.Release()
		b.lease.conn = nil
		return err
	}
	distlockReleaseTotal.WithLabelValues(pgReleaseScope, "success").Inc()
	b.lease.conn.Release()
	b.lease.conn = nil
	return nil
}

// check 报告租约是否仍然持有。
//
// ★ PG 会话级锁不会自己过期 ⇒ 它随**连接**生死 ⇒ 所以「租约还在吗」
//
//	等价于「那条连接还活着吗」⇒ 用 Ping 做存活检查（★ 比读一个字段更实在：
//	它真发一次往返，能发现「连接已被服务端掐断但本地不知」的情况）。
func (b *pgBackend) check(ctx context.Context) error {
	if b == nil || b.lease == nil || b.lease.conn == nil {
		return ErrLeaseLost
	}
	pingCtx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	if err := b.lease.conn.Ping(pingCtx); err != nil {
		return ErrLeaseLost
	}
	return nil
}

// Close 释放本 Manager 持有的全部锁并关闭。
func (m *PGManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	leases := m.held
	m.held = nil
	m.mu.Unlock()

	for _, lease := range leases {
		if lease == nil || lease.conn == nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), handshakeTimeout)
		var unlocked bool
		_ = lease.conn.QueryRow(ctx, `SELECT pg_advisory_unlock($1)`, lease.key).Scan(&unlocked)
		cancel()
		lease.conn.Release()
	}
}

// HeldCount 返回本 Manager 当前持有的锁数量（供运维观测孤儿锁）。
func (m *PGManager) HeldCount() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.held)
}

// ───────────────────────── FallbackManager ─────────────────────────

// FallbackManager 是「Redis 优先、PG 兜底」的组合后端。
//
// ★ 形态与仓内既有的 materialized_view_refresher 同款（文件头注释：
//
//	"Redis token bucket + Postgres advisory lock fallback"）⇒ 不引入新语义。
//
// ★ 选择规则：
//
//	Redis Manager **可用** ⇒ 用它（★ 它有 TTL、续租、follower 等待 ⇒ 语义更完整）
//	Redis Manager **不可用**（未配置 Redis，或 Acquire 失败）⇒ 用 PG 兜底
//	两者都不可用 ⇒ 返回 nil（调用方按「无互斥」处理，★ 既有行为）
//
// ★ 为什么在 Redis **Acquire 失败**时也回落 PG：
//
//	Redis Acquire 失败通常意味着 Redis 正在抖 ⇒ 这正是最需要互斥的时刻
//	⇒ 回落 PG 比「双实例无互斥跑」安全得多。
type FallbackManager struct {
	redis *RedisManager
	pg    *PGManager
}

// NewFallbackManager 构造「Redis 优先、PG 兜底」的组合后端。
//
// ★ pgPool 为 nil ⇒ 没有 PG 兜底 ⇒ Redis 不可用时返回 ErrNotEnabled。
// ★ 杀开关 LLM_GATEWAY_DISTLOCK_PG_FALLBACK=false ⇒ **不建** PG 后端
//
//	（⇒ 行为与本轮改造前完全一致）。
func NewFallbackManager(rdb *redis.Client, pgPool *pgxpool.Pool) *FallbackManager {
	m := &FallbackManager{}
	if rdb != nil {
		m.redis = NewRedisManager(rdb)
	}
	if pgPool != nil && pgFallbackEnabledFromEnv() {
		m.pg = NewPGManager(pgPool)
	}
	return m
}

// Enabled 报告组合后端是否至少有一个可用后端。
func (m *FallbackManager) Enabled() bool {
	if m == nil {
		return false
	}
	return (m.redis != nil && m.redis.Enabled()) || (m.pg != nil && m.pg.Enabled())
}

// HasPGFallback 报告是否装配了 PG 兜底（供门与运维观测）。
func (m *FallbackManager) HasPGFallback() bool {
	return m != nil && m.pg != nil && m.pg.Enabled()
}

// Acquire 依次尝试 Redis 与 PG 兜底。
//
// ★ 顺序与理由：Redis 优先（语义更完整：TTL + 续租 + follower 等待）；
//
//	Redis 不可用或 Acquire 失败 ⇒ 用 PG（★ 会话级 advisory lock）。
//
// ★ 两个后端都失败 ⇒ **fail-closed**：返回 terminal follower（本轮安全跳过），
//
//	**不再**返回错误 —— 因为 acquireSweepDistLock 收到非 ErrNotEnabled 的
//	错误会记 Warn 后返回 nil ⇒ **放行双跑**（正是 P1-4 要堵的缺口）。
//	「未配置」那一档（!m.Enabled()）仍返回 ErrNotEnabled ⇒ 放行，零回归。
func (m *FallbackManager) Acquire(ctx context.Context, opts AcquireOpts) (*Handle, error) {
	if m == nil {
		return nil, ErrNotEnabled
	}
	var lastErr error = ErrNotEnabled
	if m.redis != nil && m.redis.Enabled() {
		h, err := m.redis.Acquire(ctx, opts)
		if err == nil {
			return h, nil
		}
		lastErr = err
		if !errors.Is(err, ErrNotEnabled) {
			slog.Warn("distlock: redis acquire failed, falling back to postgres advisory lock",
				"key", opts.Key, "scope", opts.Scope, "error", err)
		}
	}
	if m.pg != nil && m.pg.Enabled() {
		h, err := m.pg.Acquire(ctx, opts)
		if err == nil {
			return h, nil
		}
		if !errors.Is(err, ErrNotEnabled) {
			lastErr = err
		}
	}

	// ★★ 两后端都失败时的口径（★ 2026-12-17 补 P1-4 遗留缺口）：
	//
	//	此前返回 (nil, err) ⇒ bg/auto_route_distlock.go:69-75 记 Warn 后返回
	//	nil ⇒ **放行双跑** —— 正是本项要堵的缺口（Redis 与 PG 同时不可用时，
	//	两个副本各带独立 watermark 互相覆盖桶）。
	//	⇒ 改成返回 **terminal follower**（本轮安全跳过），与 P0-1 限流降级
	//	**同一口径**：**已配置但不可用 ⇒ fail-closed；未配置 ⇒ 行为不变**。
	//
	//	★ 「未配置」那一档由 acquireSweepDistLock 的 `!mgr.Enabled()` 早退保留
	//	（返回 nil ⇒ 放行）⇒ 本分支只在**已配置但都不可用**时生效，
	//	既有单实例/无 Redis 部署形态**零回归**。
	//
	//	★ 为什么这个改法不碰 bg 包：8 个 sweep 消费侧本来就都是
	//	`if h != nil { if !h.IsLeader() { 跳过本轮 } }`，且**没有任何一处**调
	//	`Wait()`（admin 标题锁那三处会调，但它被排除在 FallbackManager 之外）
	//	⇒ 返回 terminal follower 与「follower 跳过」走的是同一条既有分支。
	if !m.Enabled() {
		return nil, ErrNotEnabled
	}
	slog.Warn("distlock: all backends unavailable, skipping this cycle (fail-closed)",
		"key", opts.Key, "scope", opts.Scope, "error", lastErr)
	distlockAcquireTotal.WithLabelValues(normalizeLockScope(opts.Scope), "unavailable").Inc()
	return newTerminalFollower(opts.Key, normalizeLockScope(opts.Scope), ErrLeaseLost), nil
}

// Close 关闭 PG 兜底后端持有的锁。
func (m *FallbackManager) Close() {
	if m == nil || m.pg == nil {
		return
	}
	m.pg.Close()
}

// HeldPGLeases 返回 PG 兜底当前持有的锁数量（供运维观测）。
func (m *FallbackManager) HeldPGLeases() int {
	if m == nil || m.pg == nil {
		return 0
	}
	return m.pg.HeldCount()
}
