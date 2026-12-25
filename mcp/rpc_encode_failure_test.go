package mcp

// rpc_encode_failure_test.go —— JSON-RPC **响应体编码失败**不得吐「200 + 空体」
// （★ 2026-12-25 12h 审计 P0-1 的守护用例 ★）
//
// # ★★ 这道用例守的是什么 ★★
//
// ★ 旧实现：`w.WriteHeader(status)` 之后 `_ = json.NewEncoder(w).Encode(payload)`
//   ⇒ Encoder **直写** ResponseWriter ⇒ 编码失败时**头已经写出**（200）、
//     **体却是空的** ⇒ 客户端收到「**HTTP 200 + 空响应体**」：
//     既拿不到 result、也拿不到 JSON-RPC error ⇒ **客户端无法判错**。
//
// ★ 实测形态（本轮独立复现）：脱敏把**裸 JSON 数字**替换成**无引号**占位符
//   （`{"created_at":[REDACTED_BANKCARD],"score":0.97}`）⇒ JSON 非法
//   ⇒ `json.Marshal` 报 `invalid character 'R'` ⇒ 旧路径吐 200 + bodyLen=0。
//
// ★ 本轮修法：**先在内存里编码成功再落头** ⇒ 失败则改写 500 + JSON-RPC 内部错误
//   （mcp/server.go 的 encodeRPCPayload / writeRPCEncodeFailure）。
//
// # ★★ 负控口径 ★★
//
// ★ 用例既**钉行为**（状态码 / 响应体非空 / 响应体是合法 JSON / 错误码 /
//   计数 +1），**也钉源码形状**（server.go 里不得再出现直写 ResponseWriter 的
//   `json.NewEncoder(w)`）⇒ **把修复回退 ⇒ 两条都会变红**。
//
// ★ 形状门只扫**非注释行** ⇒ 注释里出现同名字样不算命中（★ 别被注释骗过 ★）。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	dto "github.com/prometheus/client_model/go"
)

// readRPCCounter 读一个 prometheus 计数器的当前读数。
func readRPCCounter(t *testing.T, counter interface{ Write(*dto.Metric) error }) float64 {
	t.Helper()
	m := &dto.Metric{}
	if err := counter.Write(m); err != nil {
		t.Fatalf("读计数器：%v", err)
	}
	return m.GetCounter().GetValue()
}

// TestWriteRPCResult_EncodeFailureFallsBackToRPCError 出参不可编码时：
// 状态码必须变成 500、响应体必须非空且是**合法 JSON**、错误码必须是 -32603、
// id 必须保留、计数必须 +1。
func TestWriteRPCResult_EncodeFailureFallsBackToRPCError(t *testing.T) {
	before := readRPCCounter(t, rpcEncodeErrorsTotal)

	rec := httptest.NewRecorder()
	// ★ 复刻 P0-1 的实测形态：脱敏把裸 JSON 数字替换成无引号占位符 ⇒ JSON 非法。
	bad := json.RawMessage(`{"created_at":[REDACTED_BANKCARD],"score":0.97}`)
	writeRPCResult(rec, http.StatusOK, json.RawMessage(`1`), bad)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("状态码 = %d，期望 %d（旧行为是 200 + 空响应体）", rec.Code, http.StatusInternalServerError)
	}
	body := rec.Body.Bytes()
	if len(body) == 0 {
		t.Fatal("响应体为空：客户端既拿不到结果、也拿不到错误码，无法判错")
	}
	var resp map[string]any
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("响应体不是合法 JSON：%v（body=%q）", err, body)
	}
	if resp["jsonrpc"] != "2.0" {
		t.Fatalf("jsonrpc = %v，期望 2.0（body=%q）", resp["jsonrpc"], body)
	}
	errObj, ok := resp["error"].(map[string]any)
	if !ok {
		t.Fatalf("响应体没有 error 字段：%q", body)
	}
	code, _ := errObj["code"].(float64)
	if int(code) != CodeInternalError {
		t.Fatalf("error.code = %v，期望 %d（body=%q）", errObj["code"], CodeInternalError, body)
	}
	if _, hasResult := resp["result"]; hasResult {
		t.Fatalf("失败响应里不该有 result 字段（body=%q）", body)
	}
	if id, _ := resp["id"].(float64); id != 1 {
		t.Fatalf("id = %v，期望 1（请求 id 必须保留，body=%q）", resp["id"], body)
	}
	after := readRPCCounter(t, rpcEncodeErrorsTotal)
	if after != before+1 {
		t.Fatalf("mcp_gateway_rpc_encode_errors_total = %v，期望 %v（必须 +1）", after, before+1)
	}
}

// TestWriteRPCErrorWithHeaders_EncodeFailureKeepsStatusAndHeaders 错误路径编码失败时：
// 原状态码（429）与已设置的头（Retry-After）必须保留，响应体必须非空且合法。
func TestWriteRPCErrorWithHeaders_EncodeFailureKeepsStatusAndHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	// ★ Data 里塞一个**不可编码**的值（channel）⇒ 旧实现会吞掉错误、吐空体。
	rpcErr := Errorf(CodeInternalError, "boom").WithData(map[string]any{"bad": make(chan int)})
	writeRPCErrorWithHeaders(rec, http.StatusTooManyRequests, json.RawMessage(`7`), rpcErr,
		map[string]string{"Retry-After": "3"})

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("状态码 = %d，期望 %d（错误路径必须保留原状态码）", rec.Code, http.StatusTooManyRequests)
	}
	if got := rec.Header().Get("Retry-After"); got != "3" {
		t.Fatalf("Retry-After = %q，期望 3（429 的三件套契约不能因编码失败而丢失）", got)
	}
	body := rec.Body.Bytes()
	if len(body) == 0 {
		t.Fatal("响应体为空：客户端拿不到错误码")
	}
	var resp map[string]any
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("响应体不是合法 JSON：%v（body=%q）", err, body)
	}
	if _, ok := resp["error"].(map[string]any); !ok {
		t.Fatalf("响应体没有 error 字段：%q", body)
	}
}

// TestWriteRPCResult_SuccessPathUnchanged 正常路径必须**原样不变**（防过度修正）。
func TestWriteRPCResult_SuccessPathUnchanged(t *testing.T) {
	rec := httptest.NewRecorder()
	writeRPCResult(rec, http.StatusOK, json.RawMessage(`42`), json.RawMessage(`{"ok":true}`))

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q，期望 application/json", ct)
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应体不是合法 JSON：%v（body=%q）", err, rec.Body.String())
	}
	result, ok := resp["result"].(map[string]any)
	if !ok || result["ok"] != true {
		t.Fatalf("result = %v，期望 {\"ok\":true}", resp["result"])
	}
	if id, _ := resp["id"].(float64); id != 42 {
		t.Fatalf("id = %v，期望 42", resp["id"])
	}
}

// TestWriteRPCResult_NoDirectEncoderWrite 形状门：mcp/server.go 里**不得**再出现
// 直写 ResponseWriter 的 `json.NewEncoder(w)` ⇒ 那是旧实现「吞掉编码错误」的形状。
//
// ★ 只扫**非注释行** ⇒ 注释里出现同名字样不算命中。
func TestWriteRPCResult_NoDirectEncoderWrite(t *testing.T) {
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatalf("读 server.go：%v", err)
	}
	for i, line := range strings.Split(string(src), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//") {
			continue
		}
		if strings.Contains(trimmed, "json.NewEncoder(w)") {
			t.Fatalf("mcp/server.go 第 %d 行仍有直写 ResponseWriter 的 Encoder：%s", i+1, trimmed)
		}
	}
}
