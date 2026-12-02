package admin

// ranking_client_identity.go —— 「客户端」维度的**共享身份表达式**（2026-12-02 轮）。
//
// ★ 口径的**唯一真相**在 internal/clientidentity（那一包是跨读面的单一真相）；
//   本文件只是 admin 侧的**薄封装**（带 admin 惯用的表别名形态）：
//   · rl = canonical 视图 request_logs_with_current_month（v1 排行 / 日志过滤）
//   · r  = 会话族原生源（db.SessionFamilyTurnsSourceSQL，用量趋势明细档）
//
// ★ 缺陷背景与口径推导见 internal/clientidentity 的包头注释（那里是唯一的
//   说明书 ⇒ 两处各写一份 = 两处会漂移）。
//
// ★ 排行侧（GROUP BY）与过滤侧（WHERE）**都**从这里取 ⇒ 改一处必须想到另一处
//   （静态门 logs_ranking_dimension_filters_test.go 钉住这件事）。

import (
	"github.com/kaixuan/llm-gateway-go/internal/clientidentity"
)

// clientIdentityExprAs 按表别名渲染客户端身份表达式（**完整档**）。
//
// ★ 返回值**不含 '%'** ⇒ 可安全进 fmt.Sprintf 的参数位。
func clientIdentityExprAs(alias string) string {
	return clientidentity.Expr(alias)
}

// clientIdentityExprSlimAs 按表别名渲染客户端身份表达式（**精简档**）。
//
// ★ 精简档用于**没有 client_profile 列**的读面（request_metrics 投影）。
func clientIdentityExprSlimAs(alias string) string {
	return clientidentity.ExprSlim(alias)
}

// clientIdentityExpr 是 canonical 视图（别名 rl）形态（完整档）。
func clientIdentityExpr() string {
	return clientIdentityExprAs("rl")
}

// clientIdentityExprFor 按别名取客户端身份表达式（rl 走既有常量形态）。
//
// ★ 与 dimensionIdentityExprFor 逐字同款 ⇒ 两个维度族调用点形状一致。
func clientIdentityExprFor(alias string) string {
	if alias == "rl" {
		return clientIdentityExpr()
	}
	return clientIdentityExprAs(alias)
}
