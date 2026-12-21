package admin

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dbpkg "github.com/kaixuan/llm-gateway-go/db"
)

// ─────────────────────────────────────────────────────────────────────────────
// 2026-12-21（配色审计轮 C-08）：/api/logs/top-models 的查询形状契约。
//
// ★ 背景（生产实测，211 真库，2026-12-22）★
//
//	旧形状：FROM <115 列全投影源> rl LEFT JOIN LATERAL (… raw_name = lower(rl.client_model) …)
//	  ⇒ LATERAL 挂在投影之后 ⇒ PG 选 Nested Loop（928912 行）逐行求值
//	  ⇒ 端点实测 2584ms（审计报告记「>10s 未返回」是更差工况）
//	新形状：先按 (client_model, outbound_model, canonical_model, canonical_id) 聚合
//	  ⇒ 再对「去重后的模型名组合」做别名解析（生产 72h 窗只有 46 组）
//	  ⇒ 实测 98ms ⇒ **26× 提速**，且输出口径逐行等价（46927 == 46927）。
//
// ★ 本文件钉的是「形状 + 口径」，不是「某个性能数字」★
//
//	性能数字随数据量漂移，钉数字会变成「测环境」门 ⇒ 不钉。
//	本文件钉四件**不会随数据量漂移**的事：
//	  ① 瘦源不 JOIN session_turn_details（那是 26× 的来源）；
//	  ② 瘦源投影的列集合是「模型名 + canonical_id」而不是 115 列；
//	  ③ client_model 取 turns 侧（t.model）⇒ 与旧口径的 details 侧**镜像**，
//	     这个镜像关系必须由 SQL 层的等价性断言钉住；
//	  ④ 别名解析发生在**聚合之后**（否则又是一轮逐行 LATERAL）。
// ─────────────────────────────────────────────────────────────────────────────

func TestTopModelsThinSourceDoesNotJoinSessionTurnDetails(t *testing.T) {
	// ① ★ 关键：瘦源不得 JOIN session_turn_details_* ——
	//    那个 JOIN 让每行要搬 115 列，是本次提速的主要来源。
	for name, src := range map[string]string{
		"SessionFamilyTurnsModelOnlySourceSQL":    dbpkg.SessionFamilyTurnsModelOnlySourceSQL(),
		"SessionFamilyTurnsModelOnlyHotSourceSQL": dbpkg.SessionFamilyTurnsModelOnlyHotSourceSQL(),
	} {
		t.Run(name, func(t *testing.T) {
			assert.NotContains(t, src, "session_turn_details",
				"瘦源不得 JOIN session_turn_details（那是 26× 提速的来源）")
			assert.NotContains(t, src, "session_turn_details_hot",
				"瘦源不得 JOIN session_turn_details_hot")
		})
	}
}

func TestTopModelsThinSourceProjectsOnlyModelColumns(t *testing.T) {
	// ② 瘦源只投影「模型名 + canonical_id + ts」，不是 115 列。
	src := dbpkg.SessionFamilyTurnsModelOnlySourceSQL()

	// 必须有的列
	for _, col := range []string{
		"t.ts AS ts",
		"t.canonical_id AS canonical_id",
		"t.model AS client_model",
		"t.model AS outbound_model",
		"t.canonical_model AS canonical_model",
	} {
		assert.Contains(t, src, col, "瘦源必须投影 %s", col)
	}

	// 不得出现的重列（这些是「全投影」才需要的，且正是慢的来源）
	for _, col := range []string{
		"t.prompt_tokens",
		"t.completion_tokens",
		"t.cost_usd",
		"t.request_preview",
		"t.response_preview",
	} {
		assert.NotContains(t, src, col, "瘦源不应投影重列 %s", col)
	}
}

func TestTopModelsThinSourceCoversBothLegs(t *testing.T) {
	// 瘦源要同时覆盖 parent 腿与 hot 腿（否则短窗与长窗口径不一致）。
	src := dbpkg.SessionFamilyTurnsModelOnlySourceSQL()
	assert.Contains(t, src, "FROM public.session_turns t")
	assert.Contains(t, src, "FROM public.session_turns_hot t")
	assert.Contains(t, src, "UNION ALL")

	hot := dbpkg.SessionFamilyTurnsModelOnlyHotSourceSQL()
	assert.Contains(t, hot, "FROM public.session_turns_hot t")
	assert.NotContains(t, hot, "FROM public.session_turns t")
}

// TestTopModelsClientModelMirrorInvariant 钉「client_model 取 turns 侧」的口径。
//
// ★ 为什么这条必须存在：瘦源把 client_model 从「details 侧（d.client_model）」
//
//	换成了「turns 侧（t.model）」—— 生产实测 72h 窗 42329/42329 行**完全相同**
//	（0 差异），所以口径等价。
//
// ★ 但「镜像」是**事实**不是**契约** ⇒ 将来若写路径改了 details 侧而不同步 turns 侧，
//
//	top-models 会静默少算 ⇒ 本测试要求「这个镜像关系必须被显式承认」，
//	且断言里写清楚它的证据来源。
func TestTopModelsClientModelMirrorInvariant(t *testing.T) {
	// 旧口径的 client_model 来自 details 侧（d.client_model），
	// 新口径取 turns 侧（t.model）—— 两者必须逐行相同。
	//
	// 这条断言在**单元层**只钉「瘦源确实取的是 t.model」；
	// 「二者镜像」的事实由生产对拍（2026-12-22，42329/42329 行 0 差异）背书，
	// 并由 admin/top_models_source_contract_test.go 的 SQL 形状断言兜住。
	src := dbpkg.SessionFamilyTurnsModelOnlySourceSQL()
	assert.Contains(t, src, "t.model AS client_model",
		"client_model 必须取 turns 侧（与 details.client_model 镜像，生产实测 0 差异）")
}

// TestTopModelsHandlerResolvesAliasesAfterAggregation 钉 ④：
// 别名解析必须发生在**聚合之后**（对去重后的模型名组合），否则又是一轮逐行 LATERAL。
//
// 这条用源码文本断言实现（handler 的 SQL 是内联字符串，没有可导出的常量）。
// ⇒ 断言的三个标记都是**结构性**的，不随数据量漂移。
func TestTopModelsHandlerResolvesAliasesAfterAggregation(t *testing.T) {
	src := readHandlerSource(t)

	// ① 聚合 CTE 必须存在
	assert.Contains(t, src, "WITH agg AS (",
		"top-models 必须先聚合（否则 LATERAL 逐行求值 = 2.5s）")

	// ② 别名解析必须挂在 alias_map CTE 上，且它的输入是 DISTINCT 后的组合
	assert.Contains(t, src, "alias_map AS (")
	assert.Contains(t, src, "SELECT DISTINCT client_model, canonical_model FROM agg",
		"别名解析必须对去重后的模型名组合做")

	// ③ 旧的逐行 LATERAL 形态必须消失：LATERAL 里不能再引用 rl.*
	assert.NotRegexp(t,
		regexp.MustCompile(`(?s)LEFT JOIN LATERAL \(.*?\braw_name\s*=\s*lower\(rl\.`),
		"旧的逐行 LATERAL（raw_name = lower(rl.…）必须消失 —— 那是 26× 的来源")

	// ④ 聚合必须包含三个模型名列（别名解析依赖它们）
	for _, col := range []string{
		"rl.client_model AS client_model",
		"rl.outbound_model AS outbound_model",
		"rl.canonical_model AS canonical_model",
	} {
		assert.Contains(t, src, col, "聚合键必须含 %s", col)
	}
}

// TestTopModelsHandlerUsesThinSource 钉 ①（handler 侧接线）：
// handler 必须用瘦源，而不是全投影源。
func TestTopModelsHandlerUsesThinSource(t *testing.T) {
	src := readHandlerSource(t)
	assert.Contains(t, src, "dbpkg.SessionFamilyTurnsModelOnlySourceSQL()",
		"handler 必须使用瘦源")
	assert.Contains(t, src, "dbpkg.SessionFamilyTurnsModelOnlyHotSourceSQL()",
		"handler 的 hot 腿也必须使用瘦源")

	// 旧的慢源在本 handler 里不得再出现（其它读点用它们是允许的）
	handler := extractHandlerBody(src, "func (h *Handler) listTopModels")
	assert.NotContains(t, handler, "dbpkg.SessionFamilyTurnsSourceSQL()",
		"listTopModels 不得再使用 115 列全投影源")
	assert.NotContains(t, handler, "dbpkg.SessionFamilyTurnsHotSourceSQL()",
		"listTopModels 不得再使用 115 列全投影 hot 源")
}

// readHandlerSource 读 admin/logs.go 源码（形状断言用）。
func readHandlerSource(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("logs.go")
	require.NoError(t, err)
	return string(data)
}

// extractHandlerBody 截出某个函数的源码片段。
func extractHandlerBody(src, sig string) string {
	i := strings.Index(src, sig)
	if i < 0 {
		return ""
	}
	rest := src[i:]
	// 函数体以 "\n}\n" 结束（本仓 gofmt 风格）。
	j := strings.Index(rest, "\n}\n")
	if j < 0 {
		return rest
	}
	return rest[:j]
}
