package litecatalog

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// ★ 2026-12-05（12h 修订审计轮 · P1-1）：缓存条目数必须有上限。
//
// 旧形态：缓存**只有写入点、没有淘汰、没有容量上限** ⇒ 条目数随【互不相同
// 的模型名】单调增长：
//   - 探活脚本 / 扫描器 / 多租户各自的别名 都会各留一条；
//   - **未收录的模型也算一次成功查询**（known=false）⇒ 照样留条目。
//
// ⇒ 长跑的 lite 单机最终 OOM。
//
// 本门钉：写入 N 个不同 key 之后，缓存条目数不得超过上限（先清过期、再淘汰最旧）。
func TestCacheIsBounded(t *testing.T) {
	res, _ := newTestResolver(t)
	// 上限调到小值 ⇒ 可在测试里跑出边界（生产默认值是 1024）。
	const limit = 8
	res.cacheMax = limit
	res.cacheTTL = time.Hour // 不让 TTL 干扰（淘汰路径单独测）

	ctx := context.Background()
	// 写入 limit+20 个不同 key（这些模型名不在目录里 ⇒ known=false ⇒ 也留条目）。
	const extra = 20
	for i := 0; i < limit+extra; i++ {
		if _, ok := res.lookup(ctx, fmt.Sprintf("model-%d", i)); !ok {
			t.Fatalf("lookup(%d) failed", i)
		}
	}
	res.mu.RLock()
	got := len(res.cache)
	res.mu.RUnlock()
	if got > limit {
		t.Fatalf("cache entries = %d, want <= %d (cache must be bounded)", got, limit)
	}
	if got == 0 {
		t.Fatal("cache entries = 0, want > 0 (the lookup must still cache)")
	}
}

// TestCacheEvictsExpiredFirst 钉淘汰顺序：先清已过期的、且过期的优先被清掉。
func TestCacheEvictsExpiredFirst(t *testing.T) {
	res, _ := newTestResolver(t)
	res.cacheMax = 4
	res.cacheTTL = time.Hour

	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, ok := res.lookup(ctx, fmt.Sprintf("m-%d", i)); !ok {
			t.Fatalf("lookup(%d) failed", i)
		}
	}
	// 把第一条人为做旧（过期）。
	res.mu.Lock()
	ent := res.cache["m-0"]
	ent.loaded = time.Now().Add(-2 * time.Hour)
	res.cache["m-0"] = ent
	res.mu.Unlock()

	// 再写 4 条 ⇒ 触发淘汰 ⇒ 过期的那条应当先被清掉。
	for i := 3; i < 7; i++ {
		if _, ok := res.lookup(ctx, fmt.Sprintf("m-%d", i)); !ok {
			t.Fatalf("lookup(%d) failed", i)
		}
	}
	res.mu.RLock()
	_, expiredStillThere := res.cache["m-0"]
	total := len(res.cache)
	res.mu.RUnlock()
	if expiredStillThere {
		t.Error("the expired entry must be evicted before live ones")
	}
	if total > 4 {
		t.Errorf("cache entries = %d, want <= 4", total)
	}
}
