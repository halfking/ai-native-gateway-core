package sessionanalytics

// internal_error.go — sessionanalytics 包的 500 响应收口 helper。
//
// ★ ★★ **为什么本包需要**一份自己的 helper（★ 2026-11-30 W-4 残余面收敛轮）★★：
//
// ★ 本包的处理器是**独立包**（★ `package sessionanalytics`）⇒ ⇒ ★ 它**用不了**
// ★ admin 包里的 `writeInternalErr`（★ 跨包不可见）⇒ ⇒ ★★ 于是本包的
// ★ 「读超时 ⇒ 503」这条**收不到**分类 ⇒ ⇒ ★★ ⇒ **本包的读超时仍被记成 500**。
//
// ★ ★★ **形状契约**：★★
// ★ 本包用的 `writeError` 与 admin 包**同形**（★ 嵌套
// ★ `{"error":{"detail":…}}`）⇒ ⇒ ★★ 本 helper **逐字保持**那个形状，
// ★★ **只换状态码**（★ 读超时 ⇒ 503 / 客户端取消 ⇒ 499 / 其余 ⇒ 500）。

import (
	"log/slog"
	"net/http"

	"github.com/kaixuan/llm-gateway-go/internal/httperr"
	respPkg "github.com/kaixuan/llm-gateway-go/internal/response"
)

// writeInternalErr 落「统一 500 收口」的响应：★ 读超时 ⇒ 503 / 取消 ⇒ 499 /
// 其余 ⇒ 500。★ **形状与 writeError 逐字相同**。
func writeInternalErr(w http.ResponseWriter, op string, err error) {
	slog.Error("sessionanalytics handler internal error", "op", op, "err", err)
	respPkg.WriteJSONError(w, httperr.Classify(err).Status(), op, nil)
}
