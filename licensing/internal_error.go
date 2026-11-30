package licensing

// internal_error.go — licensing 包 500 响应收口 helper（R74 审计轮）。
//
// 与 admin/internal_error.go（R72 L4）/ fault/internal_error.go 同源模式：
// 客户端只见固定 op 文案，真实错误带调用点锚点进 slog。pgx/驱动内部错误
// 串（SQL/DSN/路径）不再到达客户端。

import (
	"log/slog"
	"path"
	"runtime"
	"strconv"

	"github.com/labstack/echo/v5"

	"github.com/kaixuan/llm-gateway-go/internal/httperr"
)

func slogCallerLicensing() string {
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

// writeInternalErr responds 500 with the fixed op copy (same flat
// {"error": op} wire shape the licensing admin API already uses) and logs
// the real error server-side. op must be static text — never compose
// err.Error() into it.
//
// ★ 2026-11-30 W-4 收口：与 admin/internal_error.go 同款分类
// （客户端取消 ⇒ 499 / 读超时 ⇒ 503 / 其余 ⇒ 500）。
// ★ **echo 版签名与 admin 版不同**（c *echo.Context vs http.ResponseWriter）
//   ⇒ 改法不能照抄，但**分类语义必须逐字一致** ⇒ 判定收敛到
//   internal/httperr 一处（三个包各写一份必然漂移）。
// ★ **扁平 {"error":op} 形状是端点契约** ⇒ 只换状态码。
func writeInternalErr(c *echo.Context, op string, err error) error {
	slog.Error("licensing handler internal error", "op", op, "caller", slogCallerLicensing(), "err", err)
	return c.JSON(httperr.Classify(err).Status(), map[string]string{"error": op})
}

// writeInternalWriteErr 是**写路径**版（★ 2026-11-30 W-4 收口轮自查补的第二批）。
//
// ★★ **为什么需要它（★ 真缺陷）**：★★
// 写路径（Activate / CreateOfflineRequest / ApproveOfflineRequest…）的
// ctx 到期 ⇒ **服务端不知道这次写提交了没有** ⇒ ⇒ ★★ 落503 会**主动
// 诱导客户端重试一次可能已经成功的非幂等写** ⇒ ⇒ ★★ ⇒重复写 ⇒ ⇒
// ★★ ⇒ **比「读超时记 500」更严重**（后者分类不准，★ 前者改坏数据）。
//
// ⇒写路径超时一律落 **500**（=既有行为，语义不变，★ 不承诺可重试）。
// ★★ 形状与 writeInternalErr **逐字相同**（★ 扁平 {"error":op} 是端点契约）。
func writeInternalWriteErr(c *echo.Context, op string, err error) error {
	slog.Error("licensing handler internal error", "op", op, "caller", slogCallerLicensing(), "err", err)
	return c.JSON(httperr.StatusWriteFor(err), map[string]string{"error": op})
}
