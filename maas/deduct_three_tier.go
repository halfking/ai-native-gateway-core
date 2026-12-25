package maas

// 三级钱包扣费实现（2026-12-02）
//
// 功能：扩展现有 DeductCreditsWithDetail 支持组织/用户钱包扣减
// 架构：租户 → 组织 → 用户（三级完整，通过默认组织保证）
// 依赖：迁移 1004A（默认组织机制）
// 口径：
//   - 租户钱包：现有逻辑保持不变（订阅→赠送→购买三级扣费）
//   - 组织钱包：直接扣减 balance_credits（单一余额池）
//   - 用户钱包：直接扣减 balance_credits（单一余额池）
// Ledger:
//   - 租户：pool IN ('subscription_quota', 'granted', 'purchased')
//   - 组织：pool = 'org_wallet', note = 'org_id:123'
//   - 用户：pool = 'user_wallet', note = 'user_id:456'

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// rowQuerier 取单行查询的最小接口。
//
// ★ pgx.Tx 与 pgxpool.Pool 都满足它 ⇒ ★ 「解析用户/组织」既能在事务内
//
//	也能在事务外调用 —— ★ 组织黑名单闸**必须在开事务之前**判定
//	（理由见 DeductCreditsThreeTier 里的 P0 说明）。
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// resolveUserOrgWithDefault 解析用户和组织，保证返回有效的 orgID
//
// 核心逻辑：
//  1. 如果用户有 org_id，直接返回
//  2. 如果用户的 org_id = NULL，自动查找租户的默认组织
//  3. 如果找不到默认组织，返回错误（理论上不应发生，迁移1004A保证）
//
// 返回值：
//   - userID: 用户ID（> 0 表示找到）
//   - orgID: 组织ID（> 0 表示找到，包括默认组织）
//   - err: 解析失败时的错误（用户不存在、租户无默认组织等）
func (s *Service) resolveUserOrgWithDefault(
	ctx context.Context,
	querier rowQuerier,
	tenantID, ownerUser string,
) (userID, orgID int, err error) {
	// Only a missing assignment can use the tenant default. A broken reference
	// must never debit a foreign organization, even after an in-flight change.
	err = querier.QueryRow(ctx, `
		SELECT
			u.id,
			CASE WHEN u.org_id IS NOT NULL AND assigned.id IS NULL THEN 0
			     ELSE COALESCE(u.org_id, default_org.id, 0) END as resolved_org_id
		FROM users u
		LEFT JOIN organizations assigned
			ON assigned.tenant_id = u.tenant_id AND assigned.id = u.org_id
		LEFT JOIN organizations default_org
			ON default_org.tenant_id = u.tenant_id
			AND u.org_id IS NULL AND default_org.is_default = true
		WHERE u.tenant_id = $1
		  AND u.username = $2
	`, tenantID, ownerUser).Scan(&userID, &orgID)

	if err == pgx.ErrNoRows {
		return 0, 0, fmt.Errorf("user not found: tenant=%s, username=%s", tenantID, ownerUser)
	}
	if err != nil {
		return 0, 0, fmt.Errorf("resolve user org: %w", err)
	}

	// 二次验证：确保 orgID 有效
	// （理论上不应该为0，因为 COALESCE + 默认组织兜底）
	if orgID == 0 {
		slog.Warn("user has no org and no default org found (migration 1004A may not have run)",
			"tenant_id", tenantID, "owner_user", ownerUser, "user_id", userID)
		return userID, 0, fmt.Errorf("user %s has no organization and tenant %s has no default org", ownerUser, tenantID)
	}

	return userID, orgID, nil
}

// resolveOrgIDForBlacklist 在**事务外**解析组织 ID，专供组织黑名单闸使用。
//
// ★ 为什么要单独一个入口：黑名单闸必须在**开事务之前**判定（★ 否则回落
//
//	路径会在持锁事务里嵌套开事务 ⇒ advisory lock 自死锁，见
//	DeductCreditsThreeTier 里的 P0 说明 ★）。
//
// ★ 解析失败时返回 0（= 不命中黑名单）⇒ 后续事务内的解析仍然生效 ⇒
//
//	★ **闸门失效不会导致错扣**（黑名单是「紧急关闭」用途，漏命中等于
//	★ 没关 ⇒ 但那也正是事务内路径原本的行为，不是新引入的风险 ★）。
func (s *Service) resolveOrgIDForBlacklist(ctx context.Context, tenantID, ownerUser string) int {
	_, orgID, err := s.resolveUserOrgWithDefault(ctx, s.pool, tenantID, ownerUser)
	if err != nil {
		slog.Debug("three_tier_deduction: pre-tx org resolve failed (blacklist gate skipped)",
			"tenant_id", tenantID, "owner_user", ownerUser, "error", err)
		return 0
	}
	return orgID
}

// deductOrgWallet 扣减组织钱包
//
// 参数：
//   - orgID: 组织ID
//   - credits: 要扣减的积分数（必须 > 0）
//
// 返回值：
//   - balanceAfter: 扣减后的余额（可能为负数，取决于 credit_policy）
//   - err: 扣减失败时的错误（钱包不存在、数据库错误等）
//
// 错误处理：
//   - ErrNoRows: 组织钱包不存在（不应发生，迁移1004A保证默认组织有钱包）
//   - 其他错误: 数据库错误，返回给调用方，触发事务回滚
func (s *Service) deductOrgWallet(
	ctx context.Context,
	tx pgx.Tx,
	orgID int,
	credits int64,
) (balanceAfter int64, err error) {
	err = tx.QueryRow(ctx, `
		UPDATE org_credit_wallets
		SET balance_credits = balance_credits - $1,
		    updated_at = now()
		WHERE org_id = $2
		RETURNING balance_credits
	`, credits, orgID).Scan(&balanceAfter)

	if err == pgx.ErrNoRows {
		// 组织钱包不存在：可按调用方策略降级（errors.Is(err, pgx.ErrNoRows) 可判）。
		return 0, fmt.Errorf("org wallet not found: org_id=%d: %w", orgID, pgx.ErrNoRows)
	}

	if err != nil {
		return 0, fmt.Errorf("update org wallet: %w", err)
	}

	return balanceAfter, nil
}

// deductUserWallet 扣减用户钱包
//
// 参数：
//   - userID: 用户ID
//   - credits: 要扣减的积分数（必须 > 0）
//
// 返回值：
//   - balanceAfter: 扣减后的余额（可能为负数）
//   - err: 扣减失败时的错误
//
// 特殊处理：
//   - 如果用户钱包不存在（ErrNoRows），返回 nil error（优雅降级）
//   - 这是因为新用户可能尚未初始化钱包
//   - 调用方应检查返回的 error 是否为 nil 来判断是否成功扣减
func (s *Service) deductUserWallet(
	ctx context.Context,
	tx pgx.Tx,
	userID int,
	credits int64,
) (balanceAfter int64, err error) {
	err = tx.QueryRow(ctx, `
		UPDATE user_credit_wallets
		SET balance_credits = balance_credits - $1,
		    updated_at = now()
		WHERE user_id = $2
		RETURNING balance_credits
	`, credits, userID).Scan(&balanceAfter)

	if err == pgx.ErrNoRows {
		// 用户钱包不存在：优雅降级（Warn + 跳过用户层扣费）
		// 这是允许的，因为：
		// 1. 新用户可能尚未初始化钱包
		// 2. 不应阻断核心扣费流程
		// 3. 租户和组织层的扣费仍会执行
		slog.Warn("user wallet not found, skip user-level deduction (graceful degradation)",
			"user_id", userID, "credits", credits)
		return 0, pgx.ErrNoRows // 返回 ErrNoRows 让调用方知道钱包不存在
	}

	if err != nil {
		return 0, fmt.Errorf("update user wallet: %w", err)
	}

	return balanceAfter, nil
}

// DeductCreditsThreeTier 三级钱包扣费公共接口
//
// 此方法是对外暴露的公共接口，用于替代/包装现有的 DeductCreditsWithDetail
//
// 执行顺序：
//  1. 幂等性检查（与现有逻辑一致）
//  2. 解析用户和组织（使用默认组织兜底）
//  3. 扣减租户钱包（订阅→赠送→购买）
//  4. 扣减组织钱包
//  5. 扣减用户钱包
//  6. 写三级 ledger 记录
//
// 事务保证：
//   - 所有操作在同一事务内执行
//   - 任一步骤失败，整个事务回滚
//   - 三级钱包余额保持一致
//
// 降级策略（2026-12-16 核实修复）：
//   - 如果用户/组织解析失败（用户不存在、租户无默认组织）：降级只扣租户层（Warn）
//   - 如果组织钱包不存在：跳过组织层（Warn），租户层已扣，不回滚
//   - 如果用户钱包不存在：优雅降级，跳过用户层（Warn 日志）
//   - 真 DB 错误仍整体回滚
//
// 参数：同 DeductCreditsWithDetail
//
// 返回值：
//   - 实际扣减的积分数
//   - error: 扣费失败时的错误
func (s *Service) DeductCreditsThreeTier(
	ctx context.Context,
	tenantID, ownerUser, requestID string,
	credits int64,
	detail []byte,
) (int64, error) {
	if !s.Enabled() {
		return 0, nil
	}

	if tenantID == "" || tenantDefaultExempt(tenantID) {
		return 0, nil
	}

	if credits <= 0 {
		return 0, nil
	}

	// ═════════════════════════════════════════════════════════════
	// 2026-12-17: 三级扣减分阶段启用开关判定
	//
	// ★★★ P0 修复（2026-12-18）：★ 本段原实现「开关未启用/观测模式/过滤命中」
	//   时 `return 0, nil` 或 `return credits, nil`（**不扣任何钱包**），
	//   ★ 而**唯一调用点** `domains/streaming/handler.go#deductCreditsAsync`
	//   ★ **没有任何回落逻辑**（注释写明「只扣减钱包，不重新计算积分」），
	//   ⇒ ⇒ **⇒ 默认关闭状态下所有非 default 租户请求都会【漏扣租户层】**，
	//   ⇒ ⇒ **⇒ 观测模式下更会「返回已扣但实际未扣」造成账务不一致**。
	//   ★ 修复：所有非三级扣减路径**一律回落 `DeductCreditsWithDetail`**
	//   （仅扣租户层 = 存量行为），★ 使「默认关闭」真正等于零行为变化。
	// ═════════════════════════════════════════════════════════════

	// 1. 全局开关未启用（默认）⇒ 回落租户层扣减（存量行为）
	//    ★ 2026-12-18：读开关时**把「后端读失败」单独带出来** ——
	//      EffectiveValue 会吞掉后端读错误并静默回落到 env→default
	//      （settings/spec.go ResolveValue）⇒ 「读失败」与「读都没读」
	//      不可区分 ⇒ 开关读失败时**没有任何信号**。
	//      ⇒ 这里显式区分并记一条降级计数（运维可见），行为不变（仍回落租户层）。
	enabled, switchReadFailed := settings.GetPlatformBoolWithReadStatus(
		"billing.three_tier_deduction_enabled", false)
	if switchReadFailed {
		slog.Warn("three_tier_deduction: switch read failed ⇒ degrade to tenant-only",
			"tenant_id", tenantID, "request_id", requestID)
		recordThreeTierDegradation(tenantID, "switch_read_failed")
	}

	// 2~3. 观测模式 / 租户白名单的判定抽成**纯函数**（decideThreeTierRoute）
	//      ⇒ ★ 开关的每一个落点都能被**无库单测**直接覆盖 ★
	//      （★ 2026-12-18：原判定埋在扣减函数里、★ 只能在需要 DB 的集成测试
	//      里被覆盖 ⇒ ★ 四条回落分支**零单测覆盖** ★ ⇒ ★ P0-1 自死锁就是这样
	//      溜过去的 ★）。
	//
	//      ★ 读取顺序保持「懒读」：开关关 ⇒ 不再读 observe/whitelist（★ 省 2 次
	//      DB 往返 ★）⇒ 热路径开销不变。
	switchState := threeTierSwitchState{Enabled: enabled}
	if enabled {
		switchState.ObserveOnly = settings.ThreeTierObserveOnly()
		switchState.Whitelist = settings.ThreeTierTenantWhitelist()
	}
	route := decideThreeTierRoute(switchState, tenantID)
	switch route.Reason {
	case threeTierFallbackSwitchOff:
		recordThreeTierDeduction(tenantID, "skipped")
		recordThreeTierDegradation(tenantID, string(route.Reason))
		return s.DeductCreditsWithDetail(ctx, tenantID, ownerUser, requestID, credits, detail)
	case threeTierFallbackObserveOnly:
		// 观测模式（Phase 1）：记录 org/user 层「本应扣减」的意图，
		// 实际仍只扣租户层 ⇒ 零行为变化、零扣减风险。
		slog.Info("three_tier_deduction_observe_mode",
			"tenant_id", tenantID,
			"owner_user", ownerUser,
			"request_id", requestID,
			"credits", credits,
			"would_deduct_org", credits,
			"would_deduct_user", credits,
			"actual", "tenant_only",
			"detail_bytes", len(detail),
		)
		recordObserveModeHit()
		recordThreeTierDeduction(tenantID, "skipped")
		recordThreeTierDegradation(tenantID, string(route.Reason))
		return s.DeductCreditsWithDetail(ctx, tenantID, ownerUser, requestID, credits, detail)
	case threeTierFallbackNotWhitelisted:
		// 租户白名单判定（Phase 2 灰度）⇒ 不在白名单回落租户层
		slog.Debug("three_tier_deduction: tenant not in whitelist, fallback to tenant-only",
			"tenant_id", tenantID)
		recordWhitelistSkip(tenantID)
		recordThreeTierDeduction(tenantID, "skipped")
		recordThreeTierDegradation(tenantID, string(route.Reason))
		return s.DeductCreditsWithDetail(ctx, tenantID, ownerUser, requestID, credits, detail)
	}

	// ═════════════════════════════════════════════════════════════
	// 组织黑名单闸（★ 必须在【开事务之前】判定 ★）
	//
	// ★★ P0（2026-12-18 审计轮）：本闸原先**在事务内**判定，命中后回落
	//   `s.DeductCreditsWithDetail(...)` —— 而后者会**另开一条池连接上的
	//   事务**，并对同一 (tenant_id, request_id) 申请**同一把**
	//   `pg_advisory_xact_lock`（maas/deduct_credits.go:108）⇒
	//   **外层事务持锁、内层等锁 ⇒ 自死锁** ⇒
	//   ★ 黑名单组织**根本没扣成**（与 2026-12-18 那笔 P0 修复的意图正好相反）、
	//   ★ 每次还白烧一条池连接（外层事务未提交前占着）、
	//   ★ 且要卡到 ctx 超时（生产链路 5s、补扣队列整批 5 分钟）。
	// ⇒ 修法：把 org 解析 + 黑名单判定**前移到开事务之前** ⇒ 回落路径与另外
	//   三条回落路径（开关关 / 观测模式 / 白名单外）**同形**（单层事务、无嵌套）。
	// ★ 为什么 org 要单独在事务外解析一次：黑名单闸必须知道 orgID，而 orgID
	//   来自用户表 ⇒ ★ 只能查一次；事务内那次解析**仍然保留**（★ 扣减用的
	//   快照仍在事务内取得 ★）⇒ ★ 两次解析的窗口极小、且闸门只影响
	//   「是否回落」而不影响扣减金额本身 ★。
	if preOrgID := s.resolveOrgIDForBlacklist(ctx, tenantID, ownerUser); preOrgID > 0 {
		for _, id := range settings.ThreeTierOrgBlacklist() {
			if id == int64(preOrgID) {
				slog.Warn("three_tier_deduction: org in blacklist, fallback to tenant-only",
					"org_id", preOrgID, "tenant_id", tenantID)
				recordBlacklistSkip(tenantID, preOrgID)
				recordThreeTierDeduction(tenantID, "skipped")
				recordThreeTierDegradation(tenantID, "org_blacklisted")
				return s.DeductCreditsWithDetail(ctx, tenantID, ownerUser, requestID, credits, detail)
			}
		}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		recordThreeTierDeduction(tenantID, "failure")
		return 0, err
	}
	//nolint:errcheck // deferred rollback, best-effort
	defer tx.Rollback(ctx)

	// 1. 幂等性检查：是否已扣费
	if requestID != "" {
		alreadyCharged, err := lookupChargedRequest(ctx, tx, tenantID, requestID)
		if err != nil {
			recordThreeTierDeduction(tenantID, "failure")
			return 0, err
		}

		if alreadyCharged > 0 {
			slog.Info("request already charged, skipping",
				"request_id", requestID,
				"tenant_id", tenantID,
				"already_charged", alreadyCharged)
			if err := tx.Commit(ctx); err != nil {
				return 0, err
			}
			return alreadyCharged, nil
		}
	}

	// 2. 解析用户和组织（使用默认组织兜底）。
	// 2026-12-16 核实修复（缺口 #5 接线）：解析失败（owner_user 不在 users
	// 表 / 租户无默认组织）不再让整笔扣费回滚——否则生产上 owner 缺失的
	// 请求会连租户层都不扣（静默漏费）。降级为跳过无法解析的层并 Warn
	//（R-L463-2 起：用户存在但无组织 ⇒ 只跳过组织层，用户层仍扣）。
	userID, orgID, err := s.resolveUserOrgWithDefault(ctx, tx, tenantID, ownerUser)
	if err != nil {
		slog.Warn("three-tier deduction: resolve user/org failed, degrade unresolved layers",
			"tenant_id", tenantID, "owner_user", ownerUser, "error", err,
			"resolved_user_id", userID, "resolved_org_id", orgID)
		// ★ 2026-12-22（L462／第 331 轮）：这条降级此前**只有 slog、没有任何指标**
		//   ⇒ 「白名单内租户的组织/用户层没扣」在监控面上完全不可见（211 实测：
		//   quota-e2e-20261216 在 12-21 11:23–17:34 的 7 笔 owner 为空的请求只落了
		//   granted 一行，Prometheus 里该租户零 degradation 样本）。
		//   metrics_three_tier.go 早就把 resolve_failed 列为 reason 之一，但全仓无调用点。
		recordThreeTierDegradation(tenantID, "resolve_failed")
		// ★ 2026-12-23（R-L463-2）：resolveUserOrgWithDefault 在「用户已找到
		//   (userID>0) 但 org_id 为空且租户无默认组织」时返回 (userID, 0, err)。
		//   旧写法把 userID 与 orgID 一并置 0，把已解析出的 userID 也丢弃 ⇒ 用户层
		//   也被跳过（用户钱包即使存在也不扣）。新口径：只跳过解析失败的**组织层**，
		//   用户层按 userID 照常扣减；用户本身不存在时 userID 已是 0 ⇒ 行为不变。
		orgID = 0
	}

	slog.Info("three-tier deduction: resolved user and org",
		"tenant_id", tenantID,
		"owner_user", ownerUser,
		"user_id", userID,
		"org_id", orgID)

	// ★ 组织黑名单判定**已在开事务之前**完成（见上文「组织黑名单闸」）。
	//   ★ 这里**绝不能**再判一次 ★ —— 事务内判 + 回落 = 嵌套事务 =
	//   ★ 与外层事务争同一把 advisory lock ⇒ 自死锁（2026-12-18 P0）★。

	// ═════════════════════════════════════════════════════════════
	// 步骤3~5：三级扣费本体（★ 走【事务内】那一步 ★ ⇒ ★ 事务边界只有这一处 ★）
	// ═════════════════════════════════════════════════════════════

	// ★ ★★ **★ 而【三层都在事务内那一步里扣】★★（★ 单一实现、★ 不两处各写一遍 ★）
	//   ★ ⇒ ★ ⇒ 公共接口与测试走【同一段代码】⇒ ★ ⇒ **测出来的行为就是线上行为** ★★
	//   ★ ★★ **★ 而【绝不能在外面再扣一次租户层】★★（★ 否则【租户钱包被扣两遍】★★
	//   ★   ⇒ ★ ⇒ **⇒ 所以这里【只调这一次】、★ 不在事务外重复扣 ★** ★★
	rec := &threeTierCreditsRecorder{}
	if _, err := s.deductThreeTier(ctx, tx, tenantID, orgID, userID,
		ownerUser, requestID, credits, detail, rec); err != nil {
		recordThreeTierDeduction(tenantID, "failure")
		return 0, err
	}

	// 6. 提交事务
	if err := tx.Commit(ctx); err != nil {
		recordThreeTierDeduction(tenantID, "failure")
		return 0, err
	}

	// ★ 提交后才上报 credits（★ 事务回滚时不虚增 ★）
	//   ★ 2026-12-18：原实现在**事务内**（deductThreeTier 里）就
	//     recordThreeTierCredits ⇒ 而 Prometheus counter **不可回退** ⇒
	//     若随后 org/user 层扣减失败、或 tx.Commit 失败 ⇒ 整个事务回滚、
	//     租户层实际**没扣**，可 credits counter 已永久加值 ⇒ 指标虚高。
	if rec.tenant {
		recordThreeTierCredits(tenantID, "tenant", credits)
	}
	if rec.org {
		recordThreeTierCredits(tenantID, "org", credits)
	}
	if rec.user {
		recordThreeTierCredits(tenantID, "user", credits)
	}

	// ★ 2026-12-23（L466／第 335 轮，R-L463-4）：结果标签区分「三层齐全」(success)
	//   与「提交但未三层齐全」(degraded) —— 旧口径一律记 success，导致降级后只扣租户层
	//   或两层的提交流水在 deduction_total 里与三层齐全不可区分（211 实测 success=2 中
	//   有 1 次是降级）。degraded 的缺失原因仍由 degradation_total 的 reason 承担。
	result := threeTierDeductionResult(rec)
	slog.Info("three-tier deduction completed",
		"request_id", requestID,
		"tenant_id", tenantID,
		"total_credits", credits,
		"tenant_deducted", credits,
		"result", result,
		"deducted_tenant", rec != nil && rec.tenant,
		"deducted_org", rec != nil && rec.org,
		"deducted_user", rec != nil && rec.user)

	recordThreeTierDeduction(tenantID, result)
	return credits, nil
}

// ═════════════════════════════════════════════════════════════
// 事务内的三级扣费（★ 租户 → 组织 → 用户 ★）
// ═════════════════════════════════════════════════════════════

// threeTierSwitchState 是三级扣减开关的**快照**（★ 由调用方读好后传入 ★）。
type threeTierSwitchState struct {
	// Enabled：全局开关（billing.three_tier_deduction_enabled）。
	Enabled bool
	// ObserveOnly：观测模式（billing.three_tier_observe_only）。
	ObserveOnly bool
	// Whitelist：租户白名单（★ 空 ⇒ 全部租户 ★）。
	Whitelist []string
}

// threeTierFallbackReason 是「回落只扣租户层」的**原因**。
//
// ★ 兼作指标维度（maas_three_tier_degradation_total 的 reason 标签）★
// ⇒ 运维能一眼看出「这次为什么没走三级扣减」。
type threeTierFallbackReason string

const (
	// threeTierFallbackNone：走三级扣减（无回落）。
	threeTierFallbackNone threeTierFallbackReason = ""
	// threeTierFallbackSwitchOff：全局开关未启用。
	threeTierFallbackSwitchOff threeTierFallbackReason = "switch_off"
	// threeTierFallbackObserveOnly：观测模式（Phase 1）。
	threeTierFallbackObserveOnly threeTierFallbackReason = "observe_only"
	// threeTierFallbackNotWhitelisted：不在租户白名单（Phase 2 灰度）。
	threeTierFallbackNotWhitelisted threeTierFallbackReason = "not_whitelisted"
	// threeTierFallbackOrgBlacklisted：命中组织黑名单（紧急关闭）。
	threeTierFallbackOrgBlacklisted threeTierFallbackReason = "org_blacklisted"
)

// threeTierRouteResult 是路由判定结果。
type threeTierRouteResult struct {
	// ThreeTier=true ⇒ 走三级扣减；false ⇒ 回落只扣租户层。
	ThreeTier bool
	// Reason：回落原因（ThreeTier=true 时为空）。
	Reason threeTierFallbackReason
}

// decideThreeTierRoute 判定「三级扣减 vs 回落只扣租户层」。
//
// ★ 为什么抽成**纯函数**（2026-12-18 审计轮 P0-2）：
//
//	原判定逻辑埋在 `DeductCreditsThreeTier` 里、而它一进来就要 **DB** ⇒
//	⇒ 开关的每个落点只能在需要 `TEST_DATABASE_URL` 的集成测试里被覆盖 ⇒
//	⇒ **无库 CI 里这些分支零覆盖** ⇒ ★ P0-1（黑名单回落自死锁）就是这样
//	溜过去的（★ 而那笔修复自称「go test ⇒ ok」★ 实际是 16 个用例全 SKIP ★）。
//
//	⇒ 本函数**不碰 DB、不读设置** ⇒ ⇒ 判定矩阵可以被**无库单测**完整覆盖 ★
//	⇒ 判定与执行分离 ⇒ 改判定不会动事务边界。
//
// 判定顺序（与生产路径一致）：
//  1. 全局开关未启用 ⇒ 回落（switch_off）
//  2. 观测模式 ⇒ 回落（observe_only）
//  3. 白名单非空且不含本租户 ⇒ 回落（not_whitelisted）
//  4. 其余 ⇒ 走三级扣减
//
// ★ 组织黑名单**不在本函数内**（★ 它需要 orgID ⇒ 需要查库 ★）⇒
//
//	它的判定在事务外单独做（见 DeductCreditsThreeTier 的「组织黑名单闸」）。
func decideThreeTierRoute(sw threeTierSwitchState, tenantID string) threeTierRouteResult {
	if !sw.Enabled {
		return threeTierRouteResult{Reason: threeTierFallbackSwitchOff}
	}
	if sw.ObserveOnly {
		return threeTierRouteResult{Reason: threeTierFallbackObserveOnly}
	}
	if len(sw.Whitelist) > 0 {
		found := false
		for _, t := range sw.Whitelist {
			if t == tenantID {
				found = true
				break
			}
		}
		if !found {
			return threeTierRouteResult{Reason: threeTierFallbackNotWhitelisted}
		}
	}
	return threeTierRouteResult{ThreeTier: true}
}

// Record the billing identity even when a child wallet is unprovisioned.
// Preserve pricing values as raw JSON to avoid rounding or replacing them.
func withSettlementScope(detail []byte, orgID, userID int) []byte {
	if orgID <= 0 && userID <= 0 {
		return detail
	}
	fields := make(map[string]json.RawMessage)
	if len(detail) > 0 && (json.Unmarshal(detail, &fields) != nil || fields == nil) {
		return detail
	}
	if orgID > 0 {
		fields["org_id"] = json.RawMessage(fmt.Sprintf("%d", orgID))
	}
	if userID > 0 {
		fields["settlement_user_id"] = json.RawMessage(fmt.Sprintf("%d", userID))
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return detail
	}
	return out
}

// threeTierCreditsRecorder 汇总「本笔实际扣了哪几层」。
//
// ★ 存在的理由：credits 计量必须在**事务提交之后**才上报 ——
//
//	Prometheus counter 不可回退，若在事务内上报、而事务随后回滚
//	（org/user 层失败、或 Commit 失败）⇒ 指标虚高而账上没扣
//	（2026-12-18 审计轮 P2-2）。
type threeTierCreditsRecorder struct {
	tenant bool
	org    bool
	user   bool
}

// threeTierDeductionResult 把「本笔实际扣了哪几层」映射为
// maas_three_tier_deduction_total 的 result 标签（R-L463-4，2026-12-23 L466）。
//
//   - success  = 三层齐全（tenant + org + user 均已扣减并提交）
//   - degraded = 事务提交但未三层齐全（组织/用户钱包缺失、resolve 失败等；
//     缺失原因见 maas_three_tier_degradation_total 的 reason）
func threeTierDeductionResult(rec *threeTierCreditsRecorder) string {
	if rec != nil && rec.tenant && rec.org && rec.user {
		return "success"
	}
	return "degraded"
}

// deductThreeTier 在【调用方给定的事务】里做三级钱包扣费。
//
// ★ ★★ **★ 为什么要有这个【内部】入口】★★：
//
//	★ 公共接口 `DeductCreditsThreeTier` 自己开事务、★ 而测试要【在同一个事务里】观察
//	  「组织/用户钱包被扣了没有」与「回滚之后有没有复原」⇒ ★ ⇒ **必须能拿到【事务内】那一步** ★
//	★ ⇒ ★ ⇒ **⇒ 所以把【事务内的那几步】抽成本函数、★ 公共接口调它 ★** ★★
//
// ★ ★★ **★ 而【幂等性检查【不在】这里】★★（★ 与公共接口一致 ★）★★：
//
//	★ 幂等检查要开【事务级 advisory lock】、★ 而它的语义属于【整笔扣费】⇒ ★ ⇒
//	★ ⇒ ★ 留在公共接口那一层（★ 而测试里也明说了这一点 ★）★★
//
// ★ ★★ **★ 而【降级策略】★★：
//
//	★ · 组织钱包**不存在** ⇒ ★ **优雅降级**（★ 跳过组织层、★ 记 Warn、★ **不失败** ★）★★
//	★ · 组织钱包存在但真 DB 错 ⇒ ★ **整体回滚**（★ 返回 error ★）★★
//	★ · 用户钱包**不存在** ⇒ ★ **优雅降级**（★ 跳过用户层、★ 记 Warn、★ **不失败** ★）★★
//	★ · 用户钱包存在但扣不动 ⇒ ★ **整体回滚**（★ 返回 error ★）★★
//
// ★ ★★ **★ 而【返回值的含义】★★：★ 是【本次请求的扣减额度】（★ 不是各层之和 ★）⇒ ★ ⇒
//
//	★ 公共接口与测试都按它断言（★ `assert.Equal(t, credits, deducted)` ★）★★
func (s *Service) deductThreeTier(
	ctx context.Context,
	tx pgx.Tx,
	tenantID string,
	orgID, userID int,
	ownerUser, requestID string,
	credits int64,
	detail []byte,
	rec *threeTierCreditsRecorder,
) (int64, error) {
	// ═════════════════════════════════════════════════════════════
	// 步骤1：扣减租户钱包（现有逻辑）
	// ═════════════════════════════════════════════════════════════

	debit, err := s.deductTenantWalletInTx(ctx, tx, tenantID, ownerUser, requestID, credits, withSettlementScope(detail, orgID, userID))
	if err != nil {
		return 0, fmt.Errorf("deduct tenant wallet: %w", err)
	}
	slog.Info("tenant wallet deducted",
		"tenant_id", tenantID,
		"total_credits", credits,
		"subscription_consumed", debit.subscription,
		"granted_consumed", debit.granted,
		"purchased_consumed", debit.purchased)
	if rec != nil {
		rec.tenant = true
	}

	// ═════════════════════════════════════════════════════════════
	// 步骤2：扣减组织钱包（新增）
	// ═════════════════════════════════════════════════════════════

	if orgID > 0 {
		orgBalance, err := s.deductOrgWallet(ctx, tx, orgID, credits)
		if errors.Is(err, pgx.ErrNoRows) {
			// 组织钱包不存在：优雅降级（跳过组织层，租户层已扣）。
			// 与预检口径「钱包行不存在 = 该层不限额」对齐；避免历史租户
			// 因缺 org_credit_wallets 行导致整笔扣费回滚（漏扣租户层）。
			slog.Warn("org wallet not found, skip org-level deduction (graceful degradation)",
				"tenant_id", tenantID, "org_id", orgID, "credits", credits)
			// ★ 2026-12-22（L462）：补指标 —— 此前只有 slog ⇒ 组织层没扣不可观测。
			recordThreeTierDegradation(tenantID, "no_org_wallet")
		} else if err != nil {
			// 组织钱包扣费失败（真 DB 错误）：整体回滚（通过返回 error）
			return 0, fmt.Errorf("deduct org wallet (org_id=%d): %w", orgID, err)
		} else {

			// 写组织级 ledger
			if err := s.writeLedgerWithBalanceDetail(ctx, tx, tenantID, "consume", -credits,
				orgBalance, "org_wallet", "request", requestID, fmt.Sprintf("org_id:%d", orgID), ownerUser, 0, nil); err != nil {
				return 0, fmt.Errorf("write org ledger: %w", err)
			}

			slog.Info("org wallet deducted",
				"org_id", orgID,
				"credits", credits,
				"balance_after", orgBalance)
			if rec != nil {
				rec.org = true
			}
		}
	} else {
		// ★ R-L463-2（2026-12-23）：orgID=0 可来自「用户存在但无组织且租户无默认
		//   组织」⇒ 只跳过组织层，用户层仍按 userID 扣减。
		// ★ 不在这里记指标：生产路径上「orgID=0」只来自 resolve 失败，而那一支
		//   已在 DeductCreditsThreeTier 里记了 resolve_failed ⇒ 这里再记会重复计数。
		slog.Warn("org wallet skipped (org_id=0, should not happen with default org mechanism)",
			"tenant_id", tenantID,
			"owner_user", ownerUser)
	}

	// ═════════════════════════════════════════════════════════════
	// 步骤3：扣减用户钱包（新增）
	// ═════════════════════════════════════════════════════════════

	if userID > 0 {
		userBalance, err := s.deductUserWallet(ctx, tx, userID, credits)
		if errors.Is(err, pgx.ErrNoRows) {
			// 用户钱包不存在：已在 deductUserWallet 中记录 Warn，这里跳过写 ledger
			// 不返回错误，优雅降级
			// ★ 2026-12-22（L462）：补指标 —— 此前只有 slog ⇒ 用户层没扣不可观测。
			recordThreeTierDegradation(tenantID, "no_user_wallet")
		} else if err == nil {
			// 用户钱包扣费成功：写 ledger
			if err := s.writeLedgerWithBalanceDetail(ctx, tx, tenantID, "consume", -credits,
				userBalance, "user_wallet", "request", requestID, fmt.Sprintf("user_id:%d", userID), ownerUser, 0, withSettlementScope(nil, orgID, userID)); err != nil {
				return 0, fmt.Errorf("write user ledger: %w", err)
			}

			slog.Info("user wallet deducted",
				"user_id", userID,
				"credits", credits,
				"balance_after", userBalance)
			if rec != nil {
				rec.user = true
			}
		} else {
			// 真正的数据库错误（非钱包不存在）
			return 0, fmt.Errorf("deduct user wallet (user_id=%d): %w", userID, err)
		}
	} else {
		// 理论上不应该发生（resolveUserOrgWithDefault 保证）
		// ★ 同上：不记指标（生产路径已由 resolve_failed 覆盖）。
		slog.Warn("user wallet skipped (user_id=0, user not resolved)",
			"tenant_id", tenantID,
			"owner_user", ownerUser)
	}

	return credits, nil
}

// ═════════════════════════════════════════════════════════════
// 辅助方法：用于测试和调试
// ═════════════════════════════════════════════════════════════

// GetOrgBalance 获取组织钱包余额（测试用）
func (s *Service) GetOrgBalance(ctx context.Context, orgID int) (int64, error) {
	var balance int64
	err := s.pool.QueryRow(ctx, `
		SELECT balance_credits FROM org_credit_wallets WHERE org_id = $1
	`, orgID).Scan(&balance)

	if err == pgx.ErrNoRows {
		return 0, fmt.Errorf("org wallet not found: org_id=%d", orgID)
	}

	return balance, err
}

// GetUserBalance 获取用户钱包余额（测试用）
func (s *Service) GetUserBalance(ctx context.Context, userID int) (int64, error) {
	var balance int64
	err := s.pool.QueryRow(ctx, `
		SELECT balance_credits FROM user_credit_wallets WHERE user_id = $1
	`, userID).Scan(&balance)

	if err == pgx.ErrNoRows {
		return 0, fmt.Errorf("user wallet not found: user_id=%d", userID)
	}

	return balance, err
}
