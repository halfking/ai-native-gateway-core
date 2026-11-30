package fault

// internal_error_timeout_gate_test.go — W-4 收口的 echo 侧判据（fault 包）。
//
// ★ 与 licensing/internal_error_timeout_gate_test.go 同款（两份 echo 版
//   helper 是**同名但独立**的实现 ⇒ 各有一份判据）。
// ★ fault 包此前**没有任何测试文件**（实测 `go test ./fault/` ⇒
//   "no test files"）⇒ 本文件是该包的**第一个**测试。
//
// ★ 判据三类：分类正确 ＋ **响应形状未被破坏**（扁平 {"error":op} 是
//   fault 的端点契约）＋ **故意 500 的业务路径未被误改**。

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
)

// faultClientClosed 是 internal/httperr.ClientClosedRequest 的本地副本
//（测试不引生产包，以免把「同一个常量」当成「同一个行为」的证据）。
const faultClientClosed = 499

func TestWriteInternalErr_TimeoutClassificationAndShapePreserved(t *testing.T) {
	newCtx := func() (*echo.Context, *httptest.ResponseRecorder) {
		e := echo.New()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/fault/rules", nil)
		return e.NewContext(req, rec), rec
	}

	t.Run("取消 ⇒ 499（仍是扁平 JSON）", func(t *testing.T) {
		c, rec := newCtx()
		if err := writeInternalErr(c, "list rules failed", context.Canceled); err != nil {
			t.Fatalf("writeInternalErr 返回错误：%v", err)
		}
		if rec.Code != faultClientClosed {
			t.Fatalf("客户端取消应为 499，实际 %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"error":"list rules failed"`) {
			t.Fatalf("响应必须是扁平 {\"error\":op} 形状，实际 %s", rec.Body.String())
		}
	})
	t.Run("超时 ⇒ 503（形状不变）", func(t *testing.T) {
		c, rec := newCtx()
		if err := writeInternalErr(c, "list rules failed", context.DeadlineExceeded); err != nil {
			t.Fatalf("writeInternalErr 返回错误：%v", err)
		}
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("读超时应为 503，实际 %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"error":"list rules failed"`) {
			t.Fatalf("响应形状必须与 500 一致，实际 %s", rec.Body.String())
		}
	})
	t.Run("哨兵被 %w 包装 ⇒ 503（哨兵形态能穿透）", func(t *testing.T) {
		c, rec := newCtx()
		if err := writeInternalErr(c, "list rules failed",
			fmt.Errorf("rows: %w", context.DeadlineExceeded)); err != nil {
			t.Fatalf("writeInternalErr 返回错误：%v", err)
		}
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("被 %%w 包装的超时应为 503，实际 %d", rec.Code)
		}
	})
	t.Run("业务错误 ⇒ 仍 500 且形状不变（故意 500 的业务路径未被误改）", func(t *testing.T) {
		c, rec := newCtx()
		if err := writeInternalErr(c, "create rule failed", errors.New("rule engine not wired")); err != nil {
			t.Fatalf("writeInternalErr 返回错误：%v", err)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("业务错误应仍为 500，实际 %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"error":"create rule failed"`) {
			t.Fatalf("响应必须是扁平 {\"error\":op} 形状，实际 %s", rec.Body.String())
		}
	})
	t.Run("500 响应体不回显 err（既有不变量）", func(t *testing.T) {
		c, rec := newCtx()
		if err := writeInternalErr(c, "query failed", errors.New("dsn=postgres://[REDACTED:secret]@h/db")); err != nil {
			t.Fatalf("writeInternalErr 返回错误：%v", err)
		}
		if strings.Contains(rec.Body.String(), "postgres://[REDACTED:secret]@h") {
			t.Fatalf("响应体回显了 err：%s", rec.Body.String())
		}
	})
}
