package billing

import (
	"context"
	"fmt"
	"time"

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
// WHERE pack_id=$id AND remaining_amount >= $d`，RowsAffected=0 ⇒ 该包并发下
// 已被他人扣空，按策略取下一包——无锁实现的多写者安全。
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

// DeductFromPacks 按策略顺序逐包原子扣减。
//
// 并发安全：每包的 UPDATE 带 remaining_amount >= deduct 守卫，
// RowsAffected=0 表示该包在并发下已被扣空 ⇒ 转下一包。已扣的包若因此耗尽
// 顺带置 depleted。幂等性**不在本层**（调用方持幂等键，见 A-2 的
// SettleConsumption 契约）。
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

		tag, err := m.pool.Exec(ctx, `
			UPDATE booster_packs
			SET remaining_amount = remaining_amount - $1,
			    status = CASE WHEN remaining_amount - $1 <= 0 THEN 'depleted' ELSE status END,
			    updated_at = now()
			WHERE pack_id = $2
			  AND status = 'active'
			  AND remaining_amount >= $1
		`, deduct, pack.PackID)
		if err != nil {
			return totalDeducted, remaining, fmt.Errorf("deduct pack %d: %w", pack.PackID, err)
		}
		if tag.RowsAffected() == 0 {
			// 并发下该包已被扣空或状态变化 ⇒ 换下一包
			continue
		}

		totalDeducted += deduct
		remaining -= deduct
	}

	return totalDeducted, remaining, nil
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
