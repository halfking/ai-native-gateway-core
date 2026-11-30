package logsearch

// internal_error.go — logsearch 包的 500 响应收口 helper。
//
// ★ ★★ **为什么本包需要**一份自己的 helper（★ 2026-11-30 W-4 残余面收敛轮）★★：
//
// ★ 本包是**独立包**（★ `package logsearch`）⇒ ⇒ ★ 它**用不了** admin 包的
// ★ `writeInternalTextErr`（★ 跨包不可见）⇒ ⇒ ★★ 于是本包的「读超时 ⇒ 503」
// ★★ **收不到**分类 ⇒ ⇒ ★★ ⇒ **本包的读超时仍被记成 500**。
//
// ★ ★★ **形状契约**：★★
// ★ 本包用的是 `http.Error`（★ text/plain）⇒ ⇒ ★★ 本 helper **逐字保持**
// ★★ 那个形状（★ `http.Error` 的 "msg\n" 形态），★★ **只换状态码**。

import (
	"log/slog"
	"net/http"

	"github.com/kaixuan/llm-gateway-go/internal/httperr"
)

// writeInternalTextErr 落「统一 500 收口」的响应：★ 读超时 ⇒ 503 / 取消 ⇒
// 499 / 其余 ⇒ 500。★ **形状与 http.Error 逐字相同**。
func writeInternalTextErr(w http.ResponseWriter, op string, err error) {
	slog.Error("logsearch handler internal error", "op", op, "err", err)
	http.Error(w, op, httperr.Classify(err).Status())
}
