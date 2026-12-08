package response

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestWriteJSONError_PreservesLegacyErrorEnvelope 钉住「统一包**不得**改响应契约」。
//
// ★★ 这是本包存在的全部前提 ★★：★ admin 前端 API 客户端
//
//	（web/src/api/_core.ts:414）逐字读 **j.error.detail** ★
//
// ★ ⇒ ★ 若本包产出别的形状 ⇒ ★ **所有 admin 错误文案都变成空串** ★★。
//
// ★ 取源：huangzhouzixuan/wahoo 分支的第一版实现产出
//
//	{"status":400,"message":"boom","timestamp":...} ★ ★ ⇒ ★ 前端读不到 ★。
func TestWriteJSONError_PreservesLegacyErrorEnvelope(t *testing.T) {
	w := httptest.NewRecorder()
	if err := WriteJSONError(w, http.StatusBadRequest, "boom", nil); err != nil {
		t.Fatalf("WriteJSONError: %v", err)
	}

	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v (body=%s)", err, w.Body.String())
	}

	errObj, ok := got["error"].(map[string]any)
	if !ok {
		t.Fatalf("missing \"error\" envelope; body=%s", w.Body.String())
	}
	detail, ok := errObj["detail"].(string)
	if !ok {
		t.Fatalf("missing \"error.detail\"; the admin frontend reads exactly this field; body=%s", w.Body.String())
	}
	if detail != "boom" {
		t.Errorf("error.detail = %q, want %q", detail, "boom")
	}

	// ★ 不得出现新形状的字段（★ status/message/timestamp 是第一版的形状 ★）。
	for _, forbidden := range []string{"status", "message", "timestamp"} {
		if _, present := got[forbidden]; present {
			t.Errorf("body carries %q; this is the contract-breaking shape; body=%s", forbidden, w.Body.String())
		}
	}
}

// TestWriteJSONErrorWithCode_PreservesCodeField 钉住「带 code 的旧形状」。
func TestWriteJSONErrorWithCode_PreservesCodeField(t *testing.T) {
	w := httptest.NewRecorder()
	if err := WriteJSONErrorWithCode(w, http.StatusForbidden, "captcha_required", "captcha required", nil); err != nil {
		t.Fatalf("WriteJSONErrorWithCode: %v", err)
	}

	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v (body=%s)", err, w.Body.String())
	}
	errObj, ok := got["error"].(map[string]any)
	if !ok {
		t.Fatalf("missing \"error\" envelope; body=%s", w.Body.String())
	}
	if code, _ := errObj["code"].(string); code != "captcha_required" {
		t.Errorf("error.code = %q, want %q; body=%s", code, "captcha_required", w.Body.String())
	}
	if detail, _ := errObj["detail"].(string); detail != "captcha required" {
		t.Errorf("error.detail = %q, want %q; body=%s", detail, "captcha required", w.Body.String())
	}
}

// TestWriteJSONError_NoCode_OmitsCodeField 钉住「无 code 时不出现空 code 键」。
func TestWriteJSONError_NoCode_OmitsCodeField(t *testing.T) {
	w := httptest.NewRecorder()
	if err := WriteJSONError(w, http.StatusBadRequest, "boom", nil); err != nil {
		t.Fatalf("WriteJSONError: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	errObj := got["error"].(map[string]any)
	if _, present := errObj["code"]; present {
		t.Errorf("no-code variant must not emit an empty \"code\" key; body=%s", w.Body.String())
	}
}

// TestWriteJSON_MarshalsBeforeWritingHeader 钉住「先 marshal、后写头」。
//
// ★★ 若顺序反过来 ⇒ ★ 编码失败时状态码**已经提交** ⇒ ★ 客户端拿到
//
//	「200 + 半截 body」★★ ⇒ ★ 不可补救 ★。
func TestWriteJSON_MarshalsBeforeWritingHeader(t *testing.T) {
	w := httptest.NewRecorder()
	// channel 是 json.Marshal 的必失败类型。
	err := WriteJSON(w, http.StatusOK, map[string]any{"bad": make(chan int)})
	if err == nil {
		t.Fatal("expected marshal error for a channel value")
	}
	// 编码失败 ⇒ 未提交状态码 ⇒ recorder 默认仍是 200 但 body 为空，
	// 且本实现不应写入任何响应体。
	if body := w.Body.String(); body != "" {
		t.Errorf("marshal failure must not write a body, got %q", body)
	}
}

// TestWriteJSON_SuccessBodyUnchanged 钉住「成功响应体逐字不变」。
func TestWriteJSON_SuccessBodyUnchanged(t *testing.T) {
	w := httptest.NewRecorder()
	if err := WriteJSON(w, http.StatusOK, map[string]any{"ok": true}); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	if got := w.Body.String(); got != "{\"ok\":true}\n" {
		t.Errorf("body = %q, want %q", got, "{\"ok\":true}\n")
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", w.Code)
	}
}
