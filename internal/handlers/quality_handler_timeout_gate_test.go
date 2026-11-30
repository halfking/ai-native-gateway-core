package handlers

// quality_handler_timeout_gate_test.go — QualityHandler 的「读超时 ⇒ 503」判据。
//
// ★ 2026-11-30 W-4 残余面收敛轮：本 handler 的读路径有 **5s ctx 预算**
// （★ `context.WithTimeout(r.Context(), 5*time.Second)`）⇒ ⇒ ★★ **读超时**
// ★★ 在旧形态下被记成 **500**（★ 服务端内部错误）⇒ ⇒ ★★ ⇒ **可重试的过载
// ★★ 语义被误报成内部错误** ⇒ ⇒ ★★ 本组判据钉住修正后的语义 ★★。
//
// ★ ★★ **形状契约**：★★
// ★ 逐字保持本 handler 的 `Response{Code, Message}` 形状（★ **只换状态码**）
// ★ ⇒ ★★ **业务错误码 50001 逐字保留**（★ 前端可按它区分「业务失败」与
// ★ 「服务端过载」⇒ ★★ ⇒ **不破坏任何客户端判据**）★★。

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 读超时 ⇒ 503。
func TestQualityHandlerReadTimeoutIs503(t *testing.T) {
	h := &QualityHandler{}
	rec := httptest.NewRecorder()
	h.writeInternalErr(rec, 50001, "服务器内部错误", context.DeadlineExceeded)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("读超时应为 503（★ 可重试的过载语义），实际 %d", rec.Code)
	}
	// ★ 业务错误码必须逐字保留。
	if !strings.Contains(rec.Body.String(), "50001") {
		t.Fatalf("业务错误码 50001 丢失了（★ 客户端按它区分业务失败与过载）：%s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "服务器内部错误") {
		t.Fatalf("message 变了（★ 形状是端点契约）：%s", rec.Body.String())
	}
}

// 客户端取消 ⇒ 499。
func TestQualityHandlerClientCancelIs499(t *testing.T) {
	h := &QualityHandler{}
	rec := httptest.NewRecorder()
	h.writeInternalErr(rec, 50001, "服务器内部错误", context.Canceled)
	if rec.Code != 499 {
		t.Fatalf("客户端取消应为 499，实际 %d", rec.Code)
	}
}

// 真内部错误 ⇒ 500（★ 语义不变）。
func TestQualityHandlerInternalErrorStays500(t *testing.T) {
	h := &QualityHandler{}
	rec := httptest.NewRecorder()
	h.writeInternalErr(rec, 50001, "服务器内部错误", errors.New("conn reset"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("真内部错误应仍为 500，实际 %d", rec.Code)
	}
}

// ★ 形状逐字不变：★ 与旧形态（writeError + 500）比，★ 只有状态码不同。
func TestQualityHandlerShapeUnchanged(t *testing.T) {
	h := &QualityHandler{}
	old := httptest.NewRecorder()
	h.writeError(old, http.StatusInternalServerError, 50001, "服务器内部错误")

	newRec := httptest.NewRecorder()
	h.writeInternalErr(newRec, 50001, "服务器内部错误", errors.New("conn reset"))

	if old.Body.String() != newRec.Body.String() {
		t.Fatalf("响应体形状变了（★ 端点契约）：\n旧=%s\n新=%s", old.Body.String(), newRec.Body.String())
	}
}
