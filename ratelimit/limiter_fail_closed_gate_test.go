package ratelimit

// limiter_fail_closed_gate_test.go ——限流降级语义的定点门（2026-12-16 P0-1）。
//
// ★ 这道门钉死的是**两态降级**的语义：
//
//	① 【Redis 未配置】⇒ 进程内限流器就是既定的部署形态（单机开发／
//	  无 Redis 的轻量部署）⇒ 行为**不变**，仍用进程内计数。
//	② 【Redis 已配置但不可用】⇒ **fail-closed（拒绝）**，**不再**退回进程内。
//
// ★ 为什么 ② 必须 fail-closed（这是本轮改造的核心）：
//   进程内计数在 **N 副本**下把一把 Key 的全局配额放大 **N 倍**
//   ⇒ 成本保护被稀释成 1/N。
//   ★ 这与 2026-11-23 修过的同一类事故同源：那次是「限流器静默退化成
//   in-process」，这次是「Redis 抖动时的降级路径」。
//   ★ fail-open 的代价**不可逆**（放行的请求已花掉上游成本），
//   而 fail-closed 的代价**可逆**（Redis 恢复即自动放行）⇒ 取后者。
//
// ★ 门为什么必须有**正控与负控**两侧：
//   只测「Redis 挂 ⇒ 拒绝」是不够的 —— 一道「恒拒」的门也能通过那条断言。
//   ⇒ 必须同时钉住「Redis 没配 ⇒ 仍能按进程内配额放行/拒绝」
//   ⇒ 否则把整个限流器改成「永远拒绝」也能骗过这道门。
//
// ★ 读面（RPMStatus）也要钉：
//   Redis 不可用时**不能**谎报「还有配额」⇒ 报 used=limit / remaining=0。

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// newBrokenRedisLimiter 返回一个**指向不可达 Redis** 的限流器。
//
// ★ 用 127.0.0.1:1（不可路由端口）而不是伪造 client ⇒走的是真实的
//
//	连接失败路径（与生产 Redis 挂掉时的错误面一致）。
func newBrokenRedisLimiter(t *testing.T) *RedisLimiter {
	t.Helper()
	client := redis.NewClient(&redis.Options{
		Addr:        "127.0.0.1:1",
		MaxRetries:  0,
		DialTimeout: 50 * time.Millisecond,
		ReadTimeout: 50 * time.Millisecond,
	})
	t.Cleanup(func() { _ = client.Close() })
	return NewRedisLimiter(client)
}

// ── 门 1（负控）：Redis 已配置但不可用 ⇒ RPM闸 fail-closed（拒绝）──────
//
// ★ 这条断言**单独**看不住「恒拒」的实现 ⇒ 门 3 是它的对照。
func TestRedisLimiter_FailsClosedWhenRedisUnavailable(t *testing.T) {
	l := newBrokenRedisLimiter(t)

	// 第一次调用会触发连接失败 ⇒ markUnhealthy ⇒ 熔断打开。
	if l.CheckRPM(7001, 100) {
		t.Fatal("★ Redis 不可用时 RPM 闸必须 fail-closed（拒绝），★ 却放行了")
	}
	// 熔断已打开 ⇒ 后续调用走 isRedisAvailable()==false 分支 ⇒同样拒绝。
	for i := 0; i < 5; i++ {
		if l.CheckRPM(7001, 100) {
			t.Fatalf("★ Redis 不可用时第 %d 次调用仍被放行（★ 熔断后不得退回进程内计数）", i+2)
		}
	}
}

// ── 门 2（负控）：TPM 闸同样 fail-closed ────────────────────────────────
func TestRedisLimiter_TPMFailsClosedWhenRedisUnavailable(t *testing.T) {
	l := newBrokenRedisLimiter(t)

	if l.CheckTPM(7002, 100, 1000) {
		t.Fatal("★ Redis 不可用时 TPM 闸必须 fail-closed（拒绝），★ 却放行了")
	}
	for i := 0; i < 5; i++ {
		if l.CheckTPM(7002, 100, 1000) {
			t.Fatalf("★ Redis 不可用时第 %d 次 TPM 调用仍被放行", i+2)
		}
	}
}

// ── 门 3（正控）：Redis 未配置 ⇒ 仍是进程内限流 ⇒ 配额**照常生效** ─────
//
// ★ 这条是门 1/2 的对照：它证明「拒绝」不是因为「限流器坏了」或
//
//	「实现恒拒」，而是**因为 Redis 不可用**。
//
// ★ 没有这条断言，一道「永远拒绝」的限流器能通过门 1/2。
func TestRedisLimiter_NoRedisConfiguredKeepsInProcessLimiting(t *testing.T) {
	l := NewRedisLimiter(nil)

	// 无 Redis ⇒ 不是降级态（否则运维会把它报成故障）。
	if l.Degraded() {
		t.Fatal("★ Redis 未配置是既定的部署形态，★ 不是降级态（Degraded 应为 false）")
	}

	const limit = 3
	allowed := 0
	for i := 0; i < limit*3; i++ {
		if l.CheckRPM(7003, limit) {
			allowed++
		}
	}
	if allowed != limit {
		t.Fatalf("★ 无 Redis 时进程内限流必须照常生效：放行 %d 次，★ 期望恰好 %d 次", allowed, limit)
	}
}

// ── 门 4（正控）：无 Redis 时 TPM 也照常按配额拒绝 ────────────────────
func TestRedisLimiter_NoRedisConfiguredKeepsInProcessTPM(t *testing.T) {
	l := NewRedisLimiter(nil)

	const limit = 1000
	const tokens = 100
	allowed := 0
	for i := 0; i < limit/tokens*2; i++ {
		if l.CheckTPM(7004, tokens, limit) {
			allowed++
		}
	}
	if allowed != limit/tokens {
		t.Fatalf("★ 无 Redis 时进程内 TPM 必须照常生效：放行 %d 次，★ 期望 %d 次", allowed, limit/tokens)
	}
}

// ── 门 5：降级态可被上层读到（★ 归因链的前半段）─────────────────────
//
// ★ fail-closed 把「Redis 挂了」与「Key 超额」变成同一个拒绝动作 ⇒
// 上层必须能问出「这次拒绝是不是降级导致的」⇒ 否则会去调一把根本没被限
//
//	的 Key 的限额（与 2026-12-16「限流成因误归因修正」同类）。
func TestRedisLimiter_DegradedStateIsObservable(t *testing.T) {
	l := newBrokenRedisLimiter(t)

	if l.Degraded() {
		t.Fatal("★ 尚未发生任何调用时不应处于降级态")
	}
	l.CheckRPM(7005, 100)
	if !l.Degraded() {
		t.Fatal("★ Redis 不可用后必须进入降级态（★ Degraded 应为 true）⇒ 否则上层无法归因")
	}
	if l.DegradedSince().IsZero() {
		t.Fatal("★ 降级态必须带进入时刻（★ DegradedSince 不得为零值）")
	}

	// 能力接口断言：上层通过接口读，不依赖具体类型。
	var d DegradationState = l
	if !d.Degraded() {
		t.Fatal("★ 通过 DegradationState 接口读到的降级态与具体类型不一致")
	}
}

// ── 门 6：读面不得谎报「还有配额」────────────────────────────────────
//
// ★ RPMStatus 的读数会进响应头（X-RateLimit-Remaining）与前端展示 ⇒
//
//	Redis 挂掉时若报「看起来还有配额」就是谎报 ⇒ 客户端会以为配额充足
//	而继续打 ⇒ 与 fail-closed 的口径自相矛盾。
func TestRedisLimiter_RPMStatusDoesNotClaimQuotaWhenRedisDown(t *testing.T) {
	l := newBrokenRedisLimiter(t)
	l.CheckRPM(7006, 42) // 触发降级

	used, remaining := l.RPMStatus(7006, 42)
	if remaining != 0 {
		t.Fatalf("★ Redis 不可用时 RPMStatus 不得报「还有配额」：remaining=%d，★ 期望 0", remaining)
	}
	if used != 42 {
		t.Fatalf("★ Redis 不可用时 RPMStatus 的 used 应报满（=limit）：used=%d，★ 期望 42", used)
	}
}

// ── 门 7：Redis 恢复后自动放行（★ fail-closed 的代价必须是**可逆**的）──
//
// ★ 这是 fail-closed 相对 fail-open 的**唯一理由**：拒绝是安全的，
//
//	但若永远拒绝就等于网关不可用 ⇒ 必须证明熔断能自愈。
func TestRedisLimiter_RecoversAfterRedisComesBack(t *testing.T) {
	srv := miniredis.RunT(t)
	addr := srv.Addr()
	client := redis.NewClient(&redis.Options{Addr: addr, MaxRetries: 0})
	t.Cleanup(func() { _ = client.Close() })
	l := NewRedisLimiter(client)

	// 先用可用的 Redis 正常工作。
	if !l.CheckRPM(7007, 100) {
		t.Fatal("★ Redis 可用时第一笔应当放行")
	}
	if l.Degraded() {
		t.Fatal("★ Redis 可用时不应处于降级态")
	}

	// ★ 制造故障：关掉 Redis ⇒ 限流器应当 fail-closed。
	srv.Close()
	if l.CheckRPM(7007, 100) {
		t.Fatal("★ Redis 挂掉后 RPM 闸必须 fail-closed")
	}
	if !l.Degraded() {
		t.Fatal("★ Redis 挂掉后必须进入降级态")
	}
	if l.DegradedSince().IsZero() {
		t.Fatal("★ 降级态必须带进入时刻")
	}

	// ★ 制造恢复：在同一地址上重启 Redis ⇒ 限流器应当自动放行。
	restarted := miniredis.NewMiniRedis()
	if err := restarted.StartAddr(addr); err != nil {
		t.Fatalf("restart miniredis on %s: %v", addr, err)
	}
	t.Cleanup(restarted.Close)

	// 恢复探针每 5s 轮询一次 ⇒ 这里最多等 8s。
	deadline := time.Now().Add(8 * time.Second)
	restored := false
	for time.Now().Before(deadline) {
		if !l.Degraded() {
			restored = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !restored {
		t.Fatal("★ Redis 恢复后限流器必须自动退出降级态（★ fail-closed 若不可自愈 ⇒ 等于网关长期不可用）")
	}
	if !l.DegradedSince().IsZero() {
		t.Fatal("★ 恢复后 DegradedSince 必须清零（★ 否则降级时长会持续增长 ⇒ 误导）")
	}
	if !l.CheckRPM(7007, 100) {
		t.Fatal("★ Redis 恢复后请求必须重新放行")
	}
}

// ── 门 8：共享 Redis 下配额**跨实例共享**（★ 多副本形态的正向证据）──
//
// ★ 这是「为什么不能退回进程内」的行为证据：两个限流器指向**同一个** Redis
//
//	⇒ 一把 Key 的配额在两个实例间**共享**（不是各算一份）。
//
// ⇒ N 副本 ⇒配额仍是 1 份 ⇒ 成本保护不被稀释。
func TestRedisLimiter_QuotaIsSharedAcrossInstances(t *testing.T) {
	srv := miniredis.RunT(t)
	newLimiter := func() *RedisLimiter {
		client := redis.NewClient(&redis.Options{Addr: srv.Addr()})
		t.Cleanup(func() { _ = client.Close() })
		return NewRedisLimiter(client)
	}
	a := newLimiter()
	b := newLimiter()

	const limit = 3
	allowed := 0
	for i := 0; i < limit; i++ {
		if a.CheckRPM(7008, limit) {
			allowed++
		}
	}
	if allowed != limit {
		t.Fatalf("★ 实例 A 应放行 %d 次，★ 实际 %d 次", limit, allowed)
	}
	// ★关键断言：实例 B看到的是**同一份**计数 ⇒ 配额已用尽 ⇒ 必须拒绝。
	if b.CheckRPM(7008, limit) {
		t.Fatal("★ 两个实例指向同一 Redis 时配额必须共享（★ 实例 B 不应再放行）⇒ 否则全局配额会被放大到副本数倍")
	}
}
