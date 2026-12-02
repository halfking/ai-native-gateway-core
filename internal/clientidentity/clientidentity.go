// Package clientidentity —— 「客户端身份」的**唯一真相**（2026-12-02 轮）。
//
// # 这道包补的是哪个缺陷
//
// `/admin/usage-trends` 的「Top 5 客户端」卡片此前按 **`client_model`** 分组，
// 而 `client_model` 列存的是**客户端请求的那个模型名**（不是客户端身份）：
//
//	211 现役实测（top-rankings v2 端点，2026-11-26 ~ 12-02 窗口）：
//	  top_clients = ["claude-sonnet-5-5", "claude-opus-5-5", "claude-sonnet-5",
//	                 "glm-5.3-flash", "minimax-m3"]
//	  top_models  = ["claude-sonnet-5-5", "claude-opus-5-5", "claude-sonnet-5",
//	                 "glm-5.3-flash", "MiniMax-M3"]
//	⇒ ⇒ **两张卡片几乎逐条一样** ⇒ 「Top 5 客户端」显示的其实是「Top 5 模型」
//	⇒ ⇒ 卡片标题与数据**语义不符**（用户可见缺陷）。
//
// ★ 这不是「模型名填错了」，而是**维度选错了**：客户端身份在 `agent_name`
//
//	（zcode / go-client / minimax-code / pi / curl / …），不在 `client_model`。
//
// # 为什么要有这一层（跨包的单一真相）
//
// 客户端身份要出现在**四个读面**上，而它们的**可用列不同**：
//
//	读面                                    读的是                                    可用身份列
//	────────────────────────────────────────────────────────────────────────────────
//	canonical 视图 / 会话族原生源（admin）    request_logs_with_current_month /         agent_name, client_profile,
//	                                        session_turns(+details)                  identity_hash
//	request_metrics 投影（domains/metrics）    request_metrics_projection                agent_name, identity_hash
//
// ⇒ ⇒ 各写一份表达式 = 各写一份就会漂移 ⇒ ⇒ **一个包、两档模板**：
//
//	· Expr（完整档）：agent_name → client_profile → identity_hash 前 8 位 → unknown
//	· ExprSlim（精简档）：agent_name → identity_hash 前 8 位 → unknown
//
// ★ 两档对「有 agent_name 的行」口径**完全一致**（agent_name 命中即短路，
//
//	后续段不参与）⇒ 卡片（读 request_metrics 投影）与点进去的列表
//	（读 canonical 视图）**逐条对得上**。
//
// # 取值顺序的由来（= 实时拓扑页 liveTopology 的 clientKeyOf 同款）
//
//	agent_name → client_profile → identity_hash 前 8 位 → 'unknown'
//
//	· agent_name：客户端**类型**（zcode / claude-code / cursor / curl / …）
//	  ⇒ 与仓内 internal/clienttype.Normalize 的规范词表同款；
//	  ⇒ 与实时拓扑页 clientKeyOf **优先**取的那一列同款 ⇒ 两页口径一致。
//	· client_profile：客户端**画像**（identity 包算出的指纹；现网值 'default'）。
//	· identity_hash：客户端**实例**指纹（同一类型的不同安装 ⇒ 不同 hash）
//	  ⇒ 只取**前 8 位**（与 clientKeyOf 的 identity.slice(0, 8) 同款）。
//
// ★ 为什么**不**用 identity_hash 当首选：它是**实例**级，前 8 位对用户无意义；
//
//	而「Top 5 客户端」要回答「**谁**在用我」⇒ 类型级（agent_name）更可读。
//
// ★ 为什么**不**用 client_ip：IP 会随网络环境变化（NAT / 移动网络）
//
//	⇒ 同一个客户端在不同时间会是不同的「客户端」⇒ 排行会自我分裂。
//
// ★ 为什么**不**用 client_protocol：它是**协议**不是客户端
//
//	（实测值只有 openai-chat / anthropic-messages / openai-responses 三种
//	⇒ 当身份用会把「所有用 OpenAI 协议的客户端」塌成一行）⇒ 排除。
//
// # 覆盖率实测（211 现役，2026-12-02）
//
//	· canonical 视图近 30 天（433,466 行）：agent_name 空 = 170 行
//	  ⇒ 其中 client_profile 非空 28 行、identity_hash 非空 **0** 行
//	  ⇒ 完整档把那 170 行**全部归位**（没有一行塌成 'unknown'）。
//	· request_metrics_projection 近 30 天：agent_name 空 = 125,771 行
//	  ⇒ 且该表**没有** client_profile 列（information_schema 实测：只有
//	    agent_name / client_id / client_ip / client_model / identity_hash）
//	  ⇒ 精简档正是为它准备的（引用 client_profile 会 42703 ⇒ 端点 500）。
//
// # 口径纪律
//
// · 表达式里**绝不能**含 '%'（会被拼进 fmt.Sprintf 的格式串位置当作格式动词）
//
//	⇒ 需要拼进格式串时**走参数位**（%s），不要直接插值。
//	⇒ 本包的表达式只用 LEFT() / COALESCE() / NULLIF()，不含任何 LIKE 模式。
//
// · 排行侧（GROUP BY）与过滤侧（WHERE）**都**从这里取
//
//	⇒ 改一处必须想到另一处。
package clientidentity

import (
	"fmt"
	"strings"
)

// exprTemplate 是「客户端身份」表达式的**唯一手写副本**（完整档）。
//
// ★ %[1]s 是**表别名**（不含点）⇒ 同一份口径可以渲染到多个读面上：
//
//	· rl = canonical 视图 request_logs_with_current_month（v1 排行 / 日志过滤）
//	· r  = 会话族原生源（db.SessionFamilyTurnsSourceSQL，用量趋势明细档）
//	· ""  = 无别名（request_metrics_projection，v2 排行）
//
// ★ 用 %[1]s（带序号）而不是 %s：模板里有**多处**别名 ⇒ 序号形式才能保证
//
//	每一处都替换成同一个别名（%s 形式会按顺序消耗参数，多处会写错）。
const exprTemplate = `COALESCE(NULLIF(%[1]s.agent_name, ''), NULLIF(%[1]s.client_profile, ''), LEFT(NULLIF(%[1]s.identity_hash, ''), 8), 'unknown')`

// exprSlimTemplate 是**精简档**表达式（request_metrics 投影读面）。
//
// ★ 为什么需要单独一档：request_metrics / request_metrics_projection **没有**
//
//	client_profile 列 ⇒ 完整档表达式引用它会 **42703（column does not exist）**
//	⇒ 整个排行端点 500。
//
// ★ 而 client_id 在该读面实测**不能**当身份：agent_name 为空的行里
//
//	client_id 也恒为空（211 实测 125,771 行全部为空）⇒ 用它兜底等于没有。
//
// ★ 精简档与完整档的**差异只在 client_profile 那一段** ⇒ 其余逐字相同。
const exprSlimTemplate = `COALESCE(NULLIF(%[1]s.agent_name, ''), LEFT(NULLIF(%[1]s.identity_hash, ''), 8), 'unknown')`

// Expr 按表别名渲染客户端身份表达式（**完整档**）。
//
// ★ alias 不含点（形如 "rl" / "r"）；传 "" 得到无别名形态。
//
// ★ 返回值**不含 '%'** ⇒ 可安全进 fmt.Sprintf 的参数位。
func Expr(alias string) string {
	return render(exprTemplate, alias)
}

// ExprSlim 按表别名渲染客户端身份表达式（**精简档**）。
func ExprSlim(alias string) string {
	return render(exprSlimTemplate, alias)
}

// render 把模板里的 %[1]s 换成 alias（或去掉整段 "alias." 前缀）。
func render(tmpl, alias string) string {
	if alias == "" {
		return strings.ReplaceAll(tmpl, "%[1]s.", "")
	}
	return fmt.Sprintf(tmpl, alias)
}
