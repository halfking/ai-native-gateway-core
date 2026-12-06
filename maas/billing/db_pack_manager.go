package billing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DBPackManager 数据库增值包管理器（2026-11-29 接线包 A-3，12h 审计 §三.A）。
//
// 缺陷根修：原 AdminAPI.PurchasePack 先 INSERT booster_packs 再 AddPack 进
// InMemoryPackManager，无事务绑定；ListPacks/扣减走内存 ⇒ 进程重启全部增值包
// 消失、fallback 按量重扣已预付费客户（split-brain）。DBPackManager 让
// PackManager 的五个方法全部以 booster_packs 表为权威源：
//   - 多实例共享同一份库存（扣减在 SQL 层原子）
//   - 重启不丢账
//   - PurchasePack 的 DB 插入与 AddPack 不再是两本账
//
// 扣减用单条 UPDATE ... WHERE id IN (...) 循环行的方式按策略顺序逐包原子
// 扣减：每包一条 `UPDATE booster_packs SET remaining_amount = remaining_amount - $d
// WHERE pack_id=$id AND remaining_amount >= $d`。
//
// ★ 而【★ RowsAffected=0 之后怎么办 ★】★：★ 守卫失配有两种成因 ——
// ★ ① 该包**确实已被扣空**（余额为 0）★；★ ② 该包的**快照余额已被并发者抢走
// 一部分**、★ 而**尾款还在**（★ 余额 > 0、★ 但 < 本次要扣的额度 ★）★
// ★ ⇒ ⇒ **原实现把两种成因一律当成 ①**（★ 直接 `continue` 换下一包 ★）★
// ★ ⇒ ⇒ 而【★ ② 这一族会让该包的尾款被整段跳过、★ 且全仓再无别处会去扣它 ★】
// ★ ⇒ ⇒ **稀缺库存永远扣不干净** ★（★ L166 那笔 `f020403abb` 与本实现同笔
// ★ 写下的断言「scarce stock fully consumed by racing workers」正是为此 ★）★
// ★ ⇒ ⇒ **本轮改成**：★ 失配时**重读该包的实际余额**、★ 并以**更小额度重试**
// ★ （★ UPDATE 仍带 `remaining_amount >= $1` 守卫 ⇒ ⇒ **超卖的不变量没被放松** ★）
//
// InMemoryPackManager 保留为测试替身（记忆档语义不变）。
type DBPackManager struct {
	pool *pgxpool.Pool
}

// NewDBPackManager 创建数据库增值包管理器
func NewDBPackManager(pool *pgxpool.Pool) *DBPackManager {
	return &DBPackManager{pool: pool}
}

// GetPacks 获取租户的有效增值包（active 且有余额，过期时间未到）。
func (m *DBPackManager) GetPacks(ctx context.Context, tenantID string) ([]*Pack, error) {
	rows, err := m.pool.Query(ctx, `
		SELECT pack_id, tenant_id, pack_type, quota_amount, remaining_amount,
		       price_cents, currency, purchased_at, expires_at, status
		FROM booster_packs
		WHERE tenant_id = $1
		  AND status = 'active'
		  AND remaining_amount > 0
		  AND (expires_at IS NULL OR expires_at > now())
		ORDER BY purchased_at ASC
	`, tenantID)
	if err != nil {
		return nil, fmt.Errorf("query packs: %w", err)
	}
	defer rows.Close()

	var packs []*Pack
	for rows.Next() {
		p := &Pack{}
		if err := rows.Scan(&p.PackID, &p.TenantID, &p.PackType, &p.QuotaAmount,
			&p.RemainingAmount, &p.PriceCents, &p.Currency, &p.PurchasedAt,
			&p.ExpiresAt, &p.Status); err != nil {
			return nil, fmt.Errorf("scan pack: %w", err)
		}
		packs = append(packs, p)
	}
	return packs, rows.Err()
}

// packDeductStore 是「扣减核心」所需的最小 DB 能力面。
//
// ★ 【为什么把它抽出来 ★】★★：★ 扣减的并发语义（★ 失配 → 重读实际余额 →
// 以更小额度重试 ★）是本轮要修的那道缺陷的核心、★ 而它的正确性**必须在无库
// 环境也有牙** ★ ⇒ ⇒ 单靠真库门不够（★ 真库门在无 DSN 时**静默 SKIP** ⇒
// ★ 「折叠掉的 SKIP 与通过无法区分」⇒ ★ 那正是本仓反复登记的那个病 ★）★
// ★ ⇒ ⇒ 所以把扣减核心接到这两个方法上、★ 就能用 fake store 在纯单测里逐条
// 判它 ★ ｜｜★★ ★ 【*pgxpool.Pool 天然满足本接口】★★：★ Exec 返回
// (pgconn.CommandTag, error)、★ QueryRow 返回 pgx.Row ★ ⇒ ⇒ **生产路径零
// 适配层** ★ ｜｜★★ ★ 【刻意不包含的能力】★★：★ GetPacks 用的 Query（返回
// 多行 pgx.Rows）**不在本接口里** ★ ⇒ ⇒ 因为扣减核心只吃「已取好的包快照」★
type packDeductStore interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// packDeductSQL 扣减语句：守卫 remaining_amount >= $1 ⇒ 并发下不会超卖。
// ★ 而【★ 失配时【重试】用的仍是这一条 ★】★ ⇒ ⇒ **重试不放松任何守卫** ★
const packDeductSQL = `
	UPDATE booster_packs
	SET remaining_amount = remaining_amount - $1,
	    status = CASE WHEN remaining_amount - $1 <= 0 THEN 'depleted' ELSE status END,
	    updated_at = now()
	WHERE pack_id = $2
	  AND status = 'active'
	  AND remaining_amount >= $1
`

// packReadRemainingSQL 重读该包实际余额：只看「仍 active」的包 ⇒
// 已 depleted／expired 的包读出来是 0 行（★ 与「余额为 0」同义 ★）。
const packReadRemainingSQL = `
	SELECT remaining_amount FROM booster_packs
	WHERE pack_id = $1 AND status = 'active'
`

// DeductFromPacks 按策略顺序逐包原子扣减。
//
// 并发安全：每包的 UPDATE 带 remaining_amount >= deduct 守卫。
// ★ 而【★ RowsAffected=0（★ 守卫失配 ★）★★：★ **不是**「该包已被扣空」⇒
// ★ 转下一包、★ 而是**重读该包的实际余额**并**以更小额度重试** ★（★ 见
// ★ deductOnePack ★）★ ⇒ ⇒ **该包的尾款会被吃掉**、★ 而不会整段留在包里
// ★ ⇒ ⇒ **稀缺库存能被抢干净** ★（★ L166 `f020403abb` 的既有断言 ★）★
//
// 已扣的包若因此耗尽顺带置 depleted。幂等性**不在本层**（调用方持幂等键，
// 见 A-2 的 SettleConsumption 契约）。
func (m *DBPackManager) DeductFromPacks(ctx context.Context, tenantID string, amount int64, strategy string) (int64, int64, error) {
	if amount <= 0 {
		return 0, amount, fmt.Errorf("amount must be positive, got: %d", amount)
	}

	packs, err := m.GetPacks(ctx, tenantID)
	if err != nil {
		return 0, amount, err
	}
	if len(packs) == 0 {
		return 0, amount, nil
	}

	sortPacksByStrategy(packs, strategy)

	return deductFromPacksCore(ctx, m.pool, packs, amount)
}

// deductFromPacksCore 是 DeductFromPacks 的扣减核心（★ 不含「取包」与「排序」
// ★）—— 把它单独立出来是为了**能用 fake store 在无库环境逐条判并发语义**。
//
// ★ 【算术口径与原实现逐字一致】★★：★ 逐包、★ 按快照余额截断（★ deduct =
// ★ min(remaining, 快照余额) ★）、★ 扣减量从 remaining 里减、★ 返回
// （已扣减, 未扣减）★ ⇒ ⇒ **deducted + remaining ≡ amount 的恒等式不变** ★
// ⇒ ⇒ 调用方 SettleConsumption 的 fallback 语义不受影响 ★
func deductFromPacksCore(ctx context.Context, store packDeductStore, packs []*Pack, amount int64) (int64, int64, error) {
	totalDeducted := int64(0)
	remaining := amount

	for _, pack := range packs {
		if remaining <= 0 {
			break
		}
		deduct := remaining
		if deduct > pack.RemainingAmount {
			deduct = pack.RemainingAmount
		}

		got, err := deductOnePack(ctx, store, pack.PackID, deduct)
		if err != nil {
			return totalDeducted, remaining, err
		}
		if got <= 0 {
			// 该包已扣不出（余额被抢空／状态变化）⇒ 换下一包
			continue
		}

		totalDeducted += got
		remaining -= got
	}

	return totalDeducted, remaining, nil
}

// deductOnePack 从单个增值包扣减 requested，返回实际扣减量（★ 0 = 该包已扣不出 ★）。
//
// ★ 【★ 本轮修的那道缺陷就在这里 ★】★★★：★ 并发下当该包的**快照余额**已被
// 别的 worker 抢走一部分时、★ UPDATE 的 `remaining_amount >= $1` 守卫会**失配**
// （★ RowsAffected = 0 ★）★ ⇒ ⇒ 原实现直接换下一包 ⇒ ⇒ **该包剩下的尾款被
// 整段跳过** ★ ⇒ ⇒ 而**全仓再无别处会去扣它** ⇒ ⇒ **稀缺库存永远扣不干净** ★
// ★ ｜｜★★ ★ 【修法（★ 台账登记的口径 ★）】★★：★ 失配时**重读该包的实际余额**、
// ★ 并以**更小额度重试** ★（★ UPDATE 仍带 `remaining_amount >= $1` 守卫 ⇒ ⇒
// ★ **超卖的不变量没有被放松** ★）★ ｜｜★★ ★ **三条安全不变量（★ 逐条可复算 ★）**：
// ★ ① **不超卖** —— 每次成功扣减的额度都 ≤ 该次 UPDATE 守卫校验过的实际余额 ★
// ★ ② **余额不负** —— 表上的 `CHECK (remaining_amount >= 0)` 继续兜底 ★
// ★ ③ **deducted + left ≤ stock** —— 每次扣减都从同一份库存里扣 ⇒ ⇒ 扣减总和
// ★ 永远 ≤ 初始库存 ★
//
// ★ 【★ 为什么不会自旋 ★】★★★：★ 重试额度**严格小于**上一次（★ 见
// ★ nextDeductAfterMiss ★）★ ⇒ ⇒ 每轮重试都是更小的正整数 ⇒ ⇒ **循环必然
// 终止** ★ ｜｜★★ ★ 【★ 而【★ 「扣不到就换下一包」这个语义还在 ★】★：★ 真正
// 扣不出的包（★ 余额为 0／状态变了 ★）依然会让位给下一个包 ★ ⇒ ⇒ **扣减的
// 策略顺序语义没变** ★
func deductOnePack(ctx context.Context, store packDeductStore, packID int64, requested int64) (int64, error) {
	if requested <= 0 {
		return 0, nil
	}
	amount := requested
	for {
		tag, err := store.Exec(ctx, packDeductSQL, amount, packID)
		if err != nil {
			return 0, fmt.Errorf("deduct pack %d: %w", packID, err)
		}
		if tag.RowsAffected() > 0 {
			return amount, nil
		}

		// 守卫失配 ⇒ 重读该包的实际余额（★ 并发者可能只抢走了一部分 ★）
		observed, err := readPackRemaining(ctx, store, packID)
		if err != nil {
			return 0, fmt.Errorf("re-read pack %d: %w", packID, err)
		}
		next := nextDeductAfterMiss(amount, observed)
		if next <= 0 {
			return 0, nil
		}
		amount = next
	}
}

// nextDeductAfterMiss 给出「守卫失配之后」的下一次扣减额度。
//
// ★ 三档口径（★ 台账登记的修法 ★）★：
//   - observed <= 0         ⇒ 该包已无可用余额（★ 被抢空／已 depleted／已 expired ★）
//                            ⇒ **换下一包**（★ 返回 0 ★）
//   - observed >= requested ⇒ 这次失配**不是**「余额被抢」造成的（★ 多半是状态
//                            变了 ★）⇒ ⇒ **不重试**（★ 返回 0 ★）
//   - 否则                   ⇒ 以 observed 为**更小额度**重试 ★
//
// ★ 【★ 为什么必须有第二档 ★】★★★：★ 它保证**每次重试的额度都严格小于上一次**
// ★ ⇒ ⇒ 循环必然终止（★ 不会自旋 ★）★ ｜｜★★ ★ 而【observed >= requested 却
// 仍去重试】会**永远失配**（★ 余额没被抢、★ 状态又没变 ⇒ ⇒ 重试多少次都是 0 行 ★）
// ★ ⇒ ⇒ 那一档必须**放弃这个包**、而不是重试 ★
func nextDeductAfterMiss(requested, observed int64) int64 {
	if observed <= 0 {
		return 0
	}
	if observed >= requested {
		return 0
	}
	return observed
}

// readPackRemaining 重读单个包的当前可用余额（★ 只看 still active 的包 ★）。
// 包已 depleted／expired ⇒ 0 行 ⇒ 读成 0（★ 与「余额为 0」同义 ★）。
func readPackRemaining(ctx context.Context, store packDeductStore, packID int64) (int64, error) {
	var observed int64
	err := store.QueryRow(ctx, packReadRemainingSQL, packID).Scan(&observed)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	return observed, nil
}

// PreviewDeduction 预演扣减（只读）：与 DeductFromPacks 同一排序与算术，
// 不产生任何 UPDATE（A-2：Calculate 的只读数据源）。
func (m *DBPackManager) PreviewDeduction(ctx context.Context, tenantID string, amount int64, strategy string) (int64, int64, error) {
	packs, err := m.GetPacks(ctx, tenantID)
	if err != nil {
		return 0, amount, err
	}
	if len(packs) == 0 {
		return 0, amount, nil
	}

	sortPacksByStrategy(packs, strategy)

	wouldDeduct := int64(0)
	remaining := amount
	for _, pack := range packs {
		if remaining <= 0 {
			break
		}
		deduct := remaining
		if deduct > pack.RemainingAmount {
			deduct = pack.RemainingAmount
		}
		wouldDeduct += deduct
		remaining -= deduct
	}
	return wouldDeduct, remaining, nil
}

// GetTotalRemaining 获取租户有效增值包的剩余总量
func (m *DBPackManager) GetTotalRemaining(ctx context.Context, tenantID string) (int64, error) {
	var total int64
	err := m.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(remaining_amount), 0)
		FROM booster_packs
		WHERE tenant_id = $1
		  AND status = 'active'
		  AND remaining_amount > 0
		  AND (expires_at IS NULL OR expires_at > now())
	`, tenantID).Scan(&total)
	if err != nil {
		return 0, fmt.Errorf("sum remaining: %w", err)
	}
	return total, nil
}

// AddPack 购买新增值包（INSERT；pack_id 由 bigserial 生成回填）
func (m *DBPackManager) AddPack(ctx context.Context, pack *Pack) error {
	if pack == nil {
		return fmt.Errorf("pack cannot be nil")
	}
	if pack.PurchasedAt.IsZero() {
		pack.PurchasedAt = time.Now()
	}
	if pack.Status == "" {
		pack.Status = "active"
	}

	var expiresAt *time.Time
	if pack.ExpiresAt != nil && !pack.ExpiresAt.IsZero() {
		expiresAt = pack.ExpiresAt
	}

	err := m.pool.QueryRow(ctx, `
		INSERT INTO booster_packs (
			tenant_id, pack_type, quota_amount, remaining_amount,
			price_cents, currency, purchased_at, expires_at, status
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING pack_id
	`, pack.TenantID, pack.PackType, pack.QuotaAmount, pack.RemainingAmount,
		pack.PriceCents, pack.Currency, pack.PurchasedAt, expiresAt, pack.Status,
	).Scan(&pack.PackID)
	if err != nil {
		return fmt.Errorf("insert pack: %w", err)
	}
	return nil
}

// ExpirePacks 把已过期且仍 active 的增值包置 expired（幂等）
func (m *DBPackManager) ExpirePacks(ctx context.Context, tenantID string) error {
	_, err := m.pool.Exec(ctx, `
		UPDATE booster_packs
		SET status = 'expired', updated_at = now()
		WHERE tenant_id = $1
		  AND status = 'active'
		  AND expires_at IS NOT NULL
		  AND expires_at <= now()
	`, tenantID)
	if err != nil {
		return fmt.Errorf("expire packs: %w", err)
	}
	return nil
}

// sortPacksByStrategy 按 fifo（购买时间升序）/ expire_first（过期时间升序，
// 无过期时间在后）排序——与 InMemoryPackManager.sortPacks 同一语义。
func sortPacksByStrategy(packs []*Pack, strategy string) {
	switch strategy {
	case "expire_first":
		for i := 1; i < len(packs); i++ {
			for j := i; j > 0; j-- {
				if packExpiresBefore(packs[j], packs[j-1]) {
					packs[j], packs[j-1] = packs[j-1], packs[j]
				} else {
					break
				}
			}
		}
	default: // fifo（含空策略缺省）
		for i := 1; i < len(packs); i++ {
			for j := i; j > 0; j-- {
				if packs[j].PurchasedAt.Before(packs[j-1].PurchasedAt) {
					packs[j], packs[j-1] = packs[j-1], packs[j]
				} else {
					break
				}
			}
		}
	}
}

func packExpiresBefore(a, b *Pack) bool {
	if a.ExpiresAt == nil {
		return false
	}
	if b.ExpiresAt == nil {
		return true
	}
	return a.ExpiresAt.Before(*b.ExpiresAt)
}
