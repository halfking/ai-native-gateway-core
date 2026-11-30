package licensing

// internal_error_timeout_gate_test.go — W-4 收口的 echo 侧判据。
//
// ★ 与 admin/internal_error_timeout_gate_test.go 的分工：那份测 admin 的
//   三形态（http.ResponseWriter 版）；本份测 **echo 版**（c *echo.Context）。
// ★ **为什么 echo 版必须单独测**：两份 helper 是**同名但不同签名**的独立
//   实现（admin 是 (w, op, err)，licensing/fault 是 (c, op, err)）
//   ⇒ 改法不能照抄 ⇒ 必须各有一份判据钉住接线。
// ★ 判据三类：分类正确 ＋ **响应形状未被破坏**（扁平 {"error":op} 是
//   licensing/fault 的端点契约）＋ **故意 500 的业务路径未被误改**。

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

// ① 分类正确 ＋ ② 响应形状未破坏。
func TestWriteInternalErr_TimeoutClassificationAndShapePreserved(t *testing.T) {
	t.Run("取消 ⇒ 499（仍是扁平 JSON）", func(t *testing.T) {
		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(req(), rec)

		if err := writeInternalErr(c, "license lookup failed", context.Canceled); err != nil {
			t.Fatalf("writeInternalErr 返回错误：%v", err)
		}
		if rec.Code != httperrClientClosed {
			t.Fatalf("客户端取消应为 499，实际 %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"error":"license lookup failed"`) {
			t.Fatalf("响应必须是扁平 {\"error\":op} 形状，实际 %s", rec.Body.String())
		}
	})
	t.Run("超时 ⇒ 503（形状不变）", func(t *testing.T) {
		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(req(), rec)

		if err := writeInternalErr(c, "license lookup failed", context.DeadlineExceeded); err != nil {
			t.Fatalf("writeInternalErr 返回错误：%v", err)
		}
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("读超时应为 503，实际 %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"error":"license lookup failed"`) {
			t.Fatalf("响应形状必须与 500 一致，实际 %s", rec.Body.String())
		}
	})
	t.Run("文本形态的超时（非哨兵）⇒ 仍 500（不做文本兜底）", func(t *testing.T) {
		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(req(), rec)

		err := writeInternalErr(c, "list licenses failed",
			errors.New("rows: "+"context deadline exceeded"))
		if err != nil {
			t.Fatalf("writeInternalErr 返回错误：%v", err)
		}
		// ★ 注意：这条用**文本**形态而非哨兵 ⇒ 按「只认哨兵」的口径
		//   它应落 500（不是 503）⇒ 钉住「不做文本兜底」这条口径。
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("文本形态（非哨兵）应落 500，实际 %d", rec.Code)
		}
	})
	t.Run("哨兵被 %w 包装 ⇒ 503（哨兵形态能穿透）", func(t *testing.T) {
		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(req(), rec)

		err := writeInternalErr(c, "list licenses failed",
			fmt.Errorf("rows: %w", context.DeadlineExceeded))
		if err != nil {
			t.Fatalf("writeInternalErr 返回错误：%v", err)
		}
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("被 %%w 包装的超时应为 503，实际 %d", rec.Code)
		}
	})
	t.Run("业务错误 ⇒ 仍 500 且形状不变（故意 500 的业务路径未被误改）", func(t *testing.T) {
		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(req(), rec)

		if err := writeInternalErr(c, "activation failed", errors.New("license pool empty")); err != nil {
			t.Fatalf("writeInternalErr 返回错误：%v", err)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("业务错误应仍为 500，实际 %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"error":"activation failed"`) {
			t.Fatalf("响应必须是扁平 {\"error\":op} 形状，实际 %s", rec.Body.String())
		}
	})
	t.Run("500 响应体不回显 err（既有不变量）", func(t *testing.T) {
		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(req(), rec)

		if err := writeInternalErr(c, "query failed", errors.New("dsn=postgres://u:p@h/db")); err != nil {
			t.Fatalf("writeInternalErr 返回错误：%v", err)
		}
		if strings.Contains(rec.Body.String(), "postgres://u:p@h") {
			t.Fatalf("响应体回显了 err：%s", rec.Body.String())
		}
	})
}

// ★ **写路径判据**（★ 2026-11-30 W-4 收口轮自查补的第二批）：
//
// ★★ 写路径（Activate / CreateOfflineRequest / ApproveOfflineRequest…）的
// ★★ ctx 到期 ⇒ 服务端**不知道写提交了没有** ⇒ ⇒ 落 503 会**诱导客户端
// ★★ 重试一次可能已成功的非幂等写** ⇒ ⇒ ⇒ 重复写 ⇒ ⇒ ★★ ⇒ 写路径超时
// ★★ 一律落 **500**（= 既有行为，★ 不承诺可重试）。
func TestWriteInternalWriteErr_TimeoutStays500(t *testing.T) {
	t.Run("写路径超时 ⇒ 500（不落 503）", func(t *testing.T) {
		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(req(), rec)

		if err := writeInternalWriteErr(c, "activation failed", context.DeadlineExceeded); err != nil {
			t.Fatalf("writeInternalWriteErr 返回错误：%v", err)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("写路径超时应为 500（不可承诺重试），实际 %d", rec.Code)
		}
	})
	t.Run("写路径：包装后的超时 ⇒ 500", func(t *testing.T) {
		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(req(), rec)

		if err := writeInternalWriteErr(c, "create offline request failed",
			fmt.Errorf("exec: %w", context.DeadlineExceeded)); err != nil {
			t.Fatalf("writeInternalWriteErr 返回错误：%v", err)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("包装后的写路径超时应为 500，实际 %d", rec.Code)
		}
	})
	t.Run("写路径：取消 ⇒ 499", func(t *testing.T) {
		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(req(), rec)

		if err := writeInternalWriteErr(c, "activation failed", context.Canceled); err != nil {
			t.Fatalf("writeInternalWriteErr 返回错误：%v", err)
		}
		if rec.Code != httperrClientClosed {
			t.Fatalf("写路径取消应为 499，实际 %d", rec.Code)
		}
	})
	t.Run("写路径：业务错误 ⇒ 500 且形状不变", func(t *testing.T) {
		e := echo.New()
		rec := httptest.NewRecorder()
		c := e.NewContext(req(), rec)

		if err := writeInternalWriteErr(c, "activation failed", errors.New("license pool empty")); err != nil {
			t.Fatalf("writeInternalWriteErr 返回错误：%v", err)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("业务错误应仍为 500，实际 %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"error":"activation failed"`) {
			t.Fatalf("响应必须是扁平 {\"error\":op} 形状，实际 %s", rec.Body.String())
		}
	})
	t.Run("读/写语义分离：同一超时 ⇒ 读 503 / 写 500", func(t *testing.T) {
		e := echo.New()
		readRec := httptest.NewRecorder()
		_ = writeInternalErr(e.NewContext(req(), readRec), "license lookup failed", context.DeadlineExceeded)
		if readRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("读路径超时应为 503，实际 %d", readRec.Code)
		}
		writeRec := httptest.NewRecorder()
		_ = writeInternalWriteErr(e.NewContext(req(), writeRec), "activation failed", context.DeadlineExceeded)
		if writeRec.Code != http.StatusInternalServerError {
			t.Fatalf("写路径超时应为 500，实际 %d", writeRec.Code)
		}
	})
}

// httperrClientClosed 是 internal/httperr.ClientClosedRequest 的本地副本
// （测试不引生产包以免把「同一个常量」当成「同一个行为」的证据）。
const httperrClientClosed = 499

func req() *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/api/licensing/licenses", nil)
	return r
}
