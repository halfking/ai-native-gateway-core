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
	WriteJSONError(w, http.StatusBadRequest, "boom", nil)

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
	WriteJSONErrorWithCode(w, http.StatusForbidden, "captcha_required", "captcha required", nil)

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
	WriteJSONError(w, http.StatusBadRequest, "boom", nil)
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	errObj := got["error"].(map[string]any)
	if _, present := errObj["code"]; present {
		t.Errorf("no-code variant must not emit an empty \"code\" key; body=%s", w.Body.String())
	}
}

// TestWriteJSON_MarshalFailureFallsBackToLegacy500 钉住「编码失败的兜底」。
//
// ★★ 先 marshal、后写头 ⇒ ★ 编码失败不会留下「200 + 半截 body」★★
//
// ★ 调用点一律不接返回值 ⇒ ★ 兜底必须由本包自己写完，★ 且与迁移前
//
//	admin.writeJSON 的兜底逐字一致 ★（★ 否则客户端拿到 200 + 空 body、
//
//	服务端一条日志都没有 ★）。
func TestWriteJSON_MarshalFailureFallsBackToLegacy500(t *testing.T) {
	w := httptest.NewRecorder()
	// channel 是 json.Marshal 的必失败类型。
	WriteJSON(w, http.StatusOK, map[string]any{"bad": make(chan int)})
	if w.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want %q", ct, "application/json")
	}
	if got, want := w.Body.String(), `{"error":{"detail":"json marshal failed"}}`; got != want {
		t.Errorf("body = %q, want the pre-migration fallback %q", got, want)
	}
}

// TestWriteJSON_SuccessBodyUnchanged 钉住「成功响应体逐字不变」。
func TestWriteJSON_SuccessBodyUnchanged(t *testing.T) {
	w := httptest.NewRecorder()
	WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	if got := w.Body.String(); got != "{\"ok\":true}\n" {
		t.Errorf("body = %q, want %q", got, "{\"ok\":true}\n")
	}
	// ★ 迁移前 admin 各出口写的是不带 charset 的 "application/json" ★。
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", w.Code)
	}
}
