package admin

// internal_error.go — 统一的 admin 500 响应收口 helper（R72 审计轮 L4）。
//
// 背景：admin 包 ~400 处 500 响应直接把 err.Error() 拼进响应体
// （writeError(w, 500, "query failed: "+err.Error()) / http.Error(w,
// err.Error(), 500)），pgx/驱动内部错误串原样到达客户端——R71 F7 先在
// session detail/list v2 两个端点收口（固定文案 + slog），本轮把同一
// 机制批量铺开。
//
// 约定：
//   - 客户端只见到 op（固定的操作描述，如 "query failed"），绝不携带
//     err.Error()；
//   - 真实错误带调用点 file:line 锚点进 slog，服务端可排查；
//   - 调用方不需要再手写一行 slog。
//
// 守卫：internal_error_guard_test.go 静态扫描 admin 包源码，禁止任何
// 500 响应路径重新引入 err.Error()（白名单机制与 sqlreadguard 同款）。

import (
	"log/slog"
	"net/http"
	"path"
	"runtime"
	"strconv"

	"github.com/kaixuan/llm-gateway-go/internal/httperr"
)

// slogCaller returns "file:line" of the first caller outside this file,
// so every log line carries the handler site that produced the error.
func slogCaller() string {
	for skip := 2; skip < 8; skip++ {
		_, file, line, ok := runtime.Caller(skip)
		if !ok {
			break
		}
		if path.Base(file) != "internal_error.go" {
			return path.Base(file) + ":" + strconv.Itoa(line)
		}
	}
	return "unknown"
}

// writeInternalErr responds 500 with the fixed op copy (JSON, same shape as
// writeError) and logs the real error server-side. op must be static text —
// never compose err.Error() into it.
//
// ★ 2026-11-30 W-4 收口：本 helper 原先**只落 500** ⇒ 「读超时」与
// 「客户端取消」被记成服务端内部错误（本包 563 个调用点全族受影响）。
// 现按 internal/httperr 的统一分类分流：
//
//	客户端取消 ⇒ 499 / 读超时 ⇒ 503 / 其余 ⇒ 500（不变）
//
// ★ 为什么这样收窄就够（不需要逐处判 op 语义）：判据挂在 **err 的来源**
//   上（err 链上有没有 ctx 哨兵），不是挂在 op 字符串上 ⇒
//   - 故意用 500 表达业务失败的端点（「触发探测失败」「创建任务失败」…）
//     它们的 err 是**业务错误**、链上无 ctx 哨兵 ⇒ 恒落 500 ⇒ **语义不变**；
//   - 真读超时的 err 由本进程 ctx 产生 ⇒ 链上带 DeadlineExceeded ⇒ 落 503。
// ⇒ 一处改，全族生效；业务 500 零误伤。
// ★ 响应**形状**不变：仍是 writeError 的嵌套 {"error":{"detail":op}}，
//   只换状态码（形状是端点契约，见本文件顶部约定）。
func writeInternalErr(w http.ResponseWriter, op string, err error) {
	slog.Error("admin handler internal error", "op", op, "caller", slogCaller(), "err", err)
	writeError(w, httperr.Classify(err).Status(), op)
}

// writeInternalTextErr is the text/plain twin for handlers that answer via
// http.Error (the response shape is part of those endpoints' contract).
//
// ★ 2026-11-30 W-4 收口：与 writeInternalErr 同分类（取消⇒499 / 超时⇒503
//   / 其余⇒500）。★ **text/plain 形状是端点契约** ⇒ 只换状态码，
//   响应体仍是 http.Error 的 "op\n" 形态。
func writeInternalTextErr(w http.ResponseWriter, op string, err error) {
	slog.Error("admin handler internal error", "op", op, "caller", slogCaller(), "err", err)
	http.Error(w, op, httperr.Classify(err).Status())
}

// writeInternalErrStr is the string-shape twin: endpoints whose error body
// is the flat `{"error":"…"}` (writeJSON + map[string]string) keep that wire
// shape, only the leaked err.Error() suffix is replaced by the fixed op copy.
//
// ★ 2026-11-30 W-4 收口：与 writeInternalErr 同分类。★ **扁平 {"error":…}
//   形状是端点契约** ⇒ 只换状态码。
func writeInternalErrStr(w http.ResponseWriter, op string, err error) {
	slog.Error("admin handler internal error", "op", op, "caller", slogCaller(), "err", err)
	writeJSON(w, httperr.Classify(err).Status(), map[string]string{"error": op})
}
