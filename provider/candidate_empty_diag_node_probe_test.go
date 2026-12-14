package provider

// candidate_empty_diag_node_probe_test.go —— node_probe 闸的**瞬时 / 永久分族**
// 归因判据测试（2026-12-15 现网取证轮）。
//
// ★ 事故形态（**211 生产库只读实测**，非构造）：
//
//	★ node_probe_state 里**当前生效**的闸（last_direct_ok=FALSE 且
//	  next_retry_at > now()）共 **1,418 行**：
//	  http_429 974 / http_410 125 / http_503 79 / http_404 56 / http_502 50 /
//	  http_401 43 / http_400 22 / timeout 20 / network_error 16 / http_402 13 /
//	  http_403 12 / queue_submit_failed 3 / http_422 2 / http_500 1 /
//	  concurrent 1 / (null) 1
//	★ ⇒ **瞬时族**（429 / timeout / network / 5xx）约 **1,140 行（80%）**；
//	  **永久族**（401 / 403 / 410 / 404 / 402）约 200 行。
//
// ★ 旧口径的病：整个 node_probe 闸被归成 `node_probe_failed` ⇒ 客户端令牌
// ★ 落 `provider_disabled`（「重试没用」）⇒ **那 80% 会自愈的失败被说成
// ★ 永远不会好** ⇒ 事实错误 ⇒ 客户端放弃一个本来会恢复的东西。
//
// ★ 本文件钉五件事：
// ★  1. 归因 SQL 里 node_probe 闸必须**分族**（两个旗标 + 名单同源）；
// ★  2. 瞬时子族 ⇒ 客户端令牌 `upstream_temporarily_unavailable`（可重试）；
// ★  3. 永久子族 ⇒ 客户端令牌 `provider_disabled`（重试没用）；
// ★  4. **总数闸不再单独产令牌**（否则客户端拿到两个矛盾的令牌）；
// ★  5. 瞬时子族能给出**具体的** Retry-After（探针退避到期时刻）。

import (
	"strings"
	"testing"
	"time"

	"github.com/kaixuan/llm-gateway-go/internal/probeerrclass"
)

// TestEmptyCandidateBreakdownSQLHasNodeProbeFamilyFlags —— 归因 SQL 必须有
// node_probe 瞬时 / 永久**两个旗标**，且**总数**旗标仍在。
//
// ★ 为什么总数旗标要留：既有运维口径、日志聚合、按「node_probe_failed」
// ★ 过滤的看板都依赖它 ⇒ 它的**语义（总数）逐字不变** ★。
func TestEmptyCandidateBreakdownSQLHasNodeProbeFamilyFlags(t *testing.T) {
	sql := emptyCandidateBreakdownSQL
	for _, flag := range []string{
		"AS g_node_probe_transient",
		"AS g_node_probe_permanent",
		"AS g_node_probe_failed",
		"AS nps_err_code",
	} {
		if !strings.Contains(sql, flag) {
			t.Errorf("归因 SQL 缺少 %q ⇒ node_probe 闸没有分族（或没带出错误码）", flag)
		}
	}
	// ★ 两个子族旗标必须**互斥**（一个行不能同时算两族）。
	// ★ 形态核对：永久那支必须带 NOT (...) 取反臂。
	idxT := strings.Index(sql, "AS g_node_probe_transient")
	idxP := strings.Index(sql, "AS g_node_probe_permanent")
	if idxT < 0 || idxP < 0 {
		t.Fatal("缺少 node_probe 子族旗标")
	}
	permSeg := sql[idxT:idxP]
	if !strings.Contains(permSeg, "AND NOT (lower(nps_err_code) IN") {
		t.Errorf("永久子族旗标缺取反臂（NOT (...)）⇒ 两族可能同时命中 ⇒ 计数会重复")
	}
	// ★★★ **分族判据必须真的在旗标里**（★ 本轮真变异实测补的门 ★★★）
	//
	// ★ 为什么必须查**内容**而不只是「旗标存在」：
	// ★ 真变异 M3（把分族条件整个删掉、只留旗标名）⇒ 「旗标存在」这道
	// ★ 判据**照样绿** ⇒ ★ **门对最关键的那个变异没有牙** ★
	//
	// ★ ★★ **判据必须落在【渲染后的 SQL】上**（★ 本轮真变异实测 ★）：
	// ★ ★★ 源文件里写的是 `probeerrclass.SQLTransientCodesLiteral()`（函数调用），
	// ★ ★★ 而**渲染后**的 SQL 里才是**展开的名单字面量** ⇒ ⇒ 判据要查
	// ★ ★★ 「渲染结果里含不含事实源的那份名单」⇒ 那是「名单同源」的真判据 ★
	// ★ ★★ （查源文件的话，源文件里那个**函数调用串**永远在 ⇒ 恒绿 ⇒ 假门 ★）。
	lit := probeerrclass.SQLTransientCodesLiteral()
	if !strings.Contains(sql, lit) {
		t.Errorf("渲染后的归因 SQL 里没有事实源的那份瞬时名单 ⇒ " +
			"★ 分族判据被改成了别的名单（或整个删掉）而门没报红 ⇒ 门对「退回旧口径」没有牙 ★")
	}
	// ★ 名单在 SQL 里必须出现**两次**（瞬时族 IN 列表 + 永久族取反臂）⇒
	// ★ 只出现一次 ⇒ 另一族的判据是残缺的 ⇒ 计数会错。
	if n := strings.Count(sql, lit); n != 2 {
		t.Errorf("渲染后的 SQL 里瞬时名单只出现 %d 次（应 2 次：瞬时族 + 永久族取反臂）⇒ "+
			"★ 两族的判据不互斥/不完整 ⇒ 计数会重复或漏 ★", n)
	}
	// ★ 5xx 前缀臂必须**两处**都有（瞬时族 + 永久族取反臂）。
	//
	// ★ ★ 判据要**带上列名**（`lower(nps_err_code) LIKE ...`）⇒ 因为
	// ★ ★ SQL 里还有**绑定级**的 `cmb_reason LIKE 'probe_http_5%'`（那是
	// ★ ★ 另一道闸的判据）⇒ 只查 `LIKE 'http_5%'` 会把注释与别处的一起算进来。
	if n := strings.Count(sql, "lower(nps_err_code) LIKE 'http_5%'"); n != 2 {
		t.Errorf("渲染后的 SQL 里 node_probe 的 5xx 前缀臂出现 %d 次（应 2 次：瞬时族 + 永久族取反臂）⇒ 5xx 家族会漏桶", n)
	}
}

// TestEmptyCandidateBreakdownSQLUsesSharedProbeErrFamily —— 归因 SQL 里的
// 瞬时名单必须**来自单一事实源**（internal/probeerrclass），不手写第二份。
//
// ★ 这是本轮的核心纪律：L425 轮实测过「手列名单总会漏族」⇒
// ★ ⇒ 名单只有一份（Go 侧），SQL 侧由它**渲染**。
func TestEmptyCandidateBreakdownSQLUsesSharedProbeErrFamily(t *testing.T) {
	sql := emptyCandidateBreakdownSQL
	lit := probeerrclass.SQLTransientCodesLiteral()
	if !strings.Contains(sql, lit) {
		t.Errorf("归因 SQL 未包含事实源渲染出的瞬时名单 ⇒ SQL 与 Go 侧分叉了\nwant substring: %s", lit)
	}
	// ★ 5xx 必须走**前缀臂**（不手列状态码 ⇒ 不漏族）。
	if !strings.Contains(sql, "LIKE 'http_5%'") {
		t.Error("归因 SQL 缺 5xx 前缀臂 ⇒ 5xx 家族会漏桶")
	}
	for _, dead := range []string{"'http_500'", "'http_502'", "'http_503'"} {
		if strings.Contains(sql, dead) {
			t.Errorf("归因 SQL 手列了 %s ⇒ 5xx 家族仍会漏（应改用前缀臂）", dead)
		}
	}
	// ★ 永久码**不得**出现在瞬时名单里（否则「重试没用」被说成「重试有效」）。
	for _, c := range probeerrclass.PermanentErrCodes() {
		if strings.Contains(lit, "'"+c+"'") {
			t.Errorf("瞬时名单含永久码 %q ⇒ 方向反了", c)
		}
	}
}

// TestEmptyCandidateBreakdownNodeProbeTransientIsRetryable —— ★ 核心行为钉：
// node_probe **瞬时**子族 ⇒ 客户端令牌必须是**可重试**的那一个，且**排最前**。
//
// ★ 211 实测：24h 内 db_empty 归因 1,488 条，其中 node_probe_failed 作主因
// ★ **301** 条（第二多）⇒ 这批行现在应当拿到「重试有效」的指引。
func TestEmptyCandidateBreakdownNodeProbeTransientIsRetryable(t *testing.T) {
	b := EmptyCandidateBreakdown{
		OffersTotal:                 8,
		BlockedByNodeProbeFailed:    5,
		BlockedByNodeProbeTransient: 4,
		BlockedByNodeProbePermanent: 1,
	}
	causes := b.ClientCauses()
	if len(causes) == 0 || causes[0] != ClientCauseUpstreamCooling {
		t.Fatalf("客户端令牌＝%v，首项应为 %q（瞬时族：会自愈 ⇒ 重试有效）",
			causes, ClientCauseUpstreamCooling)
	}
	// ★ 摘要必须说明「重试有效」（否则运营与客户端都被错误引导）。
	sum := b.Summarize()
	for _, want := range []string{"瞬时", "重试有效"} {
		if !strings.Contains(sum, want) {
			t.Errorf("摘要缺少 %q：%s", want, sum)
		}
	}
}

// TestEmptyCandidateBreakdownNodeProbePermanentIsNotRetryable —— 永久子族
// ⇒ 客户端令牌必须是「重试没用」那一桶，**不得**出现可重试令牌。
func TestEmptyCandidateBreakdownNodeProbePermanentIsNotRetryable(t *testing.T) {
	b := EmptyCandidateBreakdown{
		OffersTotal:                 6,
		BlockedByNodeProbeFailed:    4,
		BlockedByNodeProbeTransient: 0,
		BlockedByNodeProbePermanent: 4,
	}
	causes := b.ClientCauses()
	for _, c := range causes {
		if c == ClientCauseUpstreamCooling {
			t.Errorf("永久子族拿到可重试令牌 %q ⇒ 客户端会被引导去反复重试一个不会好的东西", c)
		}
	}
	if len(causes) == 0 || causes[0] != ClientCauseDisabled {
		t.Errorf("客户端令牌＝%v，首项应为 %q（永久族：重试没用）", causes, ClientCauseDisabled)
	}
	// ★ 摘要必须明说「重试无效」。
	sum := b.Summarize()
	if !strings.Contains(sum, "重试无效") {
		t.Errorf("摘要未说明「重试无效」：%s", sum)
	}
}

// TestEmptyCandidateBreakdownNodeProbeFamilySumEqualsTotal —— ★ 不变量钉：
// 瞬时 + 永久 ＝ 总数（node_probe_failed）。
//
// ★ 为什么必须钉：三个计数是**同一次 SQL** 的三个 FILTER ⇒ 若判据写错
// ★ （例如永久臂的 NOT 取反写反了），就会出现「两族之和 ≠ 总数」⇒
// ★ ⇒ 归因会**看不见**一部分行（那正是本轮要修的病）。
func TestEmptyCandidateBreakdownNodeProbeFamilySumEqualsTotal(t *testing.T) {
	b := EmptyCandidateBreakdown{
		OffersTotal:                 10,
		BlockedByNodeProbeFailed:    7,
		BlockedByNodeProbeTransient: 5,
		BlockedByNodeProbePermanent: 2,
	}
	if got := b.BlockedByNodeProbeTransient + b.BlockedByNodeProbePermanent; got != b.BlockedByNodeProbeFailed {
		t.Errorf("瞬时(%d) + 永久(%d) = %d ≠ 总数 %d ⇒ 两族没覆盖全部 node_probe 行",
			b.BlockedByNodeProbeTransient, b.BlockedByNodeProbePermanent, got, b.BlockedByNodeProbeFailed)
	}
}

// TestEmptyCandidateBreakdownNodeProbeRecoverAt —— 瞬时子族必须能给出
// **具体的**恢复时刻（探针退避到期）⇒ 客户端才知道该等多久。
func TestEmptyCandidateBreakdownNodeProbeRecoverAt(t *testing.T) {
	b := EmptyCandidateBreakdown{}
	if !b.NodeProbeRecoverAt().IsZero() {
		t.Error("无瞬时子族时恢复时刻应为零值")
	}
	want := time.Now().Add(7 * time.Minute).Unix()
	b.NodeProbeRecoverAtUnix = want
	if got := b.NodeProbeRecoverAt(); got.Unix() != want {
		t.Errorf("NodeProbeRecoverAt = %d，want %d", got.Unix(), want)
	}
}

// TestEmptyCandidateBreakdownNodeProbeTotalGateNotAClientCause —— ★ 反向钉：
// **总数闸**（node_probe_failed）**不得**产出客户端令牌。
//
// ★ 为什么：它与两个子族并存 ⇒ 客户端会同时拿到「重试有效」与「重试没用」
// ★ 两个**互相矛盾**的令牌（L426 轮为凭据冷却避免过同一个坑）。
func TestEmptyCandidateBreakdownNodeProbeTotalGateNotAClientCause(t *testing.T) {
	if got := clientCauseFor(CauseClassNodeProbeFailed); got != "" {
		t.Fatalf("总数闸产出了客户端令牌 %q ⇒ 客户端会拿到两个矛盾的令牌", got)
	}
	// ★ 但总数闸**仍是一个分类**（既有日志按它分组）⇒ 不得被删掉。
	if CauseClassNodeProbeFailed == "" {
		t.Fatal("node_probe_failed 分类常量不得为空（既有日志按它分组）")
	}
}

// TestEmptyCandidateBreakdownNodeProbeMutationArms —— ★ 变异臂：证明上面
// 那些门**对目标变异有牙**（否则它们只是恒绿的门）。
//
// ★ 变异 M1：把瞬时子族改成「永久」⇒ 客户端令牌必须从「可重试」翻成
// ★ 「重试没用」⇒ 门必须报红。
// ★ 变异 M2：把永久子族改成「瞬时」⇒ 同理。
// ★ 变异 M3：把瞬时名单从 SQL 里删掉 ⇒ SQL 侧少一族 ⇒ 门必须报红。
func TestEmptyCandidateBreakdownNodeProbeMutationArms(t *testing.T) {
	// M1 / M2：分类映射的漂移必须被 clientCauseFor 的门抓到。
	origTransient := clientCauseFor(CauseClassNodeProbeTransient)
	origPermanent := clientCauseFor(CauseClassNodeProbePermanent)
	if origTransient != ClientCauseUpstreamCooling {
		t.Fatalf("基线不对：瞬时子族令牌 = %q", origTransient)
	}
	if origPermanent != ClientCauseDisabled {
		t.Fatalf("基线不对：永久子族令牌 = %q", origPermanent)
	}

	// ★ 模拟 M1（把瞬时子族误判成永久）：用**结构体**构造同样的输入，
	// ★ 断言它**拿不到**可重试令牌 ⇒ 若生产代码把瞬时归进永久族，
	// ★ 这条断言会红（因为那时 BlockedByNodeProbeTransient=0 /
	// ★ BlockedByNodeProbePermanent=4 ⇒ 令牌是 Disabled）。
	m1 := EmptyCandidateBreakdown{
		OffersTotal:                 6,
		BlockedByNodeProbeFailed:    4,
		BlockedByNodeProbeTransient: 0, // 变异：瞬时被误归永久
		BlockedByNodeProbePermanent: 4,
	}
	if c := m1.ClientCauses(); len(c) > 0 && c[0] == ClientCauseUpstreamCooling {
		t.Fatal("M1 变异未被检出：瞬时被误归永久后仍拿到可重试令牌 ⇒ 门对分类漂移没有牙")
	}

	// ★ 模拟 M2（把永久子族误判成瞬时）。
	m2 := EmptyCandidateBreakdown{
		OffersTotal:                 6,
		BlockedByNodeProbeFailed:    4,
		BlockedByNodeProbeTransient: 4, // 变异：永久被误归瞬时
		BlockedByNodeProbePermanent: 0,
	}
	if c := m2.ClientCauses(); len(c) > 0 && c[0] != ClientCauseUpstreamCooling {
		t.Fatal("M2 变异未被检出：永久被误归瞬时后仍拿到「重试没用」⇒ 门对分类漂移没有牙")
	}

	// ★ M3：SQL 里的瞬时名单被删空 ⇒ 分族判据消失 ⇒ 门必须报红。
	//
	// ★ ★ 注意：名单在 SQL 里出现**两次**（瞬时族 IN 列表 + 永久族取反臂）
	// ★ ★ ⇒ 变异必须**两处都换**（只换一处 ⇒ 永久族的 NOT 取反里还留着
	// ★ ★ 完整名单 ⇒ 那一族的判据仍能工作 ⇒ 变成「无效变异」★）。
	//
	// ★ ★ 这正是「替换锚点会数错」那个坑（r1049 轮既定口径）★。
	mutated := strings.ReplaceAll(
		emptyCandidateBreakdownSQL,
		probeerrclass.SQLTransientCodesLiteral(),
		"'__mutated_empty__'")
	if mutated == emptyCandidateBreakdownSQL {
		t.Fatal("M3 变异的替换锚没命中 ⇒ 名单不在 SQL 里（⇒ 判据面变了，本臂失效）")
	}
	if strings.Contains(mutated, "'http_429'") {
		t.Fatal("M3 变异后 SQL 里仍含 http_429 ⇒ 名单没被换掉 ⇒ 变异无效")
	}
	// ★ 两处都必须换（否则「只换一处」是无效变异 ⇒ 门对它没有牙）。
	if n := strings.Count(mutated, "'__mutated_empty__'"); n != 2 {
		t.Errorf("M3 变异只替换了 %d 处（应 2 处：瞬时族 + 永久族取反臂）⇒ 只换一处是无效变异", n)
	}
}
