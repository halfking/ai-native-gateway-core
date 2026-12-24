package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
)

// wallet_ledger.go —— 组织/用户钱包余额变动写台账流水（2026-12-23）。
//
// 背景：PATCH /api/admin/orgs/{id}/wallet 与 PATCH /api/users/{id}/wallet
// 此前直接 UPDATE balance_credits，不写 credit_ledger_hot ⇒ 台账里只有扣减
// 没有充值/调整，无法回答「期初 + 充值 − 消耗 + 调整 = 期末」。
//
// 口径：
//   - 余额增加（delta > 0）⇒ entry_type='topup'
//   - 余额减少（delta < 0）⇒ entry_type='adjust'（金额为负）
//   - pool='org_wallet' / 'user_wallet'；note='org_id:<id>' / 'user_id:<id>'
//     （与三级扣减流水同前缀，供台账按作用域过滤）
//   - ref_type='wallet_patch'，ref_id=操作者用户名（可空）
//   - detail 记录 before/after/delta/operator，便于审计
//   - 余额未变化（delta=0）不写流水
//   - 余额更新与流水写入在同一事务内（流水写入失败则回滚余额）

func walletLedgerEntryType(delta int64) string {
	if delta < 0 {
		return "adjust"
	}
	return "topup"
}

func walletOperator(r *http.Request) string {
	if r == nil {
		return ""
	}
	if ac := GetAuthContext(r); ac != nil {
		return ac.Username
	}
	return ""
}

// ★ 2026-12-24 12h 修订审计 FIX-7（★ P1：并发写 ⇒ 台账增量 ≠ 钱包实际变动 ★）：
//
//	旧实现：① 旧余额在**事务外**单条 SELECT 读；② 事务内 UPDATE **无条件**
//	（无 WHERE balance_credits = $old、无 FOR UPDATE）⇒ 两个并发 PATCH 都读到
//	同一个 old ⇒ 台账各记一笔增量（合计 +700），而钱包实际只落到最后一次
//	（+500）⇒ 组织/用户级台账的期初/期末随之偏 200，差额被 other_total 吸收。
//
//	现改为：**旧余额在事务内用 SELECT ... FOR UPDATE 读**（拿到行锁，且读到的
//	就是本次 UPDATE 真正覆盖的那个值）＋ UPDATE 带乐观条件
//	（WHERE balance_credits = $old）⇒ 命中 0 行即判并发冲突 ⇒ 调用侧回 409。
var errWalletBalanceConflict = errors.New("wallet balance changed concurrently")

// applyOrgWalletBalanceChange 在**同一事务**内完成：读旧余额（加锁）→ 写新余额
// → 写台账流水。旧余额由函数内加锁读取，调用方不再预读。
func (h *Handler) applyOrgWalletBalanceChange(ctx context.Context, orgID int, newBalance int64, operator string) error {
	tx, err := h.policyDB().Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var tenantID string
	if err := tx.QueryRow(ctx, `SELECT tenant_id FROM organizations WHERE id = $1`, orgID).Scan(&tenantID); err != nil {
		return err
	}
	var oldBalance int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(balance_credits, 0) FROM org_credit_wallets WHERE org_id = $1 FOR UPDATE`, orgID).Scan(&oldBalance); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		oldBalance = 0
	}
	tag, err := tx.Exec(ctx, `UPDATE org_credit_wallets SET balance_credits = $2, updated_at = now() WHERE org_id = $1 AND balance_credits = $3`, orgID, newBalance, oldBalance)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errWalletBalanceConflict
	}
	if delta := newBalance - oldBalance; delta != 0 {
		if err := insertWalletLedgerEntry(ctx, tx, tenantID, "org_wallet", "org_id:"+strconv.Itoa(orgID), int64(orgID), oldBalance, newBalance, operator, "org"); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// applyUserWalletBalanceChange 是 applyOrgWalletBalanceChange 的 user 面同款
// （旧余额同样在事务内加锁读，UPDATE 带乐观条件）。
func (h *Handler) applyUserWalletBalanceChange(ctx context.Context, userID int, newBalance int64, operator string) error {
	tx, err := h.policyDB().Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var tenantID string
	if err := tx.QueryRow(ctx, `SELECT tenant_id FROM users WHERE id = $1`, userID).Scan(&tenantID); err != nil {
		return err
	}
	var oldBalance int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(balance_credits, 0) FROM user_credit_wallets WHERE user_id = $1 FOR UPDATE`, userID).Scan(&oldBalance); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		oldBalance = 0
	}
	tag, err := tx.Exec(ctx, `UPDATE user_credit_wallets SET balance_credits = $2, updated_at = now() WHERE user_id = $1 AND balance_credits = $3`, userID, newBalance, oldBalance)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errWalletBalanceConflict
	}
	if delta := newBalance - oldBalance; delta != 0 {
		if err := insertWalletLedgerEntry(ctx, tx, tenantID, "user_wallet", "user_id:"+strconv.Itoa(userID), int64(userID), oldBalance, newBalance, operator, "user"); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func insertWalletLedgerEntry(ctx context.Context, tx pgx.Tx, tenantID, pool, note string, targetID, oldBalance, newBalance int64, operator, scope string) error {
	delta := newBalance - oldBalance
	var refID *string
	if operator != "" {
		o := operator
		refID = &o
	}
	detail, err := json.Marshal(map[string]any{
		"source":    "admin_wallet_patch",
		"scope":     scope,
		"target_id": targetID,
		"before":    oldBalance,
		"after":     newBalance,
		"delta":     delta,
		"operator":  operator,
	})
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO credit_ledger_hot (tenant_id, entry_type, amount, balance_after, pool, ref_type, ref_id, note, detail)
		VALUES ($1, $2, $3, $4, $5, 'wallet_patch', $6, $7, $8::jsonb)
	`, tenantID, walletLedgerEntryType(delta), delta, newBalance, pool, refID, note, string(detail))
	return err
}
