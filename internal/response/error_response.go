// Package response 提供全仓统一的 JSON 响应写出入口。
//
// ★★★ 本包的「统一」必须以【★ 不改线上响应契约 ★】为前提 ★★★
//
// ★ 取源 ★：huangzhouzixuan/wahoo 分支的「AST 全量迁移 —— 230 个文件统一
//
//	response.WriteJSON/WriteJSONError」（★ 17 笔提交、255 文件、+4886/−4559 ★）。
//
// ★ 该迁移的**方向正确** ★：★ 仓内此前散落着 16+ 个 writeJSON／writeError／
//
//	writeErrorJSON／writeErrorWithCode 变体（★ 扫描证据见
//	docs/refactor/writeJSON-scan-result.md ★）★，★ 收敛到一个包确实有价值 ★。
//
// ★★★ 但它带来的**第一版实现改掉了响应体形状** —— 本轮修的就是这一点 ★★★
// ★ ★ 第一版（★ 分支 HEAD ★）★：★
//
//	  type ErrorResponse struct {
//	      StatusCode int    `json:"status"`
//	      Message    string `json:"message"`
//	      Data       any    `json:"data,omitempty"`
//	      Timestamp  int64  `json:"timestamp"`
//	  }
//	⇒ ★ 产出 {"status":400,"message":"boom","timestamp":...} ★
//
// ★ 而【★ 迁移前 admin 包的 writeError 产出 {"error":{"detail":"boom"}} ★】★
// ★ ⇒ ★ 实测（2026-12-09 12h 审计轮）：★ admin 前端 API 客户端在
//
//	web/src/api/_core.ts:414 逐字读 **j.error.detail** ★★
//	⇒ ★ 合并第一版 ⇒ ★ **所有 admin 错误文案都变成空串** ★★★
//
// ★ ⇒ ★ 本实现改为**契约保持**：★ 错误信封仍是 {"error":{...}}，★
//
//	且 detail 字段名逐字不变 ★★。
//
// ★★ 第二处修正：★ 写头顺序 ★★
// ★ 第一版是 w.WriteHeader(status) **之后**才 json 编码 ⇒ ★ 编码失败时
//
//	**状态码已经提交** ⇒ ★ 客户端拿到「200 + 半截 body」★★
//
// ★ ⇒ ★ 本实现与 internal/httpx.WriteJSON 同语义：★ **先 marshal、成功后写头** ★
//
//	⇒ ★ 编码失败时不提交状态码，★ 调用方仍可回落到 500 ★。
//
// ★★ 第三处修正（★ 2026-12-13 writeJSON 迁移审计轮 ★）★★
// ★ admin 的调用点（4,000+ 处）**一律不接返回值** ⇒ ★ 「调用方自行回落」在它们
//
//	身上等于「编码失败 ⇒ 200 + 空 body、无日志」★★
//
// ★ ⇒ ★ 兜底改由本包自己做完，★ 与迁移前 admin.writeJSON 的兜底逐字一致 ★：
//
//	500 + {"error":{"detail":"json marshal failed"}} + slog.Error ★
//
// ★ 三个写出函数因此不再返回 error ★。★ Content-Type 同时恢复为迁移前
//
//	admin 各出口写的 "application/json"（★ 不带 charset ★）。
package response

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

// ErrorResponse 是本包统一的错误响应信封。
//
// ★★★ 形状必须与各调用点**迁移前**的形状逐字一致 ★★★
// ★ 无 code 的情形（★ admin.writeError ★）：{"error":{"detail":"<msg>"}}★
// ★ 带 code 的情形（★ admin.writeErrorWithCode ★）：
//
//	{"error":{"code":"<code>","detail":"<msg>"}}★
type ErrorResponse struct {
	// Error 是错误信封的内层结构。
	Error ErrorDetail `json:"error"`
}

// ErrorDetail 是错误信封的内层结构。
type ErrorDetail struct {
	// Code 是机器可读的错误码（★ 可选；★ 迁移前只有 writeErrorWithCode 才带 ★）。
	Code string `json:"code,omitempty"`
	// Detail 是人类可读的错误详情（★ **字段名不得改** ★：★ 前端读它 ★）。
	Detail string `json:"detail"`
	// Data 是可选的附加数据（★ 可选 ★）。
	Data interface{} `json:"data,omitempty"`
}

// WriteJSONError 写出**无 code** 的统一错误响应。
//
// ★ 形状 ＝ 迁移前 admin.writeError 的形状 ★：{"error":{"detail":"..."}}
// ★ ⇒ ★ 前端 j.error.detail 读得到 ★。
func WriteJSONError(w http.ResponseWriter, statusCode int, message string, data interface{}) {
	WriteJSONErrorWithCode(w, statusCode, "", message, data)
}

// WriteJSONErrorWithCode 写出**带机器可读 code** 的统一错误响应。
//
// ★ 形状 ＝ 迁移前 admin.writeErrorWithCode 的形状 ★：
// {"error":{"code":"<code>","detail":"<message>"}}★
// ★ code 为空串时退化成无 code 形状（★ 与迁移前 writeError 等价 ★）。
func WriteJSONErrorWithCode(w http.ResponseWriter, statusCode int, code, message string, data interface{}) {
	writeJSON(w, statusCode, ErrorResponse{Error: ErrorDetail{
		Code:   code,
		Detail: message,
		Data:   data,
	}})
}

// WriteJSON 写出成功响应（任意 JSON 体）。
//
// ★ 先 marshal、成功后写头 ★：★ 编码失败不会留下「200 + 半截 body」★★
// ★ 编码失败的兜底见 writeJSON ★。
func WriteJSON(w http.ResponseWriter, statusCode int, data interface{}) {
	writeJSON(w, statusCode, data)
}

// writeJSON 是本包的私有出口：★ 先 marshal、成功后写头 ★。
//
// 编码失败的兜底与迁移前 admin.writeJSON 逐字一致：记一条 slog、提交 500、
// 写出固定文案。迁移前 admin.writeJSONOk 与 logsearch / session_analytics 的
// writeJSON 在编码失败时是静默的空响应，这里统一成兜底——不再有调用方拿到
// 「200 + 空 body」却在服务端查不到任何记录。
func writeJSON(w http.ResponseWriter, statusCode int, data interface{}) {
	payload, err := json.Marshal(data)
	if err != nil {
		slog.Error("json marshal failed", "error", err)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		//nolint:errcheck // HTTP write error non-recoverable
		w.Write([]byte(`{"error":{"detail":"json marshal failed"}}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	//nolint:errcheck // HTTP write error non-recoverable
	w.Write(append(payload, '\n'))
}
