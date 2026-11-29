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
//   服务端真相是 err="timeout: context deadline exceeded"（duration 5.0s），
//   落点 aggregate_read_guard.go:34（op=models.list）——**读面超时被记成
//   服务端内部错误**。与本轮另一处修复（board 聚合：客户端取消⇒499）同族。
//   本函数是聚合读面的**统一守卫**（120 个调用点）⇒ 改这一处即全族生效
//   （沿 L168 教训：修一个调用点≠修这类缺陷，先找统一入口）。
func writeAggRowsErr(w http.ResponseWriter, op string, err error) bool {
	if err == nil {
		return false
	}
	if IsMissingRelationError(err) {
		ReportMissingRelation(slog.Default(), op, err)
		writeErrorWithCode(w, http.StatusServiceUnavailable, "analytics_view_missing",
			analyticsViewMigrationHint(ExtractMissingRelationName(err)))
		return true
	}
	if isClientGoneOrTimeout(err) {
		writeAggregateTimeoutOrCancel(w, op, err)
		return true
	}
	writeInternalErr(w, op, err)
	return true
}

// isClientGoneOrTimeout 判定聚合错误是否属于「客户端自己走了」或「读超时」。
// ⚠️ 两类各自的表现不同：客户端取消时 err 链上**常常没有** sentinel
// （DB 层中断），此时只有 ctx 能看出；而超时相反（err 带 deadline）。
func isClientGoneOrTimeout(err error) bool {
	return err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded))
}

// writeAggregateTimeoutOrCancel 落「取消⇒499 / 超时⇒503」的响应。
func writeAggregateTimeoutOrCancel(w http.ResponseWriter, op string, err error) {
	if errors.Is(err, context.Canceled) {
		w.WriteHeader(499) // Client closed the request.
		return
	}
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
