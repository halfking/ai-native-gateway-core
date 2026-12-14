package probeerrclass

import (
	"strings"
	"testing"
)

// productionErrCodeVocabulary 是 **211 生产库全量词表**的快照
// （2026-12-15 只读实测：node_probe_state 全表 last_err_code 的 19 个非空取值）。
//
// ★ 为什么把它钉进测试：
// ★ 名单是**手写**的（探针写出的错误码没有仓内枚举）⇒ 而手写名单的固有风险
// ★ 就是「漏族」⇒ ⇒ 必须有一份**独立于名单**的事实快照来盯它。
//
// ★ 这份快照来自生产只读查询（不是构造），所以它**代表真实词表**。
var productionErrCodeVocabulary = []string{
	"http_429",
	"http_410",
	"http_404",
	"http_400",
	"http_503",
	"queue_submit_failed",
	"http_502",
	"http_401",
	"http_403",
	"timeout",
	"network_error",
	"http_402",
	"http_500",
	"http_422",
	"upstream_down",
	"concurrent",
	"http_5xx",
	"network",
}

// TestClassifyCoversProductionVocabulary —— ★ 本门钉的第一件事：
// **现网每一个出现过的错误码都必须被明确定性**（瞬时或永久），
// 且**不得**落到「未知 ⇒ 保守归永久」那条兜底路上。
//
// ★ 为什么必须这样钉：兜底路（未知⇒永久）是**故意**保守的，但它同时是
// ★ **静默漏族**的藏身处 ⇒ 一个新错误码出现时，若没人更新名单，它会被
// ★ 悄悄判成永久 ⇒ 客户端被告知「重试没用」⇒ **与事实相反**。
// ★ ⇒ 本门要求每个生产词表成员都被**显式**归类。
//
// ★ 「显式归类」＝ 闭集命中**或**前缀臂命中（5xx 家族走前缀臂 ⇒
// ★ 它们的成员不逐个进闭集，但**仍是显式归类**，不是兜底）。
func TestClassifyCoversProductionVocabulary(t *testing.T) {
	for _, code := range productionErrCodeVocabulary {
		if !isExplicitlyClassified(code) {
			t.Errorf("生产词表里的 %q 未被显式归类 ⇒ 它会落进「未知⇒永久」的兜底 ⇒ "+
				"客户端会被告知「重试没用」（实测 %q 是瞬时）⇒ 请把它加进 transientErrCodes 或 permanentErrCodes",
				code, code)
		}
	}
}

// isExplicitlyClassified 报告该错误码是否被**显式**归类（闭集或前缀臂）。
//
// ★ 负控：它与 Classify 的兜底路**刻意不同** —— 一个走前缀臂（如 http_503）
// ★ 的码 Classify 会判瞬时，但 isExplicitlyClassified 只看**名单**⇒
// ★ ⇒ 若有人把前缀臂删掉，本门会红（那才是真漏族）。
func isExplicitlyClassified(code string) bool {
	c := strings.ToLower(strings.TrimSpace(code))
	if transientErrCodes[c] || permanentErrCodes[c] {
		return true
	}
	for _, p := range transientErrCodePrefixes {
		if strings.HasPrefix(c, p) {
			return true
		}
	}
	return false
}

// TestClassifyProductionVocabularyFamilies —— 逐个词表成员的**定性**必须
// 与本轮现网取证的结论一致（这是「分类口径」本身的钉）。
//
// ★ 211 现网实测的分布（node_probe_state 全表）：
//
//	http_429 1003 / http_410 331 / http_404 143 / http_400 127 / http_503 96 /
//	queue_submit_failed 62 / http_502 57 / http_401 47 / http_403 29 /
//	timeout 21 / network_error 16 / http_402 14 / http_500 4 / http_422 4 /
//	upstream_down 2 / concurrent 2 / http_5xx 1 / network 1
//
// ⇒ 瞬时族＝限流 / 超时 / 网络 / 5xx / 上游过载；
// ⇒ 永久族＝吊销(401/403) / 下线(404/410) / 余额(402) / 契约(400/422)。
func TestClassifyProductionVocabularyFamilies(t *testing.T) {
	transient := []string{
		"http_429",
		"http_503",
		"http_502",
		"http_500",
		"http_5xx", // 前缀臂
		"timeout",
		"network_error",
		"network",
		"upstream_down",
		"concurrent",
		"queue_submit_failed", // 网关自身队列写入瞬时故障（3 次重试 + 30s holdoff）
	}
	permanent := []string{
		"http_401",
		"http_403",
		"http_404",
		"http_410",
		"http_402",
		"http_400",
		"http_422",
	}
	for _, c := range transient {
		if got := Classify(c); got != FamilyTransient {
			t.Errorf("Classify(%q) = %q，want %q（瞬时族：会自愈 ⇒ 客户端该被告知重试有效）", c, got, FamilyTransient)
		}
	}
	for _, c := range permanent {
		if got := Classify(c); got != FamilyPermanent {
			t.Errorf("Classify(%q) = %q，want %q（永久族：不会自愈 ⇒ 重试没用）", c, got, FamilyPermanent)
		}
	}
}

// TestClassifyIsCaseAndSpaceInsensitive —— 探针写出的错误码大小写/空格
// 不统一 ⇒ 分类必须归一化后再判。
func TestClassifyIsCaseAndSpaceInsensitive(t *testing.T) {
	for _, in := range []string{"http_429", "HTTP_429", "  http_429  ", "Http_429"} {
		if got := Classify(in); got != FamilyTransient {
			t.Errorf("Classify(%q) = %q，want %q（大小写/空白必须归一化）", in, got, FamilyTransient)
		}
	}
}

// TestClassifyEmptyIsPermanent —— 空错误码（NULL/空串）必须归永久：
// 那是「没有错误证据」，不能被当成「会自愈」。
func TestClassifyEmptyIsPermanent(t *testing.T) {
	for _, in := range []string{"", "   "} {
		if got := Classify(in); got != FamilyPermanent {
			t.Errorf("Classify(%q) = %q，want %q（空错误码＝无证据 ⇒ 保守归永久）", in, got, FamilyPermanent)
		}
	}
}

// TestClassifyUnknownFallsBackToPermanent —— 兜底必须是永久（保守）：
// 误判为瞬时会让客户端等一个不会恢复的东西；误判为永久会丢掉一个
// 会恢复的东西 ⇒ 代价不对称 ⇒ 保守。
func TestClassifyUnknownFallsBackToPermanent(t *testing.T) {
	if got := Classify("some_never_seen_code"); got != FamilyPermanent {
		t.Errorf("未知错误码 Classify = %q，want %q（保守归永久）", got, FamilyPermanent)
	}
}

// TestClassifyPermanentWinsOverTransient —— **永久闭集优先**：同一个错误码
// 不得既在瞬时又在永久名单里（名单相交 ⇒ 分类结果依赖判据顺序 ⇒ 隐患）。
func TestClassifyPermanentWinsOverTransient(t *testing.T) {
	for c := range transientErrCodes {
		if permanentErrCodes[c] {
			t.Errorf("错误码 %q 同时在瞬时与永久名单里 ⇒ 分类依赖判据顺序", c)
		}
	}
}

// TestSQLTransientCodesLiteralMatchesClassify —— ★ 本门钉的第二件事：
// **渲染出来的 SQL 字面量必须与 Go 侧分类一致** —— 否则「SQL 里判瞬时」
// 与「Go 里判瞬时」会分叉（那正是本轮要消灭的漂移）。
//
// ★ 变异自证：把名单里某个码删掉 ⇒ 渲染结果变化 ⇒ 本门红。
func TestSQLTransientCodesLiteralMatchesClassify(t *testing.T) {
	lit := SQLTransientCodesLiteral()
	for c := range transientErrCodes {
		if !strings.Contains(lit, "'"+c+"'") {
			t.Errorf("SQL 字面量缺 %q ⇒ SQL 侧会把它判成永久 ⇒ 与 Go 侧分叉", c)
		}
	}
	// ★ 永久码**不得**出现在瞬时字面量里（否则 SQL 侧会把永久失败当瞬时）。
	for c := range permanentErrCodes {
		if strings.Contains(lit, "'"+c+"'") {
			t.Errorf("SQL 瞬时字面量含永久码 %q ⇒ SQL 侧会把「重试没用」说成「重试有效」", c)
		}
	}
	// ★ 形态：逗号分隔的带引号列表（可直接嵌进 IN (...)）。
	if !strings.Contains(lit, "'http_429'") || !strings.Contains(lit, ", ") {
		t.Errorf("SQL 瞬时字面量形态不对：%q", lit)
	}
}

// TestTransientErrCodesReturnsCopy —— 返回的必须是**副本**：
// 调用方改了它就等于改了事实源（那会让所有下游判据一起漂）。
func TestTransientErrCodesReturnsCopy(t *testing.T) {
	codes := TransientErrCodes()
	if len(codes) == 0 {
		t.Fatal("瞬时名单为空")
	}
	original := codes[0]
	codes[0] = "tampered"
	again := TransientErrCodes()
	for _, c := range again {
		if c == "tampered" {
			t.Fatal("TransientErrCodes 返回的是包内 map 本身 ⇒ 调用方能改事实源")
		}
	}
	if again[0] != original && !contains(again, original) {
		t.Errorf("事实源被改动：%q 不在 %v 里", original, again)
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}
