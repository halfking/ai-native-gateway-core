// Package admin — admin 聚合读面 rows 迭代错误分类（R35-N1）
//
// R35-N1 同族扫描发现：聚合读面大量 `for rows.Next()` 循环存在两类静默
// 吞错——①循环内 rows.Scan 失败 `continue` 跳行无任何服务端痕迹；②循环
// 结束后不检查 rows.Err()，迭代中断（连接断开/服务端错误）时静默返回
// 200 截断列表。R33/R35 已给 session-analytics 族装上查询侧 42P01 分类门
// （writeAnalyticsQueryErr / writeAnalyticsDetailErr），本文件把同样的
// 分类语义扩展到 rows 迭代侧，供聚合读面端点复用。
package admin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"
)

// writeAggRowsErr 分类聚合 rows 迭代错误（rows.Err() 产物）：
// 42P01 → 503 + analytics_view_missing（缺视图是可修复的环境态，与
// writeAnalyticsQueryErr 同语义）；客户端取消 → 499（客户端自己关的，不是
// 服务端故障）；读超时 → 503（可重试的过载语义）；其余迭代中断
// （网络/服务端故障）→ writeInternalErr 500。err == nil（正常收敛）返回
// false，handler 继续正常响应路径；返回 true 表示响应已写出，handler 必须 return。
//
// ★ 2026-11-30 真机审计轮（手机 4c308e2e）：真机 /api/models 出现 500，
//
//	服务端真相是 err="timeout: context deadline exceeded"（duration 5.0s），
//	落点 aggregate_read_guard.go:34（op=models.list）——**读面超时被记成
//	服务端内部错误**。与本轮另一处修复（board 聚合：客户端取消⇒499）同族。
//	本函数是聚合读面的**统一守卫**（116 个调用点）⇒ 改这一处即全族生效
//	（沿 L168 教训：修一个调用点≠修这类缺陷，先找统一入口）。
//
// ★ 2026-11-30 12h 审计轮 B-3 收口：签名增加 ctx（context.Context）。
//
//	原实现收不到 ctx ⇒ 它的**自身注释**点名的常见形态（"客户端取消时 err 链上
//	常常没有 sentinel……只有 ctx 能看出"）判不出来 ⇒ 499 分支在真实客户端
//	取消场景下形同虚设。同轮 board 分类器（dashboard_board_v2.go）已用
//	`reqCtx.Err() == context.Canceled` 做兜底 ⇒ 现与之对齐。
//	★ 选 context.Context 而非 *http.Request：多数调用点有 r（传 r.Context()），
//	  但少数（如 misc.go 的 listTags）签名里只有 ctx ⇒ 用 ctx 才能一处覆盖全族。
func writeAggRowsErr(w http.ResponseWriter, ctx context.Context, op string, err error) bool {
	if err == nil {
		return false
	}
	if IsMissingRelationError(err) {
		ReportMissingRelation(slog.Default(), op, err)
		writeErrorWithCode(w, http.StatusServiceUnavailable, "analytics_view_missing",
			analyticsViewMigrationHint(ExtractMissingRelationName(err)))
		return true
	}
	if isAggCanceled(ctx, err) {
		writeAggregateTimeoutOrCancel(w, ctx, op, err)
		return true
	}
	if isClientGoneOrTimeout(err) {
		writeAggregateTimeoutOrCancel(w, ctx, op, err)
		return true
	}
	writeInternalErr(w, op, err)
	return true
}

// writeAggQueryErr 分类聚合**查询**错误（db.Query 阶段的 err）。
//
// ★ 2026-11-30 12h 审计轮 B-1 收口：writeAggRowsErr 只覆盖 rows 迭代错误；
//
//	在它的 116 个调用点，前置的 db.Query(...) 错误仍走 writeInternalErr ⇒
//	**500** ⇒ 「首行还没返回就超时」的请求仍被记成内部错误（真机那次
//	models.list 事故正是这一形态：Query 阶段就撞上 5s 预算）。
//	本函数与 writeAggRowsErr 同语义（42P01→503 / 取消→499 / 超时→503 /
//	其余→500），供查询错误分支复用 ⇒ 一处改，两类错误同口径。
func writeAggQueryErr(w http.ResponseWriter, ctx context.Context, op string, err error) bool {
	if err == nil {
		return false
	}
	if IsMissingRelationError(err) {
		ReportMissingRelation(slog.Default(), op, err)
		writeErrorWithCode(w, http.StatusServiceUnavailable, "analytics_view_missing",
			analyticsViewMigrationHint(ExtractMissingRelationName(err)))
		return true
	}
	if isAggCanceled(ctx, err) {
		writeAggregateTimeoutOrCancel(w, ctx, op, err)
		return true
	}
	if isClientGoneOrTimeout(err) {
		writeAggregateTimeoutOrCancel(w, ctx, op, err)
		return true
	}
	writeInternalErr(w, op, err)
	return true
}

// isClientGoneOrTimeout 判定聚合错误是否属于「客户端自己走了」或「读超时」。
// ⚠️ 两类各自的表现不同：客户端取消时 err 链上**常常没有** sentinel
// （DB 层中断），此时只有 ctx 能看出；而超时相反（err 带 deadline）。
//
// ★ B-3：取消判定另见 isAggCanceled（必须**先于**本函数求值，见该函数注释）。
func isClientGoneOrTimeout(err error) bool {
	return err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded))
}

// isAggCanceled 判定「客户端自己走了」——**两个来源都查**。
//
// ★ 与 admin/dashboard_board_v2.go 的 classifyBoardAggregateError 同款判据
//
//	（`errors.Is(err, context.Canceled) || reqCtx.Err() == context.Canceled`）。
//
// ★ 判据顺序（取消 ⇒ 超时 ⇒ 内部）与 board 分类器**逐字对齐**：取消优先于
//
//	超时 —— 客户端断开时 ctx.Err() 是 Canceled，此时即便 err 链上带
//	DeadlineExceeded 也应归因于「客户端走了」（499）而非服务端超时（503）。
func isAggCanceled(ctx context.Context, err error) bool {
	if errors.Is(err, context.Canceled) {
		return true
	}
	return ctx != nil && ctx.Err() == context.Canceled
}

// writeAggregateTimeoutOrCancel 落「取消⇒499 / 超时⇒503」的响应。
//
// ★ 2026-11-30 12h 审计轮 B-4 收口：原实现收下 op 与 err 却**完全不用**、
//
//	连一行 slog 都没有（500 分支有 op+caller+err）⇒ 超时后服务端零错误日志
//	⇒ 恰恰毁掉了当初暴露缺陷的那条检测信号（提交自陈证据：
//	"msg":"admin handler internal error","op":"models.list",
//	 "caller":"aggregate_read_guard.go:34","err":"timeout: context deadline exceeded"）。
//	现恢复日志（err 只进日志、**不回显响应体** —— 保留「内部错误不回显」不变量）。
func writeAggregateTimeoutOrCancel(w http.ResponseWriter, ctx context.Context, op string, err error) {
	if isAggCanceled(ctx, err) {
		slog.Warn("admin aggregate read canceled", "op", op, "caller", slogCaller(), "err", err)
		w.WriteHeader(499) // Client closed the request.
		return
	}
	slog.Error("admin aggregate read timed out", "op", op, "caller", slogCaller(), "err", err)
	writeError(w, http.StatusServiceUnavailable, "aggregate read timed out")
}

// warnRowSkip 给聚合循环内 rows.Scan 失败跳行留服务端痕迹（R35-N1）。
// 「跳行容错」语义保留——单行坏数据不应毒化整页聚合——但必须有日志可查，
// 否则 schema 演进引发的持续类型失配会让聚合数据静默缩水且无人知晓。
func warnRowSkip(op string, err error) {
	slog.Warn("admin aggregate row scan failed; row skipped", "op", op, "error", err)
}

// writeLookupErr 是单实体查询（QueryRow+Scan）的分类三门（R35-N1）：
// ErrNoRows → 404 notFoundMsg（真不存在，原语义）；42P01 → 503 +
// analytics_view_missing（缺表/缺视图是可修复环境态，吞成 404 会把
// 运维引向"数据被删了"的错误方向）；其余（连接断/超时）→ 500。
// 替换"一切 err 都 404"的旧写法（全族扫描 19 处）。
func writeLookupErr(w http.ResponseWriter, notFoundMsg string, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, notFoundMsg)
		return
	}
	if IsMissingRelationError(err) {
		ReportMissingRelation(slog.Default(), "admin lookup", err)
		writeErrorWithCode(w, http.StatusServiceUnavailable, "analytics_view_missing",
			analyticsViewMigrationHint(ExtractMissingRelationName(err)))
		return
	}
	writeInternalErr(w, "lookup failed", err)
}
