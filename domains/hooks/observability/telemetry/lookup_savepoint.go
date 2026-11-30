package telemetry

// lookup_savepoint.go — outbox 尽力而为读面的 savepoint 真降级（W-3 残余面收口）。
//
// 2026-11-30 审计轮（W-3 第二处实证）：buildRequestCompletedEvent 事务里的
// lookupProviderName / lookupTurnNumber 是「尽力而为」语义（失败 → 降级值
// "unknown"/1，注释自称 Non-fatal），但它们直接跑在**事务主体**上——第一次
// 查询一旦失败（瞬时 DB 故障、providers 行硬删、语句错误），整个事务进入
// aborted 状态（25P02），此后：
//   - 同事务的 lookupTurnNumber 再查 → 25P02 → 也降级 1（「降级值」实际是
//     被中止状态逼出来的假值，不是真实语义的降级）；
//   - 后续 insertRequestCompletedEvent → 25P02 → return err → 整个事务回滚
//     ⇒ 前面已成功执行的 UPDATE usage_ledger / UPDATE api_keys /
//     insertSessionOpenedEvent 全部陪葬；
//   - entry 落磁盘 fallback 等待重放——瞬时故障可自愈，但平白多一次完整
//     回滚 + 磁盘往返 + 重放延迟。
//
// 「Non-fatal fallback」的承诺在事务主体上不成立：pgx/PG 里被中止事务内的
// 任何后续语句都必然 25P02（SQLSTATE 25P02 InFailedSqlTransaction），降级值
// 是假的。与 domains/reportrollup/modelnames.go 的 resolveModelRawNamesSafe
// 同范式同口径：把尽力而为的读面包进 savepoint（pgx.Tx.Begin 即 SAVEPOINT），
// 失败 ROLLBACK TO SAVEPOINT 后外层事务存活，降级是真的——后续写照常提交。
//
// lookupTurnNumber 有读己之写依赖（要数到本事务刚插入的行）⇒ 不能移出事务；
// savepoint 是保持该依赖同时让降级为真的唯一修法。

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// queryInSavepoint 在事务内以 savepoint 执行一次尽力而为的查询。
//
// 行为：
//   - q 是真正的 pgx.Tx ⇒ 开 savepoint 跑 fn；fn 成功 ⇒ RELEASE（Commit）；
//     fn 失败 ⇒ ROLLBACK TO SAVEPOINT（Rollback）后返回 fn 的 error——
//     外层事务保持可用，调用方可以安全地继续降级或继续写。
//   - q 不是事务（pool、裸连接）⇒ 无 aborted 状态可保护，直接执行。
//
// fn 返回的 error 原样上抛（本 helper 不吞错）；「失败 → 降级值」的取舍
// 归调用方——与 reportrollup 的 resolveModelRawNamesSafe 同一分工。
func queryInSavepoint(ctx context.Context, q execQuerier, fn func(ctx context.Context, q execQuerier) error) error {
	tx, ok := q.(pgx.Tx)
	if !ok {
		return fn(ctx, q)
	}
	nested, err := tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin lookup savepoint: %w", err)
	}
	if err := fn(ctx, nested); err != nil {
		// ROLLBACK TO SAVEPOINT 清除中止状态；外层事务存活，降级为真。
		_ = nested.Rollback(ctx)
		return err
	}
	if err := nested.Commit(ctx); err != nil {
		_ = nested.Rollback(ctx)
		return fmt.Errorf("release lookup savepoint: %w", err)
	}
	return nil
}
