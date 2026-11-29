package admin

import (
	"context"
	"errors"
	"fmt"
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
// 本守卫是聚合读面的**统一入口**（120 个调用点）⇒ 改这一处即全族生效。

// ① 分类：取消⇒499 / 超时⇒503 / 其它⇒500 / nil⇒不写响应。
func TestWriteAggRowsErr_CancelAndTimeoutClassification(t *testing.T) {
	t.Run("canceled ⇒ 499", func(t *testing.T) {
		rec := httptest.NewRecorder()
		handled := writeAggRowsErr(rec, "models.list", context.Canceled)
		if !handled {
			t.Fatalf("取消态必须由守卫写响应")
		}
		if rec.Code != 499 {
			t.Fatalf("客户端取消应为 499，实际 %d", rec.Code)
		}
	})
	t.Run("wrapped canceled ⇒ 499", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeAggRowsErr(rec, "models.list", fmt.Errorf("rows: %w", context.Canceled))
		if rec.Code != 499 {
			t.Fatalf("包装后的取消应为 499，实际 %d", rec.Code)
		}
	})
	t.Run("deadline ⇒ 503", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeAggRowsErr(rec, "models.list", context.DeadlineExceeded)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("读超时应为 503，实际 %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "timed out") {
			t.Fatalf("503 响应体应说明超时：%s", rec.Body.String())
		}
	})
	t.Run("wrapped deadline ⇒ 503", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeAggRowsErr(rec, "models.list", fmt.Errorf("timeout: %w", context.DeadlineExceeded))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("包装后的超时应为 503，实际 %d", rec.Code)
		}
	})
	t.Run("internal ⇒ 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeAggRowsErr(rec, "models.list", errors.New("conn reset"))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("真内部错误应为 500，实际 %d", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "conn reset") {
			t.Fatalf("500 响应体回显了 err：%s", rec.Body.String())
		}
	})
	t.Run("nil ⇒ 不写响应", func(t *testing.T) {
		rec := httptest.NewRecorder()
		if writeAggRowsErr(rec, "models.list", nil) {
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
	writeAggRowsErr(rec, "analytics matrix", err)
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
