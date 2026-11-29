package admin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// ★ 2026-11-30 真机审计轮（手机 4c308e2e）同族缺陷的判据。
//
// 现象：真机 /api/models ⇒ 500（nginx access35字节），服务端真相：
//
//	"msg":"admin handler internal error","op":"models.list",
//	"caller":"aggregate_read_guard.go:34","err":"timeout: context deadline exceeded"
//
// ⇒ 聚合读面**读超时**被当成服务端内部错误记 500。同族另一处（board 聚合：
// 客户端取消⇒499）已在 dashboard_board_aggregate_error_test.go 覆盖。
//
// 本守卫是聚合读面的**统一入口**（116 个调用点）⇒ 改这一处即全族生效。

// ① 分类：取消⇒499 / 超时⇒503 / 其它⇒500 / nil⇒不写响应。
func TestWriteAggRowsErr_CancelAndTimeoutClassification(t *testing.T) {
	t.Run("canceled ⇒ 499", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handled := writeAggRowsErr(rec, context.Background(), "models.list", context.Canceled)
		if !handled {
			t.Fatalf("取消态必须由守卫写响应")
		}
		if rec.Code != 499 {
			t.Fatalf("客户端取消应为 499，实际 %d", rec.Code)
		}
	})
	t.Run("wrapped canceled ⇒ 499", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeAggRowsErr(rec, context.Background(), "models.list", fmt.Errorf("rows: %w", context.Canceled))
		if rec.Code != 499 {
			t.Fatalf("包装后的取消应为 499，实际 %d", rec.Code)
		}
	})
	t.Run("deadline ⇒ 503", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeAggRowsErr(rec, context.Background(), "models.list", context.DeadlineExceeded)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("读超时应为 503，实际 %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "timed out") {
			t.Fatalf("503 响应体应说明超时：%s", rec.Body.String())
		}
	})
	t.Run("wrapped deadline ⇒ 503", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeAggRowsErr(rec, context.Background(), "models.list", fmt.Errorf("timeout: %w", context.DeadlineExceeded))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("包装后的超时应为 503，实际 %d", rec.Code)
		}
	})
	t.Run("internal ⇒ 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeAggRowsErr(rec, context.Background(), "models.list", errors.New("conn reset"))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("真内部错误应为 500，实际 %d", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "conn reset") {
			t.Fatalf("500 响应体回显了 err：%s", rec.Body.String())
		}
	})
	t.Run("nil ⇒ 不写响应", func(t *testing.T) {
		rec := httptest.NewRecorder()
		if writeAggRowsErr(rec, context.Background(), "models.list", nil) {
			t.Fatalf("nil 错误不应由守卫写响应")
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("nil 错误不应产生响应体：%s", rec.Body.String())
		}
	})
}

// ② 42P01 缺视图语义**不被本轮改动破坏**（503 + analytics_view_missing 先例）。
func TestWriteAggRowsErr_KeepsMissingRelationSemantics(t *testing.T) {
	rec := httptest.NewRecorder()
	err := &pgconn.PgError{
		Code:      "42P01",
		Message:   `relation "request_stats_dim_minute" does not exist`,
		TableName: "request_stats_dim_minute",
	}
	writeAggRowsErr(rec, context.Background(), "analytics matrix", err)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("缺视图应为 503，实际 %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "analytics_view_missing") {
		t.Fatalf("缺视图应带 analytics_view_missing 码：%s", rec.Body.String())
	}
}

// ③ 判定辅助函数的边界。
func TestIsClientGoneOrTimeout_Boundaries(t *testing.T) {
	if isClientGoneOrTimeout(nil) {
		t.Fatalf("nil 不该被判为取消/超时")
	}
	if !isClientGoneOrTimeout(context.Canceled) {
		t.Fatalf("canceled 应被判中")
	}
	if !isClientGoneOrTimeout(context.DeadlineExceeded) {
		t.Fatalf("deadline 应被判中")
	}
	if isClientGoneOrTimeout(errors.New("boom")) {
		t.Fatalf("普通错误不该被判中")
	}
}

// ★ 2026-11-30 12h 审计轮 B-3 判据：ctx 兜底。
//
// 缺陷：守卫**自身注释**写明「客户端取消时 err 链上常常没有 sentinel（DB 层
// 中断），此时只有 ctx 能看出」⇒ 但原实现收不到 ctx ⇒ 499 分支在真实客户端
// 取消场景下形同虚设。本组判据钉住：err 无 sentinel 但 ctx 已取消 ⇒ 仍判 499。
func TestWriteAggRowsErr_CtxFallbackDetectsCancelWithoutSentinel(t *testing.T) {
	t.Run("err 无 sentinel + ctx 已取消 ⇒ 499", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // 模拟客户端断开：ctx 已取消，但 err 只是 DB 层中断（无 sentinel）
		if !writeAggRowsErr(rec, ctx, "models.list", errors.New("conn closed")) {
			t.Fatalf("ctx 已取消时守卫必须写响应")
		}
		if rec.Code != 499 {
			t.Fatalf("ctx 取消应判 499，实际 %d", rec.Code)
		}
	})
	t.Run("err 无 sentinel + ctx 正常 ⇒ 500（非取消）", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeAggRowsErr(rec, context.Background(), "models.list", errors.New("conn closed"))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("ctx 正常时普通错误应为 500，实际 %d", rec.Code)
		}
	})
	t.Run("ctx 已取消但 err 是 deadline ⇒ 499（取消优先，与 board 分类器同序）", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		writeAggRowsErr(rec, ctx, "models.list", context.DeadlineExceeded)
		if rec.Code != 499 {
			t.Fatalf("ctx 取消优先于 deadline，应判 499，实际 %d", rec.Code)
		}
	})
}

// ★ 2026-11-30 12h 审计轮 B-1 判据：查询错误分类器。
//
// 缺陷：守卫只覆盖 rows 迭代错误；查询阶段（db.Query）的错误仍走
// writeInternalErr ⇒ 500 ⇒ 「首行未返回即超时」仍被记成内部错误
// （真机那次 models.list 事故正是这一形态）。本组判据钉住 writeAggQueryErr
// 与 writeAggRowsErr 同口径。
func TestWriteAggQueryErr_SameClassificationAsRowsErr(t *testing.T) {
	t.Run("查询超时 ⇒ 503", func(t *testing.T) {
		rec := httptest.NewRecorder()
		if !writeAggQueryErr(rec, context.Background(), "models.list", context.DeadlineExceeded) {
			t.Fatalf("查询超时时守卫必须写响应")
		}
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("查询超时应为 503，实际 %d", rec.Code)
		}
	})
	t.Run("查询取消 ⇒ 499", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeAggQueryErr(rec, context.Background(), "models.list", context.Canceled)
		if rec.Code != 499 {
			t.Fatalf("查询取消应为 499，实际 %d", rec.Code)
		}
	})
	t.Run("查询内部错误 ⇒ 500 且不回显 err", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeAggQueryErr(rec, context.Background(), "models.list", errors.New("conn reset"))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("查询内部错误应为 500，实际 %d", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "conn reset") {
			t.Fatalf("500 响应体回显了 err：%s", rec.Body.String())
		}
	})
	t.Run("查询缺视图 ⇒ 503 + analytics_view_missing", func(t *testing.T) {
		rec := httptest.NewRecorder()
		err := &pgconn.PgError{
			Code:      "42P01",
			Message:   `relation "request_stats_dim_minute" does not exist`,
			TableName: "request_stats_dim_minute",
		}
		writeAggQueryErr(rec, context.Background(), "analytics matrix", err)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("缺视图应为 503，实际 %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "analytics_view_missing") {
			t.Fatalf("缺视图应带 analytics_view_missing 码：%s", rec.Body.String())
		}
	})
	t.Run("nil ⇒ 不写响应", func(t *testing.T) {
		rec := httptest.NewRecorder()
		if writeAggQueryErr(rec, context.Background(), "models.list", nil) {
			t.Fatalf("nil 错误不应由守卫写响应")
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("nil 错误不应产生响应体：%s", rec.Body.String())
		}
	})
}

// ★ 2026-11-30 12h 审计轮 B-4 判据：499/503 分支必须留服务端痕迹。
//
// 缺陷：原实现收下 op 与 err 却完全不用、连一行 slog 都没有 ⇒ 超时后服务端
// 零错误日志 ⇒ 恰恰毁掉了当初暴露缺陷的那条检测信号。本组判据用日志捕获器
// 钉住「超时/取消各留一行」，且**响应体不回显 err**（保留既有不变量）。
func TestWriteAggregateTimeoutOrCancel_LogsServerSideTrace(t *testing.T) {
	t.Run("超时 ⇒ 留一行 Error 日志", func(t *testing.T) {
		var buf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
		defer slog.SetDefault(prev)
		rec := httptest.NewRecorder()
		writeAggregateTimeoutOrCancel(rec, context.Background(), "models.list", context.DeadlineExceeded)
		out := buf.String()
		if !strings.Contains(out, "models.list") {
			t.Fatalf("日志应含 op：%s", out)
		}
		if !strings.Contains(out, "deadline exceeded") {
			t.Fatalf("日志应含 err：%s", out)
		}
		if strings.Contains(rec.Body.String(), "deadline exceeded") {
			t.Fatalf("响应体不应回显 err：%s", rec.Body.String())
		}
	})
	t.Run("取消 ⇒ 留一行 Warn 日志且 499", func(t *testing.T) {
		var buf bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
		defer slog.SetDefault(prev)
		rec := httptest.NewRecorder()
		writeAggregateTimeoutOrCancel(rec, context.Background(), "models.list", context.Canceled)
		if rec.Code != 499 {
			t.Fatalf("取消应为 499，实际 %d", rec.Code)
		}
		if !strings.Contains(buf.String(), "models.list") {
			t.Fatalf("日志应含 op：%s", buf.String())
		}
	})
}
