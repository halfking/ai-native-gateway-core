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

// ★ **写路径判据**（★ 2026-11-30 W-4 收口轮自查补的第二批）：
//
// ★★ 写路径（create rule / update rule / delete rule / acknowledge event /
// ★★ resolve event）的 ctx 到期 ⇒ 服务端**不知道写提交了没有** ⇒ ⇒ 落 503
// ★★ 会**诱导客户端重试一次可能已成功的非幂等写** ⇒ ⇒ ⇒ 重复写 ⇒ ⇒
// ★★ ⇒ 写路径超时一律落 **500**（= 既有行为，★ 不承诺可重试）。
func TestWriteInternalWriteErr_TimeoutStays500(t *testing.T) {
	newCtx := func() (*echo.Context, *httptest.ResponseRecorder) {
		e := echo.New()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/fault/rules", nil)
		return e.NewContext(req, rec), rec
	}

	t.Run("写路径超时 ⇒ 500（不落 503）", func(t *testing.T) {
		c, rec := newCtx()
		if err := writeInternalWriteErr(c, "update rule failed", context.DeadlineExceeded); err != nil {
			t.Fatalf("writeInternalWriteErr 返回错误：%v", err)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("写路径超时应为 500（不可承诺重试），实际 %d", rec.Code)
		}
	})
	t.Run("写路径：包装后的超时 ⇒ 500", func(t *testing.T) {
		c, rec := newCtx()
		if err := writeInternalWriteErr(c, "delete rule failed",
			fmt.Errorf("exec: %w", context.DeadlineExceeded)); err != nil {
			t.Fatalf("writeInternalWriteErr 返回错误：%v", err)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("包装后的写路径超时应为 500，实际 %d", rec.Code)
		}
	})
	t.Run("写路径：取消 ⇒ 499", func(t *testing.T) {
		c, rec := newCtx()
		if err := writeInternalWriteErr(c, "acknowledge event failed", context.Canceled); err != nil {
			t.Fatalf("writeInternalWriteErr 返回错误：%v", err)
		}
		if rec.Code != faultClientClosed {
			t.Fatalf("写路径取消应为 499，实际 %d", rec.Code)
		}
	})
	t.Run("写路径：业务错误 ⇒ 500 且形状不变", func(t *testing.T) {
		c, rec := newCtx()
		if err := writeInternalWriteErr(c, "create rule failed", errors.New("rule engine not wired")); err != nil {
			t.Fatalf("writeInternalWriteErr 返回错误：%v", err)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("业务错误应仍为 500，实际 %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"error":"create rule failed"`) {
			t.Fatalf("响应必须是扁平 {\"error\":op} 形状，实际 %s", rec.Body.String())
		}
	})
	t.Run("读/写语义分离：同一超时 ⇒ 读 503 / 写 500", func(t *testing.T) {
		e := echo.New()
		readRec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/fault/rules", nil)
		_ = writeInternalErr(e.NewContext(req, readRec), "list rules failed", context.DeadlineExceeded)
		if readRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("读路径超时应为 503，实际 %d", readRec.Code)
		}
		writeRec := httptest.NewRecorder()
		_ = writeInternalWriteErr(e.NewContext(req, writeRec), "update rule failed", context.DeadlineExceeded)
		if writeRec.Code != http.StatusInternalServerError {
			t.Fatalf("写路径超时应为 500，实际 %d", writeRec.Code)
		}
	})
}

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
