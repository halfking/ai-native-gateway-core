package maas

// deduct_three_tier_switch_test.go —— 三级扣减**开关态**的判定矩阵与回落路径
// （2026-12-18 12h 审计轮）。
//
// ★ 为什么需要这个文件（★ 背景是 P0-2 ★）：
//
//	2026-12-18 那笔 P0 修复（0f5746cc15「回落路径漏扣租户层」）把
//	「开关未启用 / 观测模式 / 白名单外 / 黑名单」四条回落路径从
//	`return 0, nil` 改成回落 `DeductCreditsWithDetail` ——
//
//	★ 但它**一条回落路径的测试都没补**、★ 而且把既有回归测试
//	  `TestDeductCreditsThreeTier_OrgWalletMissingSkipsOrgLayer` 变成了**红灯**
//	  （★ 该测试断言 user 层被扣（余额 400）、2 条 ledger；★ 而开关默认关 ⇒
//	  ★ 回落只扣租户层 ⇒ 余额 500、1 条 ledger ★）★；
//
//	★ 它自称的验证是空的：★ `go test ./maas` 的 16 个用例在无
//	  `TEST_DATABASE_URL` 时**全部 SKIP** ⇒ ★ 「go test ⇒ ok」对本次改动
//	  ★ **零覆盖** ⇒ ★ 于是 P0-1（黑名单回落自死锁）也就这样溜过去了 ★。
//
// ⇒ 本文件补上三样东西：
//
//	① **无库单测**：判定矩阵（decideThreeTierRoute）——★ 开关的每个落点
//	   都能被**不需要 DB** 的单测直接覆盖 ★（★ 这正是原来完全没有的那层 ★）；
//	② **开关态注入**：让需要 DB 的集成测试能**显式**选择开关状态
//	   （★ 而不是「碰巧」靠默认值 ★）；
//	③ **回落路径的 DB 测试**：开关关 ⇒ 只扣租户层；★ 组织命中黑名单 ⇒
//	   只扣租户层且**不卡死**（★ 旧实现在这里会自死锁 ★）。
//
// ★ 包级 TestMain 的选择：★ 三级扣减的**默认语义是「开关关 ⇒ 只扣租户层」**
//   ⇒ 若不注入开关，既有那些「断言 org/user 层被扣」的集成测试会**集体变红**
//   （★ 而它们本来测的就是三级扣减路径 ★）⇒ ⇒ 包级默认**打开开关**
//   （★ 即：这些测试测的是「开关打开时的三级扣减」★）⇒ ⇒ 需要「开关关」
//   语义的用例**显式**关闭（见 TestDeductCreditsThreeTier_SwitchOff_*）。

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/settings"
)

// ── 开关态注入 ────────────────────────────────────────────────────────

// threeTierSettingsBackend 是 settings.Backend 的最小实现（★ 只读 ★）。
type threeTierSettingsBackend struct {
	store map[string][]byte
}

func (b *threeTierSettingsBackend) Get(_ settings.Scope, key string) ([]byte, error) {
	return b.store[key], nil
}

func (b *threeTierSettingsBackend) Set(_ settings.Scope, _ string, _ any) ([]byte, error) {
	return nil, nil
}

func (b *threeTierSettingsBackend) GetTenant(_ string, key string) ([]byte, error) {
	return b.store[key], nil
}

func (b *threeTierSettingsBackend) SetTenant(_, _ string, _ any) ([]byte, error) {
	return nil, nil
}

// installThreeTierSettings 把 settings.Global 换成「只含三级扣减 spec +
// 指定 DB 值」的注册表，并在测试结束后还原。
//
// ★ values 为 nil ⇒ 不注册后端 ⇒ 读取落到 **default**（★ enabled 默认 false ★）。
func installThreeTierSettings(t *testing.T, values map[string][]byte) {
	t.Helper()
	saved := settings.Global
	t.Cleanup(func() { settings.Global = saved })

	r := settings.NewRegistry()
	for _, sp := range settings.ThreeTierDeductionSpecs() {
		if err := r.RegisterSpec(sp); err != nil {
			t.Fatalf("register spec %s: %v", sp.Key, err)
		}
	}
	if values != nil {
		r.RegisterBackend(settings.ScopePlatform, &threeTierSettingsBackend{store: values})
	}
	settings.Global = r
}

// threeTierEnabledSettings 是「开关打开」的设置快照（★ 默认包级状态 ★）。
func threeTierEnabledSettings() map[string][]byte {
	return map[string][]byte{
		"billing.three_tier_deduction_enabled": []byte("true"),
	}
}

// TestMain 给整个 maas 包装上「三级扣减开关默认打开」的设置注册表。
//
// ★ 为什么放包级：★ 三级扣减的既有集成测试断言的是**三层都扣**
//
//	（★ org/user 余额减少、3 条 ledger ★）⇒ ★ 若开关默认关（settings.Global
//	在测试进程里没有注册任何 spec ⇒ 读到 fallback false）⇒ ★ 它们会**集体变红**
//	⇒ ★ 而它们本来测的就是「开关打开时的三级扣减」★。
//
// ★ 需要「开关关」语义的用例请**显式**调用 installThreeTierSettings(t, nil)
//
//	（★ 见 TestDeductCreditsThreeTier_SwitchOffFallsBackToTenantOnly ★）。
func TestMain(m *testing.M) {
	saved := settings.Global
	r := settings.NewRegistry()
	for _, sp := range settings.ThreeTierDeductionSpecs() {
		if err := r.RegisterSpec(sp); err != nil {
			fmt.Fprintf(os.Stderr, "register spec %s: %v\n", sp.Key, err)
			os.Exit(1)
		}
	}
	r.RegisterBackend(settings.ScopePlatform, &threeTierSettingsBackend{store: threeTierEnabledSettings()})
	settings.Global = r
	code := m.Run()
	settings.Global = saved
	os.Exit(code)
}

// ── ① 判定矩阵（★ 无需 DB ★）────────────────────────────────────────

// TestDecideThreeTierRoute_Matrix 钉住「三级扣减 vs 回落只扣租户层」的
// **判定矩阵** —— ★ 纯函数、★ 无需 DB ★ ⇒ ★ 这是原来完全缺失的那层覆盖 ★。
func TestDecideThreeTierRoute_Matrix(t *testing.T) {
	cases := []struct {
		name       string
		state      threeTierSwitchState
		tenantID   string
		wantThree  bool
		wantReason threeTierFallbackReason
	}{
		{
			name:       "开关关 ⇒ 回落",
			state:      threeTierSwitchState{Enabled: false},
			tenantID:   "t1",
			wantThree:  false,
			wantReason: threeTierFallbackSwitchOff,
		},
		{
			name:       "开关开 + 观测模式 ⇒ 回落",
			state:      threeTierSwitchState{Enabled: true, ObserveOnly: true},
			tenantID:   "t1",
			wantThree:  false,
			wantReason: threeTierFallbackObserveOnly,
		},
		{
			name:       "开关开 + 白名单非空且不含本租户 ⇒ 回落",
			state:      threeTierSwitchState{Enabled: true, Whitelist: []string{"other"}},
			tenantID:   "t1",
			wantThree:  false,
			wantReason: threeTierFallbackNotWhitelisted,
		},
		{
			name:       "开关开 + 白名单含本租户 ⇒ 三级扣减",
			state:      threeTierSwitchState{Enabled: true, Whitelist: []string{"t1"}},
			tenantID:   "t1",
			wantThree:  true,
			wantReason: threeTierFallbackNone,
		},
		{
			name:       "开关开 + 白名单空 ⇒ 全部租户走三级扣减",
			state:      threeTierSwitchState{Enabled: true},
			tenantID:   "t1",
			wantThree:  true,
			wantReason: threeTierFallbackNone,
		},
		{
			// ★ 判定顺序：观测模式**优先于**白名单（★ 与生产路径一致 ★）
			name:       "观测模式优先于白名单",
			state:      threeTierSwitchState{Enabled: true, ObserveOnly: true, Whitelist: []string{"t1"}},
			tenantID:   "t1",
			wantThree:  false,
			wantReason: threeTierFallbackObserveOnly,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := decideThreeTierRoute(c.state, c.tenantID)
			if got.ThreeTier != c.wantThree {
				t.Errorf("ThreeTier = %v, want %v", got.ThreeTier, c.wantThree)
			}
			if got.Reason != c.wantReason {
				t.Errorf("Reason = %q, want %q", got.Reason, c.wantReason)
			}
		})
	}
}

// TestThreeTierFallbackReasons_AreDistinct 钉住「回落原因」四个取值互不相同
// ⇒ ★ 指标维度（reason 标签）不会互相混淆 ★。
func TestThreeTierFallbackReasons_AreDistinct(t *testing.T) {
	seen := map[threeTierFallbackReason]bool{}
	for _, r := range []threeTierFallbackReason{
		threeTierFallbackSwitchOff,
		threeTierFallbackObserveOnly,
		threeTierFallbackNotWhitelisted,
		threeTierFallbackOrgBlacklisted,
	} {
		if r == threeTierFallbackNone {
			t.Errorf("回落原因不得复用 %q", threeTierFallbackNone)
		}
		if seen[r] {
			t.Errorf("回落原因重复：%q", r)
		}
		seen[r] = true
	}
}

// ── ③ 回落路径的 DB 测试（★ 需要 TEST_DATABASE_URL ★）────────────────

// TestDeductCreditsThreeTier_SwitchOffFallsBackToTenantOnly 钉住
// 「开关关 ⇒ 只扣租户层」这条回落契约。
//
// ★ 这条契约是 2026-12-18 那笔 P0 修复**声称**的核心（★ 「默认关闭＝零行为
//
//	变化」★）⇒ ★ 而它此前**没有任何测试** ⇒ ★ 本轮补上 ★。
func TestDeductCreditsThreeTier_SwitchOffFallsBackToTenantOnly(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	// ★ 显式「开关关」（★ 不注册后端 ⇒ 读到 default=false ★）
	installThreeTierSettings(t, nil)
	if settings.ThreeTierDeductionEnabled() {
		t.Fatal("测试前提不成立：开关应为关闭")
	}

	pool := setupTestThreeTierDB(t)
	svc := NewService(pool)
	ctx := context.Background()

	tenantID, orgID, userID, ownerUser := setupThreeTierWallets(t, pool, 10000, 5000, 1000)

	requestID := fmt.Sprintf("test-req-switchoff-%d", time.Now().UnixNano())
	deducted, err := svc.DeductCreditsThreeTier(ctx, tenantID, ownerUser, requestID, 100, nil)
	if err != nil {
		t.Fatalf("开关关闭时必须回落扣租户层，不能报错：%v", err)
	}
	if deducted != 100 {
		t.Fatalf("deducted = %d, want 100", deducted)
	}
	if got := getWalletBalance(t, pool, "tenant", tenantID); got != 9900 {
		t.Errorf("租户余额 = %d, want 9900（租户层必须被扣）", got)
	}
	if got := getWalletBalance(t, pool, "org", orgID); got != 5000 {
		t.Errorf("组织余额 = %d, want 5000（开关关 ⇒ 组织层不得被扣）", got)
	}
	if got := getWalletBalance(t, pool, "user", userID); got != 1000 {
		t.Errorf("用户余额 = %d, want 1000（开关关 ⇒ 用户层不得被扣）", got)
	}
	if n := countLedgerEntries(t, pool, requestID); n != 1 {
		t.Errorf("ledger 条数 = %d, want 1（只应有租户层一条）", n)
	}
}

// TestDeductCreditsThreeTier_OrgBlacklistFallsBackToTenantOnly 钉住
// 「组织命中黑名单 ⇒ 只扣租户层」这条回落契约，★ 并顺带钉住
// 「**不会自死锁**」★。
//
// ★ 2026-12-18 P0-1：★ 原实现在**持有 advisory lock 的事务内**回落
//
//	`DeductCreditsWithDetail` ⇒ 后者另开连接上的事务并申请**同一把**
//	`pg_advisory_xact_lock` ⇒ **自死锁** ⇒ ★ 黑名单组织**根本没扣成**
//	（★ 与那笔修复的意图正好相反 ★）⇒ ★ 本用例用 3s 超时把它钉住 ★。
func TestDeductCreditsThreeTier_OrgBlacklistFallsBackToTenantOnly(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	pool := setupTestThreeTierDB(t)
	svc := NewService(pool)

	tenantID, orgID, userID, ownerUser := setupThreeTierWallets(t, pool, 10000, 5000, 1000)

	// ★ 把本组织放进黑名单 ⇒ 必须回落租户层 ★
	installThreeTierSettings(t, map[string][]byte{
		"billing.three_tier_deduction_enabled": []byte("true"),
		"billing.three_tier_org_blacklist":     []byte(fmt.Sprintf("%d", orgID)),
	})

	// ★ 3s 超时：★ 旧实现在这里会一直卡到 ctx 取消 ★
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	start := time.Now()
	requestID := fmt.Sprintf("test-req-blacklist-%d", time.Now().UnixNano())
	deducted, err := svc.DeductCreditsThreeTier(ctx, tenantID, ownerUser, requestID, 100, nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("黑名单回落必须成功扣租户层（★ 不得自死锁 ★）：%v", err)
	}
	if elapsed > 2*time.Second {
		t.Errorf("黑名单回落耗时 %v ⇒ 疑似自死锁（★ 旧实现会卡到 ctx 超时 ★）", elapsed)
	}
	if deducted != 100 {
		t.Fatalf("deducted = %d, want 100", deducted)
	}
	if got := getWalletBalance(t, pool, "tenant", tenantID); got != 9900 {
		t.Errorf("租户余额 = %d, want 9900（★ 回落必须真扣租户层 ★）", got)
	}
	if got := getWalletBalance(t, pool, "org", orgID); got != 5000 {
		t.Errorf("组织余额 = %d, want 5000（黑名单 ⇒ 组织层不得被扣）", got)
	}
	if got := getWalletBalance(t, pool, "user", userID); got != 1000 {
		t.Errorf("用户余额 = %d, want 1000（黑名单 ⇒ 用户层不得被扣）", got)
	}
	if n := countLedgerEntries(t, pool, requestID); n != 1 {
		t.Errorf("ledger 条数 = %d, want 1（只应有租户层一条）", n)
	}
}
