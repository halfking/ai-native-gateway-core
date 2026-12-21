package v2

// manager_mirror_gear_contract_test.go
//
// ★★ 会话优化 v4 §14.3 mirror-first 齿轮契约 —— **P0 的 URSM Ready/Redis
// failure contract 测试** ★★
//
// ★ 为什么需要这道门（★ 方案原文逐字 ★）★
//
//	docs/03-design/02-feature-design/会话优化v4/分层端会话续接设计.md:733（T10 任务）：
//	  「前置门禁：必须先通过 P0 的 URSM Ready/Redis failure contract 测试；
//	    在 mirror-first 矛盾修复前不得接入生产路由。」
//	★ 同文档 §674 的理由：
//	  「否则新增 nodestatecache 会把过期镜像放大为更多路由。」
//
// ★ ★ 为什么这道门**此前不存在**（★ 2026-12-21 L456 轮实测 ★）★
//
//	① mirror-first 矛盾的**代码修复已落地**（★ 2026-08-18，★ manager.go:463-484 ★）：
//	   ★ 目标档（★ 默认、★ `MirrorGraceEnabled=false` ★）＝ 全镜像命中前先
//	   ★ **PING 验证 Redis 可达**、★ 不可达则**保护性拒绝**（★ 包装
//	   ★ `store.ErrRedisUnavailable` ★）★；
//	   ★ 宽限档（★ `MirrorGraceEnabled=true` ★）＝ 软 TTL 内可降级只读；
//	② ★ 但**没有任何测试钉住这个契约** ★（★ 全 `domains/ursm/v2/**` 无
//	   ★ `MirrorGrace` / 齿轮相关的测试 ★）★
//	⇒ ⇒ ★ 一旦有人把「保护性拒绝」改回 fail-open（★ **正是 P0-1 那个缺陷形态** ★），
//	   ★ 现有门**全绿** ★ ⇒ ★ Redis 故障时会把过期镜像当权威继续路由 ★
//	⇒ ⇒ ★ 本文件就是那个缺口 ★
//
// ★ 为什么现在写它（★ L456 轮的两项 owner 裁决之一是 C4 裁决 ★）★
//
//	C4（`domains/nodestatecache` 删还是留并接线）的**方案明文前置门禁**
//	就是「通过 P0 的 URSM Ready/Redis failure contract 测试」★
//	⇒ ★ 本文件把**测试这一半**闭合 ★（★ 代码那一半 2026-08-18 已完成 ★）
//	⇒ ⇒ ★ owner 的 C4 裁决因此从「前置未知」变成「**前置已闭合、只差接线**」
//	⇒ ★ ★ 本文件**不预设裁决、★ 不动生产面** ★（★ 纯测试、★ 零生产影响 ★）

import (
	"context"
	"errors"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/kaixuan/llm-gateway-go/domains/ursm/v2/api"
	"github.com/kaixuan/llm-gateway-go/domains/ursm/v2/statesource"
	"github.com/kaixuan/llm-gateway-go/domains/ursm/v2/store"
)

// mirrorGearSeed 是本文件的统一候选种子。
func mirrorGearSeed() CandidateSeed {
	return CandidateSeed{
		ProviderID: 1, CredentialID: 7, RawModel: "model-a", TenantID: "tenant-a",
	}
}

// mirrorGearManager 造一个 authoritative 模式的 manager（带 LRU 镜像）。
func mirrorGearManager(t *testing.T, grace bool) (*Manager, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	cfg := DefaultConfig()
	cfg.Mode = api.ModeAuthoritative
	cfg.LRUMirrorSize = 32
	cfg.MirrorGraceEnabled = grace
	mgr := New(Dependencies{Redis: rdb, Config: cfg})
	t.Cleanup(mgr.Close)
	return mgr, mr
}

// TestMirrorServeTargetGearRejectsWhenRedisDown 钉**目标档**（默认档）的
// 保护性拒绝：★ 全镜像命中 + Redis 不可达 ⇒ 必须拒绝、★ 且错误必须可
// `errors.Is(err, store.ErrRedisUnavailable)` 精确识别 ★。
//
// ★ 这条是「Redis 故障不路由」这条数据面契约的**镜像路径**那一半 ★
func TestMirrorServeTargetGearRejectsWhenRedisDown(t *testing.T) {
	mgr, mr := mirrorGearManager(t, false)
	ctx := context.Background()
	seed := mirrorGearSeed()

	if err := mgr.SetReady(ctx, true); err != nil {
		t.Fatalf("set ready: %v", err)
	}
	if err := mgr.SetSeedForTest(ctx, seed); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// 第一次读：镜像未命中 ⇒ 走 Redis 权威读 ⇒ 回填镜像。
	views, src, err := mgr.FilterAndScoreReadyWithSource(ctx, []CandidateSeed{seed}, true)
	if err != nil {
		t.Fatalf("first read (redis alive) must succeed: %v", err)
	}
	if len(views) != 1 {
		t.Fatalf("first read views = %d, want 1", len(views))
	}
	if src == statesource.StateSourceNodeMirrorHit {
		t.Fatal("first read must not be a mirror hit (mirror was cold)")
	}
	if _, ok := mgr.nodeMirror.GetForTenant(seed.TenantID, seed.CredentialID, seed.RawModel); !ok {
		t.Fatal("mirror must be backfilled from the authoritative redis read")
	}

	// Redis 挂掉。
	mr.Close()

	// 第二次读：全镜像命中 + Redis 不可达 ⇒ 目标档必须**保护性拒绝**。
	got, gotSrc, err := mgr.FilterAndScoreReadyWithSource(ctx, []CandidateSeed{seed}, true)
	if err == nil {
		t.Fatalf("target gear must reject when redis is down, got views=%+v source=%q", got, gotSrc)
	}
	if !errors.Is(err, store.ErrRedisUnavailable) {
		t.Fatalf("rejection must wrap store.ErrRedisUnavailable, got %v", err)
	}
	if len(got) != 0 || gotSrc != "" {
		t.Fatalf("rejection must not return views or source: views=%+v source=%q", got, gotSrc)
	}
}

// TestMirrorServeGraceGearServesWithinSoftTTL 钉**宽限档**的降级只读：
// ★ 全镜像命中 + Redis 不可达 ⇒ 仍可服务（★ 软 TTL 界内 ★）、★ 且来源标签
// 必须是 `StateSourceNodeMirrorHit` ★ ⇒ ★ 看板据此给软 TTL 定量 ★。
func TestMirrorServeGraceGearServesWithinSoftTTL(t *testing.T) {
	mgr, mr := mirrorGearManager(t, true)
	ctx := context.Background()
	seed := mirrorGearSeed()

	if err := mgr.SetReady(ctx, true); err != nil {
		t.Fatalf("set ready: %v", err)
	}
	if err := mgr.SetSeedForTest(ctx, seed); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, _, err := mgr.FilterAndScoreReadyWithSource(ctx, []CandidateSeed{seed}, true); err != nil {
		t.Fatalf("first read (redis alive) must succeed: %v", err)
	}
	if _, ok := mgr.nodeMirror.GetForTenant(seed.TenantID, seed.CredentialID, seed.RawModel); !ok {
		t.Fatal("mirror must be backfilled from the authoritative redis read")
	}

	mr.Close()

	got, gotSrc, err := mgr.FilterAndScoreReadyWithSource(ctx, []CandidateSeed{seed}, true)
	if err != nil {
		t.Fatalf("grace gear must serve degraded read-only routing, got err=%v", err)
	}
	if len(got) != 1 {
		t.Fatalf("grace gear views = %d, want 1", len(got))
	}
	if gotSrc != statesource.StateSourceNodeMirrorHit {
		t.Fatalf("grace gear source = %q, want %q", gotSrc, statesource.StateSourceNodeMirrorHit)
	}
}

// TestMirrorServeTargetGearServesWhenRedisAlive 钉目标档**不是**「一律拒绝」：
// ★ Redis 可达时全镜像命中必须照常服务 ★ ⇒ ★ 保护性拒绝只发生在
// 「Redis 不可达」这一个分支上 ★。
func TestMirrorServeTargetGearServesWhenRedisAlive(t *testing.T) {
	mgr, _ := mirrorGearManager(t, false)
	ctx := context.Background()
	seed := mirrorGearSeed()

	if err := mgr.SetReady(ctx, true); err != nil {
		t.Fatalf("set ready: %v", err)
	}
	if err := mgr.SetSeedForTest(ctx, seed); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, _, err := mgr.FilterAndScoreReadyWithSource(ctx, []CandidateSeed{seed}, true); err != nil {
		t.Fatalf("first read must succeed: %v", err)
	}

	// Redis 仍可达 ⇒ 第二次读全镜像命中 ⇒ 必须服务成功。
	got, gotSrc, err := mgr.FilterAndScoreReadyWithSource(ctx, []CandidateSeed{seed}, true)
	if err != nil {
		t.Fatalf("target gear with redis alive must serve, got err=%v", err)
	}
	if len(got) != 1 {
		t.Fatalf("target gear views = %d, want 1", len(got))
	}
	if gotSrc != statesource.StateSourceNodeMirrorHit {
		t.Fatalf("target gear source = %q, want %q", gotSrc, statesource.StateSourceNodeMirrorHit)
	}
}

// TestMirrorGearReadyGateStillWinsOverMirror 钉**档位之上还有一道 ready 闸**：
// ★ ready=false ⇒ 即使镜像全命中、★ 即使 Redis 不可达、★ 即使宽限档开着
// ★ 也必须拒绝（★ afb13c9ea 的 ready-gate 契约、★ 任何齿轮都不得绕过它 ★）。
func TestMirrorGearReadyGateStillWinsOverMirror(t *testing.T) {
	mgr, mr := mirrorGearManager(t, true)
	ctx := context.Background()
	seed := mirrorGearSeed()

	if err := mgr.SetSeedForTest(ctx, seed); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, _, err := mgr.FilterAndScoreReadyWithSource(ctx, []CandidateSeed{seed}, true); err != nil {
		t.Fatalf("first read must succeed: %v", err)
	}
	mr.Close()

	got, gotSrc, err := mgr.FilterAndScoreReadyWithSource(ctx, []CandidateSeed{seed}, false)
	if err == nil {
		t.Fatalf("ready=false must reject regardless of gear, got views=%+v source=%q", got, gotSrc)
	}
	if len(got) != 0 || gotSrc != "" {
		t.Fatalf("ready-gate rejection must not return views or source: views=%+v source=%q", got, gotSrc)
	}
}
