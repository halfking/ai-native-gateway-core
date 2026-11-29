package session

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// TestEnsureV2WithID_CreatesAndIsIdempotent: first call registers the
// honored id, repeat calls return the existing record untouched.
func TestEnsureV2WithID_CreatesAndIsIdempotent(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()

	sess, created, err := mgr.EnsureV2WithID(ctx, "gw_fixed_1", 42, "tenant-a", "seed-1", "task-1")
	if err != nil {
		t.Fatalf("first ensure: %v", err)
	}
	if !created {
		t.Fatal("first ensure must create")
	}
	if sess.SessionID != "gw_fixed_1" || sess.APIKeyID != 42 || sess.TenantID != "tenant-a" || sess.TaskID != "task-1" {
		t.Fatalf("unexpected session payload: %+v", sess)
	}
	if sess.ExpiresAt.Before(time.Now()) {
		t.Fatal("expires_at must be armed with the manager TTL")
	}

	got, created, err := mgr.EnsureV2WithID(ctx, "gw_fixed_1", 42, "tenant-a", "seed-1", "task-1")
	if err != nil {
		t.Fatalf("second ensure: %v", err)
	}
	if created {
		t.Fatal("second ensure must be idempotent (created=false)")
	}
	if got.SessionID != "gw_fixed_1" || got.APIKeyID != 42 {
		t.Fatalf("idempotent ensure returned wrong record: %+v", got)
	}
}

// TestEnsureV2WithID_FirstWriterWins: the session:<id> hash lives in a
// global namespace, so when two api keys concurrently first-use the same
// legacy id the FIRST registration must own it and the loser must observe
// the owner's record — not silently overwrite it (the overwrite turned the
// first key's follow-ups into permanent 403s).
func TestEnsureV2WithID_FirstWriterWins(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()

	if _, created, err := mgr.EnsureV2WithID(ctx, "gw_contested", 1, "tenant-a", "", ""); err != nil || !created {
		t.Fatalf("first writer must create: created=%v err=%v", created, err)
	}

	got, created, err := mgr.EnsureV2WithID(ctx, "gw_contested", 2, "tenant-b", "", "")
	if err != nil {
		t.Fatalf("second writer: %v", err)
	}
	if created {
		t.Fatal("second writer must not create over an existing id")
	}
	if got.APIKeyID != 1 {
		t.Fatalf("second writer saw APIKeyID=%d, want 1 (owner must be preserved)", got.APIKeyID)
	}
}

// TestEnsureV2WithID_Guards: nil redis client / empty id / bad api key must
// error out instead of panicking in the caller's goroutine.
func TestEnsureV2WithID_Guards(t *testing.T) {
	mgr, _ := newTestManager(t)
	ctx := context.Background()

	if _, _, err := mgr.EnsureV2WithID(ctx, "", 42, "t", "", ""); err == nil {
		t.Fatal("empty session id must be rejected")
	}
	if _, _, err := mgr.EnsureV2WithID(ctx, "gw_x", 0, "t", "", ""); err == nil {
		t.Fatal("apiKeyID<=0 must be rejected")
	}
	var nilMgr *Manager
	if _, _, err := nilMgr.EnsureV2WithID(ctx, "gw_x", 42, "t", "", ""); err == nil {
		t.Fatal("nil manager must be rejected")
	}
}

// ── 2026-11-29：逻辑过期但键还在的记录必须可被重新登记 ─────────────────────────
//
// 211 实证：Touch 每次请求都把 session:<id> 的键 TTL 续到「现在＋TTL」，而
// expires_at 只在创建时写一次。一个对话在「首次请求＋TTL」之后、「最后一次请求＋
// TTL」之前被回溯时，Get 报 ErrSessionExpired 而键仍存在：调用方（r1029）按「不
// 存在」处理并请求登记，旧的 EnsureV2WithID 却因为「键存在」拒绝、重读又拿到过
// 期 ⇒ 报错 ⇒ 每次请求 503 "session store unavailable"，直到键 TTL 到期。
// 一个 ZCode 对话隔三天回溯，连续 10 次失败。

// expireButKeepKey 把一条已存在的会话记录变成生产上的卡死形态：
// expires_at 已过、键 TTL 仍在（Touch 续期后的样子）。
func expireButKeepKey(mr interface {
	HSet(string, ...string)
	SetTTL(string, time.Duration)
}, id string) {
	mr.HSet("session:"+id, "expires_at", time.Now().Add(-time.Hour).Format(time.RFC3339))
	mr.SetTTL("session:"+id, time.Hour)
}

func TestEnsureV2WithID_ReclaimsLogicallyExpiredRecord(t *testing.T) {
	mgr, mr := newTestManager(t)
	ctx := context.Background()

	// 旧对话：key 7 创建，带几项只有「活过的会话」才有的字段。
	if _, created, err := mgr.EnsureV2WithID(ctx, "gw_stale", 7, "tenant-old", "seed-old", "task-old"); err != nil || !created {
		t.Fatalf("seed record: created=%v err=%v", created, err)
	}
	mr.HSet("session:gw_stale", "status", "stopped", "stopped_at", "2026-01-01T00:00:00Z",
		"title", "old title", "current_credential_id", "99")
	expireButKeepKey(mr, "gw_stale")
	// 前置条件：这正是线上的形态。
	if _, err := mgr.Get(ctx, "gw_stale"); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("precondition: Get err = %v, want ErrSessionExpired", err)
	}

	sess, created, err := mgr.EnsureV2WithID(ctx, "gw_stale", 42, "tenant-a", "seed-1", "task-1")
	if err != nil {
		t.Fatalf("ensure over a logically expired record must succeed (got %v) — this error is the 503 brick", err)
	}
	if !created {
		t.Fatal("an expired record must be re-registered (created=true), not adopted")
	}
	if sess.SessionID != "gw_stale" || sess.APIKeyID != 42 || sess.TenantID != "tenant-a" || sess.TaskID != "task-1" {
		t.Fatalf("re-registered record: %+v", sess)
	}
	if !sess.ExpiresAt.After(time.Now()) {
		t.Fatalf("re-registered record must carry a fresh expires_at, got %v", sess.ExpiresAt)
	}
	if ttl := mr.TTL("session:gw_stale"); ttl <= 0 || ttl > time.Hour {
		t.Fatalf("re-registered record key TTL = %v, want re-armed to the manager TTL", ttl)
	}
	// 死记录的字段不得残留进新记录。
	for _, k := range []string{"status", "stopped_at", "title", "current_credential_id"} {
		if v := mr.HGet("session:gw_stale", k); v != "" {
			t.Fatalf("field %q=%q of the expired record leaked into the re-registered one", k, v)
		}
	}

	// 之后的请求走正常幂等路径：不再重建、归属不变。
	again, created, err := mgr.EnsureV2WithID(ctx, "gw_stale", 42, "tenant-a", "seed-1", "task-1")
	if err != nil || created || again.APIKeyID != 42 {
		t.Fatalf("follow-up ensure: created=%v err=%v owner=%d", created, err, againOrZero(again))
	}
}

func againOrZero(s *Session) int {
	if s == nil {
		return 0
	}
	return s.APIKeyID
}

// 一条连 expires_at 字段都没有的哈希在 Get 眼里同样是「已过期」，也必须可被重新登记
// （否则这个 id 永远 503）。
func TestEnsureV2WithID_ReclaimsExpiredRecordWithoutExpiresAtField(t *testing.T) {
	mgr, mr := newTestManager(t)
	ctx := context.Background()

	mr.HSet("session:gw_nofield", "api_key_id", "7", "tenant_id", "tenant-old")
	mr.SetTTL("session:gw_nofield", time.Hour)
	if _, err := mgr.Get(ctx, "gw_nofield"); !errors.Is(err, ErrSessionExpired) {
		t.Fatalf("precondition: Get err = %v, want ErrSessionExpired", err)
	}

	sess, created, err := mgr.EnsureV2WithID(ctx, "gw_nofield", 42, "tenant-a", "", "")
	if err != nil || !created || sess.APIKeyID != 42 {
		t.Fatalf("ensure over a hash without expires_at: created=%v err=%v sess=%+v", created, err, sess)
	}
	if _, err := mgr.Get(ctx, "gw_nofield"); err != nil {
		t.Fatalf("re-registered record must resolve: %v", err)
	}
}

// 同一个过期 id 的多个并发认领者：恰好一个重建成功，其余拿到赢家的记录——
// 谁都不能把别人的新记录再覆盖一遍。
func TestEnsureV2WithID_ConcurrentClaimantsOfExpiredID_ConvergeOnOneOwner(t *testing.T) {
	mgr, mr := newTestManager(t)
	ctx := context.Background()
	if _, created, err := mgr.EnsureV2WithID(ctx, "gw_race", 7, "tenant-old", "", ""); err != nil || !created {
		t.Fatalf("seed record: created=%v err=%v", created, err)
	}
	expireButKeepKey(mr, "gw_race")

	const n = 12
	var wg sync.WaitGroup
	var mu sync.Mutex
	createdCount, owners, failures := 0, map[int]bool{}, []string{}
	for i := 1; i <= n; i++ {
		wg.Add(1)
		go func(keyID int) {
			defer wg.Done()
			sess, created, err := mgr.EnsureV2WithID(ctx, "gw_race", keyID, "tenant-a", "", "")
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failures = append(failures, fmt.Sprintf("key %d: %v", keyID, err))
				return
			}
			if created {
				createdCount++
			}
			if sess != nil {
				owners[sess.APIKeyID] = true
			}
		}(i)
	}
	wg.Wait()
	if len(failures) > 0 {
		t.Fatalf("claimants must not fail: %v", failures)
	}
	if createdCount != 1 {
		t.Fatalf("exactly one claimant must re-register the expired id, got %d", createdCount)
	}
	if len(owners) != 1 {
		t.Fatalf("all claimants must observe the same owner, got %v", owners)
	}
}

// 比较交换本身：脚本只替换「仍呈现调用者读到的那个陈旧状态」的键。
func TestEnsureV2WithIDScript_CompareAndSwap(t *testing.T) {
	mgr, mr := newTestManager(t)
	ctx := context.Background()
	client := mgr.redis.client

	keys := []string{"session:gw_cas", "session:key:cas", "session:apiKey:42:active"}
	stale := time.Now().Add(-time.Hour).Format(time.RFC3339)
	live := time.Now().Add(time.Hour).Format(time.RFC3339)
	fields := []any{"api_key_id", "42", "expires_at", live}
	run := func(observed string) int {
		t.Helper()
		args := append([]any{observed}, fields...)
		args = append(args, 3600, "gw_cas")
		v, err := ensureV2WithIDScript.Run(ctx, client, keys, args...).Int()
		if err != nil {
			t.Fatalf("script: %v", err)
		}
		return v
	}

	// ① 键不存在：普通创建。
	if run("") != 1 || mr.HGet("session:gw_cas", "api_key_id") != "42" {
		t.Fatal("an absent id must be created")
	}
	// ② 调用者以为不存在、其实键已在（并发首用）：不得覆盖。
	mr.HSet("session:gw_cas", "api_key_id", "7")
	if run("") != 0 || mr.HGet("session:gw_cas", "api_key_id") != "7" {
		t.Fatal("a caller that saw the id absent must not overwrite an existing record")
	}
	// ③ 活着的记录：即使调用者带着一个过期时间戳也不得覆盖（所有者是活的）。
	if run(stale) != 0 || mr.HGet("session:gw_cas", "api_key_id") != "7" {
		t.Fatal("a live record must keep its owner")
	}
	// ④ 记录已过期、且仍是调用者读到的那个 expires_at：替换。
	mr.HSet("session:gw_cas", "expires_at", stale)
	if run(stale) != 1 || mr.HGet("session:gw_cas", "api_key_id") != "42" || mr.HGet("session:gw_cas", "expires_at") != live {
		t.Fatal("a record still showing the observed stale expires_at must be replaced")
	}
	// ⑤ 记录已过期、但调用者读到之后被别人改过：不得覆盖（避免盖掉赢家）。
	other := time.Now().Add(-2 * time.Hour).Format(time.RFC3339)
	mr.HSet("session:gw_cas", "expires_at", other, "api_key_id", "9")
	if run(stale) != 0 || mr.HGet("session:gw_cas", "api_key_id") != "9" {
		t.Fatal("a record changed since the caller read it must keep its owner")
	}
	// ⑥ 过期且缺 expires_at 字段：带 <missing> 观察值的调用者可以替换。
	mr.HDel("session:gw_cas", "expires_at")
	if run(expiresAtMissing) != 1 || mr.HGet("session:gw_cas", "expires_at") != live {
		t.Fatal("an expired record without expires_at must be reclaimable")
	}
}
