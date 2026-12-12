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
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// slogCaller returns "file:line" of the first caller outside the error-helper
// files, so every log line carries the handler site that produced the error.
//
// ★★★ 2026-11-30 双周审计轮 A8：★ 跳过集从「仅 internal_error.go」扩到
// ★ 「internal_error.go **+ aggregate_read_guard.go**」★★
//
// ★ 【缺陷】★ ★ 499/503 路径从 `writeAggregateTimeoutOrCancel`（★ 它在
// ★ ★ aggregate_read_guard.go 里 ★）**直接**调 `slogCaller()` ⇒ ⇒ ★
// ★ ★ `runtime.Caller(2)` 落在这个**守卫文件**上 ⇒ ⇒ ★ 而跳过集当时只有
// ★ ★ `internal_error.go` ⇒ ⇒ ★ ★ ⇒ **循环立刻返回** ⇒ ⇒ ★ ⇒ ★
// ★ ★ ⇒ ★ 于是 **116 个调用点**的超时日志里，`caller` 字段**全部**是
// ★ ★ `aggregate_read_guard.go:NNN` ⇒ ⇒ ★ ⇒ ★ **不是真正的 handler**。
// ★ ★ ⇒ ⇒ ★ ★ 这正是当初暴露缺陷那条信号的原形状（★ 提交自陈的证据就是
// ★ ★ ★ `"caller":"aggregate_read_guard.go:34"` ★）⇒ ⇒ ★ ⇒ ★ **同一个
// ★ ★ 缺陷换了个姿势又出现了** ⇒ ⇒ ★ ⇒ ★ B-4 那次修复「恢复了日志行」，
// ★ ★ 但**没修锚点** ⇒ ⇒ ★ ⇒ ★ 恢复出来的行**指不到人**。
//
// ★ 【为什么 500 路径是对的、499/503 路径是错的】★ ★ 500 路径走
// ★ ★ `writeInternalErr`（★ 也在 internal_error.go 里 ★）⇒ ★ ★ skip=2落在
// ★ ★ internal_error.go（★ 被跳过 ★）⇒ ★ ★ skip=3 落在**调用方**（★ handler
// ★ ★ ★）⇒ ⇒ ★ 正确。⇒ ⇒ ★ ★ 差别只在于「谁直接调 slogCaller」★。
//
// ★ 【为什么不在守卫里另写一个孪生函数】★ ★ `fault/internal_error.go` 与
// ★ ★ `licensing/internal_error.go` 各有一个包内孪生（★ 但那是**不同的包**
// ★ ★ ★）⇒ ⇒ ★ 同包内的第二个 helper 文件**没有**先例 ⇒ ⇒ ★ ⇒ ★
// ★ ★ ⇒扩跳过集是**最小且唯一**的改法（★ 只改 2 行 ★）⇒ ⇒ ★ ★
// ★ ★ ⇒ 且它对未来在守卫文件里新增的 499/503 helper **自动生效** ⇒ ⇒ ★。
func slogCaller() string {
	for skip := 2; skip < 8; skip++ {
		_, file, line, ok := runtime.Caller(skip)
		if !ok {
			break
		}
		base := path.Base(file)
		// ★ 这两个文件都是「错误分类助手」⇒ ⇒ ★ 它们出现在栈里不代表
		// ★ 「错误发生在它们自己身上」⇒ ⇒ ★ 一律跳过 ⇒ ⇒ ★ 让锚点落在
		// ★ 真正的 handler 上。
		if base != "internal_error.go" && base != "aggregate_read_guard.go" {
			return base + ":" + strconv.Itoa(line)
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
//
//	上（err 链上有没有 ctx 哨兵），不是挂在 op 字符串上 ⇒
//	- 故意用 500 表达业务失败的端点（「触发探测失败」「创建任务失败」…）
//	  它们的 err 是**业务错误**、链上无 ctx 哨兵 ⇒ 恒落 500 ⇒ **语义不变**；
//	- 真读超时的 err 由本进程 ctx 产生 ⇒ 链上带 DeadlineExceeded ⇒ 落 503。
//
// ⇒ 一处改，全族生效；业务 500 零误伤。
// ★ 响应**形状**不变：仍是 writeError 的嵌套 {"error":{"detail":op}}，
//
//	只换状态码（形状是端点契约，见本文件顶部约定）。
func writeInternalErr(w http.ResponseWriter, op string, err error) {
	slog.Error("admin handler internal error", "op", op, "caller", slogCaller(), "err", err)
	respPkg.WriteJSONError(w, httperr.Classify(err).Status(), op, nil)
}

// writeInternalTextErr is the text/plain twin for handlers that answer via
// http.Error (the response shape is part of those endpoints' contract).
//
// ★ 2026-11-30 W-4 收口：与 writeInternalErr 同分类（取消⇒499 / 超时⇒503
//
//	/ 其余⇒500）。★ **text/plain 形状是端点契约** ⇒ 只换状态码，
//	响应体仍是 http.Error 的 "op\n" 形态。
func writeInternalTextErr(w http.ResponseWriter, op string, err error) {
	slog.Error("admin handler internal error", "op", op, "caller", slogCaller(), "err", err)
	http.Error(w, op, httperr.Classify(err).Status())
}

// writeInternalErrStr is the string-shape twin: endpoints whose error body
// is the flat `{"error":"…"}` (writeJSON + map[string]string) keep that wire
// shape, only the leaked err.Error() suffix is replaced by the fixed op copy.
//
// ★ 2026-11-30 W-4 收口：与 writeInternalErr 同分类。★ **扁平 {"error":…}
//
//	形状是端点契约** ⇒ 只换状态码。
func writeInternalErrStr(w http.ResponseWriter, op string, err error) {
	slog.Error("admin handler internal error", "op", op, "caller", slogCaller(), "err", err)
	respPkg.WriteJSON(w, httperr.Classify(err).Status(), map[string]string{"error": op})
}

// writeInternalErrWithCode 是【带 error_code 的嵌套 JSON】形态的读路径 helper。
//
// ★ ★★ **为什么要它（★ 残余面收敛轮）★★：
// ★ `writeErrorWithCode` 的形状是
// ★ `{"error":{"code":"…","detail":"…"}}`（★ 比 writeError 多一个 code 字段）
// ★ ⇒ ★★ **它与 writeError 的形状**不同** ⇒ ★★ **不能**直接改调
// ★★ `writeInternalErr`（★ 那会把 code 字段丢掉 ⇒ **响应形状是端点契约**）★★
// ★ ⇒ ★★ ⇒ ★★ 本 helper **逐字保持**那个形状（★ 含 code 字段）★★
// ★ ★★ **只换状态码**（★ 读超时 ⇒ 503）★★。
func writeInternalErrWithCode(w http.ResponseWriter, code, op string, err error) {
	slog.Error("admin handler internal error", "op", op, "caller", slogCaller(), "err", err)
	respPkg.WriteJSONErrorWithCode(w, httperr.Classify(err).Status(), code, op, nil)
}

// ─────────────────────────────────────────────────────────────────────────────
// ★★ 写路径三态 helper（★ 2026-11-30 W-4 收口轮**自查**补的第二批）
//
// ★★ **为什么需要它们（★ 本轮抓到的真缺陷）**：★★
//
// writeInternalErr 的 43 个**写路径**调用点（★ INSERT/UPDATE/DELETE/COMMIT
// 的 ctx 到期）原先也落 503 ⇒ ★★ 503 在本仓的约定里就是「**可重试**」
// （★ 见 domains/dispatch/errors.go:42/122 的「503 + Retry-After」表述）
// ⇒ ⇒ ★★ **主动诱导客户端重试一次可能已经提交的非幂等写** ⇒ ⇒ ★★
// ★★ ⇒ **重复写 / 状态错乱** ⇒ ⇒ ★★ ⇒ **这比「读超时记 500」更严重**
// ★★ （后者只是分类不准，★ 前者会**改坏数据**）⇒ ⇒ ★★ 必须修。
//
// ★★ **判据怎么挂（★ 与本轮的核心方法论一致）**：★★
// 判据挂在 **err 的来源**上（这次是「err 来自写调用还是读调用」），
// ★★ **不是**挂在 op 字符串上 ⇒ ⇒
//
//	-写路径的 err（Exec/Commit 的 ctx 到期）⇒ 落 **500**（不承诺可重试）；
//	- 读路径的 err（Query/QueryRow 的 ctx 到期）⇒ 落 **503**（可安全重试）。
//
// ★★ **这三个 helper 的形状与 writeInternalErr* **逐字相同**（★ 形状是端点契约）：
// ★★ writeInternalWriteErr ⇒ 嵌套 JSON ｜ writeInternalWriteErrStr ⇒ 扁平 JSON
// ｜ writeInternalWriteTextErr ⇒ text/plain ⇒ ⇒ **只换状态码**。
//
// ★★ **落地方式**：★ 写路径调用点**改调**这三个 helper（★ 不是给现有 helper
// ★★ 加参数 —— ★ 加参数要动 683 个调用点，★ 而写路径只有 43 个）★★
// ⇒ ⇒ ★★ **改动面小、语义明确、可被门守住**。
func writeInternalWriteErr(w http.ResponseWriter, op string, err error) {
	slog.Error("admin handler internal error", "op", op, "caller", slogCaller(), "err", err)
	respPkg.WriteJSONError(w, httperr.StatusWriteFor(err), op, nil)
}

// writeInternalWriteErrStr is the flat-JSON twin of writeInternalWriteErr.
//
// ★ 形状与 writeInternalErrStr 逐字相同（扁平 {"error":op} 是端点契约）。
func writeInternalWriteErrStr(w http.ResponseWriter, op string, err error) {
	slog.Error("admin handler internal error", "op", op, "caller", slogCaller(), "err", err)
	respPkg.WriteJSON(w, httperr.StatusWriteFor(err), map[string]string{"error": op})
}

// writeInternalWriteTextErr is the text/plain twin of writeInternalWriteErr.
//
// ★ 形状与 writeInternalTextErr 逐字相同（text/plain 是端点契约）。
func writeInternalWriteTextErr(w http.ResponseWriter, op string, err error) {
	slog.Error("admin handler internal error", "op", op, "caller", slogCaller(), "err", err)
	http.Error(w, op, httperr.StatusWriteFor(err))
}
