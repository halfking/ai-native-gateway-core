package maas

// ★ 2026-12-24 12h 修订审计 FIX-4 / FIX-5 / FIX-6 的回归测试（周期额度面）。
//
// ★ 被钉住的不变量 ★：
//
//	① 缓存 key 必须含 period 维度 ⇒ 周一（daily 与 weekly 窗口起点相同）
//	   两个周期**不得**共用同一条缓存（FIX-4）；
//	② 「迁移未应用」只认 SQLSTATE 42P01（关系不存在）⇒ 列不存在（42703）、
//	   数据库不存在等真故障**不得**被当成迁移未应用（FIX-5）；
//	③ 缓存有界：过期条目会被清扫（FIX-6）。

import (
	"errors"
	"testing"
	"time"
)

// TestPeriodQuotaCacheKeyIncludesPeriod：周一当天 daily 与 weekly 窗口起点相同，
// 但缓存 key 必须不同 ⇒ 两个周期的已用量互不串用。
func TestPeriodQuotaCacheKeyIncludesPeriod(t *testing.T) {
	// 2026-06-01 是周一（UTC）。
	monday := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	dailyStart, _, ok := PeriodWindow("daily", monday)
	if !ok {
		t.Fatal("daily window must resolve")
	}
	weeklyStart, _, ok := PeriodWindow("weekly", monday)
	if !ok {
		t.Fatal("weekly window must resolve")
	}
	if dailyStart.Unix() != weeklyStart.Unix() {
		t.Fatalf("测试前提不成立：daily 与 weekly 起点应相同（%d vs %d）", dailyStart.Unix(), weeklyStart.Unix())
	}
	dailyKey := periodQuotaCacheKey("tenant", "acme", "daily", dailyStart)
	weeklyKey := periodQuotaCacheKey("tenant", "acme", "weekly", weeklyStart)
	if dailyKey == weeklyKey {
		t.Fatalf("缓存 key 缺 period 维度 ⇒ 两个周期会共用同一条缓存：%q", dailyKey)
	}
	// 同一主体、同一周期、同一窗口起点 ⇒ 必须命中同一条（缓存才有意义）。
	if periodQuotaCacheKey("tenant", "acme", "daily", dailyStart) != dailyKey {
		t.Fatal("同主体同周期同窗口必须产生同一条缓存 key")
	}
	// 不同主体 ⇒ 不同 key。
	if periodQuotaCacheKey("tenant", "other", "daily", dailyStart) == dailyKey {
		t.Fatal("不同主体必须产生不同缓存 key")
	}
}

// TestIsUndefinedTableErrNarrowed：判定只认「关系不存在」。
func TestIsUndefinedTableErrNarrowed(t *testing.T) {
	if isUndefinedTableErr(nil) {
		t.Fatal("nil error must be false")
	}
	if !isUndefinedTableErr(errors.New(`ERROR: relation "period_quota_policies" does not exist (SQLSTATE 42P01)`)) {
		t.Fatal("42P01 must be detected")
	}
	// ★ 真故障不得被当成「迁移未应用」⇒ 否则周期额度静默失效且无告警。
	if isUndefinedTableErr(errors.New(`ERROR: column "credits_charged" does not exist (SQLSTATE 42703)`)) {
		t.Fatal("42703（列不存在）是真故障，不得判为迁移未应用")
	}
	if isUndefinedTableErr(errors.New(`ERROR: database "gw" does not exist (SQLSTATE 3D000)`)) {
		t.Fatal("数据库不存在是真故障，不得判为迁移未应用")
	}
	if isUndefinedTableErr(errors.New("connection refused")) {
		t.Fatal("unrelated error must not be treated as missing table")
	}
}

// TestPeriodQuotaCacheStoreSweepsExpired：过期条目会被清扫（缓存有界）。
func TestPeriodQuotaCacheStoreSweepsExpired(t *testing.T) {
	var c periodQuotaCacheStore
	c.store("live", 42, time.Minute)
	c.store("dead", 7, -time.Minute) // 已过期（负 TTL ⇒ 立即过期）

	if used, ok := c.load("live"); !ok || used != 42 {
		t.Fatalf("live entry must be cached, got used=%d ok=%v", used, ok)
	}
	if _, ok := c.load("dead"); ok {
		t.Fatal("expired entry must not be served")
	}

	// 塞满到阈值以上 ⇒ 触发清扫 ⇒ 过期条目被删除、存活条目保留。
	for i := 0; i < periodQuotaCacheSweepThreshold; i++ {
		c.store("filler-"+time.Duration(i).String(), int64(i), time.Minute)
	}
	c.mu.Lock()
	_, stillThere := c.entries["dead"]
	_, liveThere := c.entries["live"]
	c.mu.Unlock()
	if stillThere {
		t.Fatal("sweep must delete expired entries")
	}
	if !liveThere {
		t.Fatal("sweep must keep unexpired entries")
	}
}
