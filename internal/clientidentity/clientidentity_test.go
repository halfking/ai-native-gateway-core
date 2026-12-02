package clientidentity

// clientidentity_test.go —— 「客户端身份」口径的判据（2026-12-02 轮）。
//
// ★ 这道门测什么：
//
//	「Top 5 客户端」卡片此前按 `client_model` 分组 ⇒ 而那列存的是**客户端请求的
//	那个模型名**（不是客户端身份）⇒ ⇒ 卡片显示的其实是「Top 5 模型」
//	（实测 211 现役：top_clients 与 top_models 几乎逐条一样）
//	⇒ ⇒ 客户端身份必须取自 **agent_name**（仓内规范客户端标识）。
//
// ★ 三类判据：
//
//	① **形状**：必须以 agent_name 为主；不得用 client_model（模型名）；
//	   不得用 client_protocol（协议）；必须有 'unknown' 兜底。
//	② **可进格式串**：表达式会被拼进 fmt.Sprintf 的**格式串**位置
//	   （过滤侧：fmt.Sprintf("%s = $%d", expr, idx)）⇒ 它**绝不能**含 '%'。
//	③ **两档的可用列**：
//	   · 完整档（canonical 视图 / 会话族原生源）**有** client_profile；
//	   · 精简档（request_metrics 投影）**没有** ⇒ 引用它会 42703 ⇒ 端点 500。

import (
	"strings"
	"testing"
)

func TestExprShape(t *testing.T) {
	for _, alias := range []string{"rl", "r", ""} {
		expr := Expr(alias)
		if !strings.Contains(expr, "agent_name") {
			t.Errorf("alias=%q 客户端身份表达式必须以 agent_name 为主，实际：%s", alias, expr)
		}
		if strings.Contains(expr, "client_model") {
			t.Errorf("alias=%q 客户端身份表达式不得含 client_model（那是模型名），实际：%s", alias, expr)
		}
		if strings.Contains(expr, "client_protocol") {
			t.Errorf("alias=%q 客户端身份表达式不得含 client_protocol（那是协议），实际：%s", alias, expr)
		}
		if !strings.Contains(expr, "'unknown'") {
			t.Errorf("alias=%q 客户端身份表达式必须有 'unknown' 兜底，实际：%s", alias, expr)
		}
	}
}

// ★ 别名必须**真的**被替换掉（模板里有三处别名 ⇒ 漏一处就是「两个别名混用」）。
func TestExprReplacesAliasEverywhere(t *testing.T) {
	expr := Expr("r")
	if strings.Contains(expr, "%[1]s") {
		t.Errorf("Expr 渲染后不得残留模板占位符，实际：%s", expr)
	}
	if strings.Contains(expr, "rl.") {
		t.Errorf("Expr(\"r\") 不得出现别处的别名 rl.，实际：%s", expr)
	}
	// ★ 完整档有**三段**兜底 ⇒ agent_name 命中即短路 ⇒ 计数应为 3 段 COALESCE。
	if got := strings.Count(expr, "NULLIF("); got != 3 {
		t.Errorf("完整档应有 3 段 NULLIF 兜底（agent/profile/identity），实得 %d：%s", got, expr)
	}
}

// ★ 表达式会被拼进 fmt.Sprintf 的**格式串**位置 ⇒ 绝不能含 '%'。
func TestExprIsSafeToSprintf(t *testing.T) {
	for _, expr := range []string{Expr("rl"), Expr("r"), Expr(""), ExprSlim("rl"), ExprSlim(""), ExprSlim("r")} {
		if strings.Contains(expr, "%") {
			t.Errorf("客户端身份表达式不得含 '%%'（它会被拼进 Sprintf 的格式串），实际：%s", expr)
		}
	}
}

// ★ 两档的差异**只在 client_profile 那一段** ⇒ 对「有 agent_name 的行」口径一致。
func TestSlimTierDropsOnlyClientProfile(t *testing.T) {
	full := Expr("rl")
	slim := ExprSlim("rl")
	if !strings.Contains(full, "client_profile") {
		t.Error("完整档必须有 client_profile 兜底（canonical 视图有这一列）")
	}
	if strings.Contains(slim, "client_profile") {
		t.Error("精简档不得含 client_profile（request_metrics 投影没有这一列 ⇒ 引用它会 42703）")
	}
	// ★ 精简档的其余部分必须与完整档**逐字相同**（去掉 client_profile 那一段）
	//   ⇒ ⇒ 两档对「有 agent_name 的行」口径完全一致。
	stripped := strings.Replace(full, "NULLIF(rl.client_profile, ''), ", "", 1)
	if stripped != slim {
		t.Errorf("精简档必须等于完整档去掉 client_profile 那一段\n完整档去掉后：%s\n精简档：      %s", stripped, slim)
	}
}

// ★ 精简档仍然要有 agent_name 与 identity_hash 两段兜底。
func TestSlimTierKeepsAgentAndIdentity(t *testing.T) {
	slim := ExprSlim("rl")
	if !strings.Contains(slim, "agent_name") {
		t.Error("精简档必须以 agent_name 为主")
	}
	if !strings.Contains(slim, "identity_hash") {
		t.Error("精简档必须有 identity_hash 兜底（agent_name 缺失时仍要能区分客户端）")
	}
	if got := strings.Count(slim, "NULLIF("); got != 2 {
		t.Errorf("精简档应有 2 段 NULLIF 兜底（agent/identity），实得 %d：%s", got, slim)
	}
}

// ★ identity_hash 只取**前 8 位**（与实时拓扑页 clientKeyOf 同款）。
func TestIdentityHashIsTruncatedTo8(t *testing.T) {
	for _, expr := range []string{Expr("rl"), ExprSlim("rl")} {
		if !strings.Contains(expr, "LEFT(NULLIF(rl.identity_hash, ''), 8)") {
			t.Errorf("identity_hash 必须取前 8 位（与 clientKeyOf 同款），实际：%s", expr)
		}
	}
}

// ★ 无别名形态（request_metrics 投影）不得残留「别名.」前缀。
func TestNoAliasFormHasNoDottedPrefix(t *testing.T) {
	for _, expr := range []string{Expr(""), ExprSlim("")} {
		if strings.Contains(expr, ".agent_name") || strings.Contains(expr, ".identity_hash") {
			t.Errorf("无别名形态不得残留点号前缀，实际：%s", expr)
		}
	}
}
