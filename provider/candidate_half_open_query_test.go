// provider/candidate_half_open_query_test.go —— 半开兜底查询的**词表与字段面**钉测
// （★ 2026-12-21 批判式审计轮 ★）
//
// ★★ 为什么要有这道门 ★★
//
// ★ 首版（2026-12-20）把「哪些失败形态值得做半开试验」这条生产语义
// **埋在函数体里**，没有任何测试能钉住 ⇒ 于是词表与生产真实失败分类脱节：
// ★ 211 真库实测（2026-12-21）：满足「有恢复时间」的不可用 binding 共 600 条，
// ★ 而首版三词词表（availability_cooling／quota_periodic_exhausted／
// ★ recent_probe_unreachable）命中 **0 条**
// ★ ⇒ 半开兜底在生产上近乎死代码，**而全部门禁全绿**。
//
// ★ 本门把两件事钉住 ★：
// ① **词表**：凭据级瞬时原因必须覆盖生产主力（限流／不可达）；
//    绑定级瞬时原因必须只收可自愈形态（5xx／超时／429／限流），
//    **不得**收鉴权类（401／403）与「模型不存在」（404）。
// ② **字段面**：半开候选必须带齐计费与并发字段（F2），
//    且上游模型名必须与正常路径同源（outbound 别名）。
//
// ★ 门禁性质 ★：本门是**纯文本 + 纯函数**门，不连库 ⇒ CI 可跑；
// ★ 真实命中面由 211 真库只读 SQL 核对（见本轮审计报告）。

package provider

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// halfOpenQueryPlaceholderRE 抓 SQL 里最大的 $N 占位符编号。
var halfOpenQueryPlaceholderRE = regexp.MustCompile(`\$(\d+)`)

func TestHalfOpenFallbackQuery_CredentialVocabularyCoversProductionTaxonomy(t *testing.T) {
	query, args := buildHalfOpenFallbackQuery("gpt-5", "default", "text")

	// ★ 生产主力：凭据级限流（211 真库 1269 条不可用 binding）、
	// ★ 凭据级不可达（105 条）——首版词表完全没有这两类。
	for _, reason := range []string{
		"availability_cooling",
		"availability_rate_limited",
		"availability_unreachable",
		"quota_periodic_exhausted",
		"recent_probe_unreachable",
	} {
		assert.Contains(t, args, reason, "凭据级瞬时词表缺 %q（生产上它是主力失败形态）", reason)
	}

	// ★ 永久性形态必须**不在**词表里：鉴权失败与人工/永久挂起重试没有意义。
	assert.NotContains(t, args, "availability_auth_failed")
	assert.NotContains(t, args, "availability_suspended")
	assert.NotContains(t, args, "provider_disabled")
	assert.NotContains(t, args, "quota_permanently_exhausted")
	assert.NotContains(t, args, "quota_balance_exhausted")

	// ★ 参数与词表必须同长（防止 SQL 与 args 脱节）。
	assert.Len(t, args, 2+len(halfOpenCredentialTransientReasons)+len(halfOpenBindingTransientReasons)+1)
	assert.Contains(t, query, "v.unavailable_reason IN (")
}

func TestHalfOpenFallbackQuery_BindingVocabularyOnlyTakesRecoverableFailures(t *testing.T) {
	_, args := buildHalfOpenFallbackQuery("gpt-5", "default", "")

	// ★ 绑定级可自愈形态（211 真库实测：probe_http_503 47 条、probe_timeout 17 条、
	// ★ auto_credential_rate_limit 18 条、probe_http_429 3 条、probe_connection_error 1 条）。
	for _, reason := range []string{
		"probe_http_503",
		"probe_timeout",
		"probe_http_429",
		"probe_connection_error",
		"auto_credential_rate_limit",
	} {
		assert.Contains(t, args, reason, "绑定级瞬时白名单缺 %q", reason)
	}

	// ★ 鉴权/权限/模型不存在**不得**做半开试验（重试也不会自愈）。
	for _, reason := range []string{
		"probe_http_401",
		"probe_http_403",
		"probe_model_not_served_404",
	} {
		assert.NotContains(t, args, reason, "%q 属永久性失败，不该进半开白名单", reason)
	}
}

func TestHalfOpenFallbackQuery_PlaceholderArityMatchesArgs(t *testing.T) {
	for _, modality := range []string{"", "text"} {
		query, args := buildHalfOpenFallbackQuery("gpt-5", "default", modality)

		maxIdx := 0
		for _, m := range halfOpenQueryPlaceholderRE.FindAllStringSubmatch(query, -1) {
			n, err := strconv.Atoi(m[1])
			require.NoError(t, err)
			if n > maxIdx {
				maxIdx = n
			}
		}
		assert.Equal(t, len(args), maxIdx,
			"modality=%q：SQL 占位符最大编号 %d 与参数个数 %d 不一致", modality, maxIdx, len(args))
	}
}

func TestHalfOpenFallbackQuery_CarriesBillingAndConcurrencyFields(t *testing.T) {
	query, _ := buildHalfOpenFallbackQuery("gpt-5", "default", "text")

	// ★ F2：首版只取 7 列 ⇒ 价格/计费/并发/流式全空 ⇒ 半开请求计费与并发控制退化。
	for _, fragment := range []string{
		"cmb.unit_price_in_per_1m",
		"cmb.unit_price_out_per_1m",
		"cmb.cache_read_price_per_1m",
		"cmb.cache_write_price_per_1m",
		"cmb.billing_mode",
		"cmb.currency",
		"cmb.stream_mode",
		"c.concurrency_limit",
		"c.rpm_limit",
		"c.concurrency_mode",
		"c.tpm_limit",
		"c.balance_usd::float8",
		"c.plan_quota_used_percent::float8",
	} {
		assert.Contains(t, query, fragment, "半开候选缺字段投影 %q", fragment)
	}
}

func TestHalfOpenFallbackQuery_UpstreamModelNameMatchesNormalPath(t *testing.T) {
	query, _ := buildHalfOpenFallbackQuery("gpt-5", "default", "text")

	// ★ 正常路径用 COALESCE(outbound_model_name, raw_model_name)；
	// ★ 首版半开路径直接用 raw_model_name ⇒ 带 outbound 别名的绑定会发错模型。
	assert.Contains(t, query, "COALESCE(pm.outbound_model_name, v.raw_model_name)",
		"半开候选的上游模型名必须与正常候选路径同源")
	assert.Contains(t, query, "v.raw_model_name AS offer_raw_model",
		"半开候选必须保留 offer 侧原始模型名（转换模板用）")
}

func TestHalfOpenFallbackQuery_KeepsSafetyGuards(t *testing.T) {
	query, _ := buildHalfOpenFallbackQuery("gpt-5", "default", "text")

	// ★ 三条安全护栏一条都不能少：只取不可路由候选、只取有恢复时间的、
	// ★ 不碰手动停用与受保护绑定。
	// （2026-12-21 R3 轮：凭据级分支的「有恢复时间」改为凭据级兜底，见下一条测试；
	//   绑定级分支仍逐字要求 cmb 自己的恢复时间。）
	for _, fragment := range []string{
		"v.is_routable = FALSE",
		"cmb.unavailable_recover_at IS NOT NULL",
		"cmb.unavailable_recover_at > NOW()",
		"LEFT(COALESCE(cmb.unavailable_reason, ''), 6) <> 'manual'",
		"COALESCE(cmb.admin_protected, FALSE) = FALSE",
	} {
		assert.Contains(t, query, fragment, "半开查询丢了安全护栏 %q", fragment)
	}
}

// TestHalfOpenFallbackQuery_CredentialRecoverTimeFallsBackToCredentialHorizon ——
// ★ 2026-12-21（R3 轮 · 周期配额半开分支可达性）★
//
// ★ 根因（211 真库只读实测）★：
//
//	· `writer.go` 的 KindQuotaPeriodic 臂与 `node_probe_write_through.go` 的
//	  quotaCredentialSQL(KindQuotaPeriodic) **只写 credentials**（quota_state /
//	  quota_recover_at / availability_recover_at / availability_state）⇒
//	  `cmb.unavailable_recover_at` 保持 NULL；
//	· 而旧半开谓词只看 `cmb.unavailable_recover_at` ⇒
//	  `quota_periodic_exhausted` 分支**恒命中 0 行**（不可达）；
//	· 同一缺口也命中凭据级其它原因：211 实测 availability_unreachable 105 条里
//	  85 条 cmb 恢复时间为 NULL、而 c.availability_recover_at 在未来。
//
// ★ 本门钉住 ★：凭据级原因分支必须用 **GREATEST 兜底**（任一恢复时间在未来
// 即可命中、忽略 NULL），而绑定级分支仍只认 cmb 自己的恢复时间（不得被凭据
// 级时间误放行）。
//
// ★ 为什么是 GREATEST 不是 COALESCE（211 实测，2026-12-21）★：
//
//	COALESCE 会在「非空但已过期」的首个字段短路（如 availability_recover_at
//	已过期、cmb/配额恢复时间仍在未来）⇒ 反而排除 17 条旧谓词原本能命中的行
//	（凭据级候选 42 vs GREATEST 60）。⇒ 负控样本就用 COALESCE 版本：它必须
//	被本门判红，证明门能抓住这个更隐蔽的回退。
func TestHalfOpenFallbackQuery_CredentialRecoverTimeFallsBackToCredentialHorizon(t *testing.T) {
	query, _ := buildHalfOpenFallbackQuery("gpt-5", "default", "text")

	const horizon = "GREATEST(c.availability_recover_at, c.quota_recover_at, cmb.unavailable_recover_at)"
	assert.Contains(t, query, horizon+" IS NOT NULL",
		"凭据级分支必须用 GREATEST 兜底（否则 quota_periodic_exhausted 恒命中 0 行）")
	assert.Contains(t, query, horizon+" > NOW()",
		"凭据级分支的未来时间判据必须用同一兜底表达式")
	assert.Contains(t, query, "WHEN v.unavailable_reason = 'binding_unavailable' THEN cmb.unavailable_recover_at",
		"绑定级分支的排序仍只认 cmb 自己的恢复时间")
	assert.Contains(t, query, "ELSE "+horizon,
		"凭据级分支的排序键必须与谓词用同一 GREATEST 表达式")

	// ★ 结构断言：凭据原因 IN (...) 那一支后面必须紧跟 GREATEST 兜底，
	//   而不是走回「只认 cmb」的旧谓词。
	assert.Regexp(t, `v\.unavailable_reason IN \([^)]*\)\s+AND GREATEST\(c\.availability_recover_at, c\.quota_recover_at, cmb\.unavailable_recover_at\) IS NOT NULL`, query,
		"凭据级原因分支缺凭据级恢复时间兜底 ⇒ 周期配额半开分支又变回不可达")

	// ★ 负控 1（旧谓词回归）：只有 cmb 一行时间判据、没有凭据级兜底。
	regressed := `
		AND v.unavailable_reason IN ($3,$4)
		AND cmb.unavailable_recover_at IS NOT NULL
		AND cmb.unavailable_recover_at > NOW()
	`
	assert.NotContains(t, regressed, horizon,
		"负控样本本身不得含 GREATEST 兜底表达式，否则负控无意义")
	assert.NotRegexp(t, `v\.unavailable_reason IN \([^)]*\)\s+AND GREATEST\(c\.availability_recover_at`, regressed,
		"负控必须命中「缺凭据级兜底」这条判据 ⇒ 本门能抓住回退")

	// ★ 负控 2（COALESCE 短路回退，211 实测会让 17 条旧可达行消失）：
	//   含凭据级字段但用 COALESCE ⇒ 必须同样被判红。
	coalesced := `
		AND v.unavailable_reason IN ($3,$4)
		AND COALESCE(c.availability_recover_at, c.quota_recover_at, cmb.unavailable_recover_at) IS NOT NULL
		AND COALESCE(c.availability_recover_at, c.quota_recover_at, cmb.unavailable_recover_at) > NOW()
	`
	assert.NotContains(t, coalesced, horizon,
		"负控 2 样本不得含 GREATEST 表达式")
	assert.NotRegexp(t, `v\.unavailable_reason IN \([^)]*\)\s+AND GREATEST\(c\.availability_recover_at`, coalesced,
		"COALESCE 短路会让「非空但已过期」的首字段把未来恢复时间挡掉（211 实测丢 17 行）⇒ 门必须抓住它")
}

// TestHalfOpenFallbackQuery_ModalityUsesAuthoritativeArms —— 半开查询的模态判据
// 必须来自**全仓唯一权威片段**，不得再手抄第二份。
//
// ★ 2026-12-21（12h 审计轮 · F4）：首版手抄的是精确相等 `mc.modality = $N`
//
//	⇒ 语义与权威片段**相反**（文本请求正常路径接「一切非 embedding 登记模态」、
//	半开池只接 text；媒体请求正常路径放行 multimodal 登记、半开池不可达）
//	⇒ **半开池 ⊊ 正常池** ⇒ 兜底覆盖不到主力。
//
// ★ 本门改钉「唯一片段 + 占位符恒绑定 + 空模态等价不过滤」三条性质。
func TestHalfOpenFallbackQuery_ModalityUsesAuthoritativeArms(t *testing.T) {
	query, args := buildHalfOpenFallbackQuery("gpt-5", "default", "text")

	// ★ 权威片段必须**逐字**出现在半开查询里（与正常路径、零候选建议列表同源）。
	arms := ModalityAcceptArmsSQL(fmt.Sprintf("$%d", len(args)))
	assert.Contains(t, query, arms,
		"★ 半开查询的模态判据必须逐字来自 ModalityAcceptArmsSQL —— "+
			"手抄第二份 ⇒ 语义会与正常路径分叉（首版就是精确相等，方向相反）")

	// ★ 旧的精确相等形态必须**不在**（否则等于同时留着两份判据）。
	assert.NotContains(t, query, "mc.modality = $",
		"★ 半开查询不得保留精确相等的模态判据（语义与权威片段相反）")

	// ★ modality 参数恒绑定 ⇒ 占位符编号稳定；最后一个参数必须是 modality。
	assert.Equal(t, "text", args[len(args)-1], "最后一个参数必须是 modality")

	// ★ 空模态：权威片段首臂 `$N = ''` 恒真 ⇒ 等价于不过滤。
	queryNoMod, argsNoMod := buildHalfOpenFallbackQuery("gpt-5", "default", "")
	assert.Equal(t, "", argsNoMod[len(argsNoMod)-1],
		"★ 空模态也必须绑定参数（占位符编号才稳定）")
	assert.Len(t, argsNoMod, len(args), "★ 空模态与非空模态的参数个数必须一致")
	armsNoMod := ModalityAcceptArmsSQL(fmt.Sprintf("$%d", len(argsNoMod)))
	assert.Contains(t, queryNoMod, armsNoMod,
		"★ 空模态也必须渲染权威片段（首臂 `$N = ''` 恒真 ⇒ 等价于不过滤）")
}

// TestHalfOpenFallbackQuery_CanonicalResolutionMatchesMainPath —— 半开查询的
// canonical 解析必须与正常路径**同款**，且必须有「canonical 已停用 ⇒ 不得半开」
// 这道闸（2026-12-21 12h 审计轮 · F4/F5）。
func TestHalfOpenFallbackQuery_CanonicalResolutionMatchesMainPath(t *testing.T) {
	query, _ := buildHalfOpenFallbackQuery("gpt-5", "default", "text")

	// ★ 主路径的 canonical 解析是 COALESCE(mo.canonical_id, ma.canonical_id, …)
	//   ⇒ 半开路径只写 `mc.id = pm.canonical_id` 时，靠别名或 standardized_name
	//   建立 canonical 链的 offer 的 mc 为 NULL ⇒ 匹配臂(5) 失效。
	assert.NotContains(t, query, "LEFT JOIN models_canonical mc ON mc.id = pm.canonical_id",
		"★ 半开查询的 canonical 解析不得比正常路径窄（否则 alias/standardized_name 链的 offer 半开不可达）")
	assert.Contains(t, query, "mo.canonical_id",
		"★ 半开查询必须用 COALESCE(mo.canonical_id, …) 解析 canonical")

	// ★ 停用闸：正常路径有 `COALESCE(mc.status,'active') != 'disabled'`。
	assert.Contains(t, query, "AND COALESCE(mc.status, 'active') != 'disabled'",
		"★ 半开查询必须补「canonical 已停用 ⇒ 不得半开」这道闸（正常路径有、半开路径原来漏了）")
}

// TestHalfOpenFallbackQuery_NegativeControl —— 负控：把词表退回首版三词，
// 门必须红（否则本门就只是"文本快照"而不是判据）。
func TestHalfOpenFallbackQuery_NegativeControl(t *testing.T) {
	firstVersion := []string{
		"availability_cooling",
		"quota_periodic_exhausted",
		"recent_probe_unreachable",
	}

	// ★ 负控口径：首版词表**不**覆盖生产主力 ⇒ 本门的第一条断言必须对它红。
	args := make([]interface{}, 0, len(firstVersion))
	for _, r := range firstVersion {
		args = append(args, r)
	}
	assert.NotContains(t, args, "availability_rate_limited",
		"★ 负控失效：首版词表居然含了 availability_rate_limited ⇒ 本门抓不到脱节 ★")

	// ★ 正对照：本轮词表确实覆盖了它。
	_, realArgs := buildHalfOpenFallbackQuery("gpt-5", "default", "")
	assert.Contains(t, realArgs, "availability_rate_limited")
}

// ★ 2026-12-21（L445 轮 · G4 半开兜底可达性根修 · 模型键面）★
//
// ★ 为什么要补这道门 ★
//
// ★ 词表面（上一道门）与**模型键面**是**两个独立的缺口**：
//
//	· 词表面：半开 SQL 按「原因」过滤 —— 修好它，命中行数仍可能是 0。
//	· 模型键面：半开 SQL 按「模型」过滤 —— 修好它，命中行数才可能非 0。
//
// ★ 首版（与词表修复之前）的模型键面：`WHERE v.raw_model_name = $1`
//
//	$1 = clientModel（**客户端面**小写规范键）
//	v.raw_model_name = **供应商面**名字（discovery 保持原样）
//	⇒ 34% 的带供应商前缀模型（211 实测 1156/3421）恒命中 0 行。
//
// ★ 本门钉住：半开查询必须走 **model_offers 的多臂匹配**
//
//	（与主候选查询 candidateQuerySQL 同款），不得只靠 raw_model_name。
func TestHalfOpenFallbackQuery_MatchesClientModelKeyAcrossAllArms(t *testing.T) {
	query, _ := buildHalfOpenFallbackQuery("glm-5.3-flash", "default", "text")

	// ★ 断言 1：必须 JOIN model_offers（多臂匹配的载体）。
	assert.Contains(t, query, "JOIN model_offers mo",
		"★ 半开查询必须经 model_offers 匹配客户端模型键 —— 只用 raw_model_name 会漏掉全部带供应商前缀的模型")

	// ★ 断言 2：五条匹配臂必须齐全（与主候选查询同款）。
	for _, arm := range []string{
		"mo.canonical_raw_name = $1",
		"mo.standardized_name = $1",
		"mnm.standardized_name = $1",
		"lower(mc.canonical_name) = $1",
		"FROM model_aliases ma2",
	} {
		assert.Contains(t, query, arm,
			"★ 半开查询缺模型匹配臂 %q —— 与主候选查询的匹配面不一致 ⇒ 客户端能请求的模型半开池里可能没有", arm)
	}

	// ★ 断言 3：反向断言 —— 不得**只**按 raw_model_name 匹配。
	//   旧形态是 `WHERE v.raw_model_name = $1`；新形态仍有 `raw_model_name` 出现在
	//   JOIN 条件里（mo.raw_model_name = pm.raw_model_name），所以判据是
	//   「不得出现 WHERE 行首的裸 raw_model_name 匹配」。
	assert.NotRegexp(t, `(?m)^\s*WHERE v\.raw_model_name = \$1`, query,
		"★ 半开查询仍按供应商面 raw_model_name 直接匹配客户端模型键 ⇒ 带前缀模型恒命中 0 行")

	// ★ 断言 4：model_name 的取值必须与正常路径同源（outbound 别名）。
	//   否则「配了 outbound 别名」的绑定会发错模型名。
	assert.Contains(t, query, "outbound_model_name",
		"★ 半开候选的上游模型名必须与正常路径同源（COALESCE(outbound_model_name, raw_model_name)）")
}

// TestHalfOpenFallbackQuery_ModelKeyNegativeControl —— 负控：
// 把模型键退回「裸 raw_model_name」形态，门必须红。
func TestHalfOpenFallbackQuery_ModelKeyNegativeControl(t *testing.T) {
	regressed := `
		SELECT v.credential_id
		FROM v_routable_credential_models v
		WHERE v.raw_model_name = $1
		  AND v.tenant_id = $2
	`
	// ★ 负控：退形态的 SQL 必须被「缺 model_offers JOIN」与「裸 raw_model_name 匹配」
	//   两条判据同时抓到。
	assert.NotContains(t, regressed, "JOIN model_offers mo",
		"★ 负控样本本身必须不含 model_offers JOIN，否则负控无意义")
	assert.Regexp(t, `(?m)^\s*WHERE v\.raw_model_name = \$1`, regressed,
		"★ 负控样本必须命中裸 raw_model_name 匹配形态")

	// ★ 正对照：真实查询确实不命中那条反向断言。
	realQuery, _ := buildHalfOpenFallbackQuery("glm-5.3-flash", "default", "text")
	assert.NotRegexp(t, `(?m)^\s*WHERE v\.raw_model_name = \$1`, realQuery,
		"★ 正对照失败：真实查询仍按裸 raw_model_name 匹配")
}

// ── 2026-12-21（半开兜底遗留闭合轮 · R2／R5／精确关联）门 ────────────────

// TestHalfOpenFallbackQuery_PricingPlanFallbackMatchesNormalPath —— R2：
// 半开候选的价格必须与正常路径同源：绑定级价缺失时回落到 pricing_plans 档位价。
//
// ★ 211 真库实测（2026-12-21）：半开池 ~1384 条可命中绑定里 1272 条的
// cmb.unit_price_in_per_1m 为 NULL（主力是 freellm-unified 的 1279 条）⇒
// 旧形态只取 cmb 列 ⇒ 半开请求按「无价」结算。
func TestHalfOpenFallbackQuery_PricingPlanFallbackMatchesNormalPath(t *testing.T) {
	query, _ := buildHalfOpenFallbackQuery("gpt-5", "default", "text")

	// ★ 价格列必须带 pp_fb 兜底（与 candidateQuerySQLBaseTemplate 同款）。
	assert.Contains(t, query, "COALESCE(cmb.unit_price_in_per_1m, pp_fb.plan_in)",
		"R2：半开候选的 input 价缺 pricing_plans 档位价兜底")
	assert.Contains(t, query, "COALESCE(cmb.unit_price_out_per_1m, pp_fb.plan_out)",
		"R2：半开候选的 output 价缺 pricing_plans 档位价兜底")

	for _, fragment := range []string{
		"LEFT JOIN LATERAL (",
		"FROM pricing_plans pp",
		"pp.model_canonical_id = mc.id",
		"pp.effective_to IS NULL",
		"AND (pp.credential_id = c.id OR pp.credential_id IS NULL)",
		"AND NOT (pp.scope = 'provider' AND pp.provider_id IS NOT NULL AND pp.provider_id <> p.id)",
		"WHEN pp.credential_id = c.id THEN 0",
		"WHEN pp.provider_id = p.id THEN 1",
		"ELSE 2",
		"pp.effective_from DESC",
	} {
		assert.Contains(t, query, fragment,
			"R2：半开查询的价格 plan 兜底缺 %q（优先级/作用域守卫须与正常路径同款）", fragment)
	}

	// ★ 负控：旧形态（裸 cmb 价格列、无 pp_fb LATERAL）必须被上面同一组断言判红。
	oldForm := `
		SELECT cmb.unit_price_in_per_1m::float8, cmb.unit_price_out_per_1m::float8
		FROM credential_model_bindings cmb
	`
	assert.NotContains(t, oldForm, "COALESCE(cmb.unit_price_in_per_1m, pp_fb.plan_in)",
		"R2 负控样本本身不得含 pp_fb 兜底，否则负控无意义")
	assert.NotContains(t, oldForm, "FROM pricing_plans pp")
}

// TestHalfOpenFallbackQuery_CarriesBindingTierWeightSuccessRate —— R5：
// Tier／Weight／SuccessRate 必须取绑定真值（cmb.routing_tier / weight /
// success_rate），默认值与正常路径对齐（2／100／0.9），不得在 Go 侧写死
// 2／100／0.5。
func TestHalfOpenFallbackQuery_CarriesBindingTierWeightSuccessRate(t *testing.T) {
	query, _ := buildHalfOpenFallbackQuery("gpt-5", "default", "text")

	for _, fragment := range []string{
		"COALESCE(cmb.routing_tier, 2)::int",
		"COALESCE(cmb.weight, 100)::int",
		"COALESCE(cmb.success_rate, 0.9)::float8",
	} {
		assert.Contains(t, query, fragment,
			"R5：半开查询缺绑定真值字段 %q（默认值须与正常候选同款）", fragment)
	}

	// ★ 负控：旧形态只取 cmb 价格，不取 tier/weight/success_rate。
	oldForm := `SELECT cmb.unit_price_in_per_1m::float8 FROM credential_model_bindings cmb`
	assert.NotContains(t, oldForm, "routing_tier")
	assert.NotContains(t, oldForm, "success_rate")
}

// TestHalfOpenFallbackQuery_JoinsExactOfferRow —— model_offers 必须按 id 精确
// 关联到当前绑定（model_offers.id == credential_model_bindings.id）。
//
// ★ 根因（211 真库 2026-12-21 实测）★：旧形态
// `JOIN model_offers mo ON mo.raw_model_name = pm.raw_model_name` 会把**同名**
// 的其它凭据/供应商的 offer 也乘进来 ⇒ 4869 条不可用绑定被扩成 17835 行
// （3.7× 扇出），且 WHERE 的 canonical/alias 匹配臂判的是别的绑定的 offer 字段。
// 正常路径的等价形态是「先按 offer 匹配、再 cmb_mode.id = mo.id」⇒ 对半开查询
// 就是 mo.id = cmb.id。
func TestHalfOpenFallbackQuery_JoinsExactOfferRow(t *testing.T) {
	query, _ := buildHalfOpenFallbackQuery("gpt-5", "default", "text")

	assert.Regexp(t, `JOIN model_offers mo\s+ON mo\.id = cmb\.id`, query,
		"半开查询的 model_offers 必须按绑定 id 精确关联（否则同名 offer 扇出）")
	assert.NotContains(t, query, "ON mo.raw_model_name = pm.raw_model_name",
		"半开查询不得再按 raw_model_name 关联 model_offers（会扇出且匹配臂判到别人的 offer）")

	// 负控：旧关联形态必须命中上面的反向判据。
	oldForm := `JOIN model_offers mo ON mo.raw_model_name = pm.raw_model_name`
	assert.Contains(t, oldForm, "ON mo.raw_model_name = pm.raw_model_name")
}

// TestHalfOpenFallbackQuery_JoinOrderIsValidPostgres —— FROM 项顺序必须满足
// 「JOIN 条件只能引用其前面已出现的表」。
//
// ★ 为什么必须有这道门（2026-12-21 半开兜底遗留闭合轮）★：
//
//	12h 审计轮（07aab12dc9 · F4）把 `LEFT JOIN models_canonical mc ON mc.id =
//	COALESCE(mo.canonical_id, ma.canonical_id, ...)` 放在 `JOIN model_offers mo`
//	**之前** —— 纯文本/纯函数门全绿，但 211 真库执行直接报
//	`ERROR: missing FROM-clause entry for table "mo"` ⇒ 半开查询整条报错、
//	兜底静默归零。本门钉住 mo → mnm → ma → mc → pp_fb 的顺序。
func TestHalfOpenFallbackQuery_JoinOrderIsValidPostgres(t *testing.T) {
	query, _ := buildHalfOpenFallbackQuery("gpt-5", "default", "text")

	idxMo := strings.Index(query, "JOIN model_offers mo")
	idxMnm := strings.Index(query, "LEFT JOIN model_name_mapping mnm")
	idxMa := strings.Index(query, "LEFT JOIN model_aliases ma")
	idxMc := strings.Index(query, "LEFT JOIN models_canonical mc ON mc.id = COALESCE(")
	idxPp := strings.Index(query, ") pp_fb ON TRUE")
	require.NotEqual(t, -1, idxMo, "缺 JOIN model_offers mo")
	require.NotEqual(t, -1, idxMnm, "缺 model_name_mapping JOIN")
	require.NotEqual(t, -1, idxMa, "缺 model_aliases JOIN")
	require.NotEqual(t, -1, idxMc, "缺 models_canonical JOIN")
	require.NotEqual(t, -1, idxPp, "缺 pp_fb LATERAL")

	assert.Less(t, idxMo, idxMnm, "mo 必须先于 mnm（mnm 的 ON 引用 mo.canonical_raw_name）")
	assert.Less(t, idxMnm, idxMa, "mnm 必须先于 ma（ma 的 ON 引用 mo.canonical_raw_name）")
	assert.Less(t, idxMa, idxMc, "ma 必须先于 mc（mc 的 ON 引用 ma.canonical_id）")
	assert.Less(t, idxMc, idxPp, "mc 必须先于 pp_fb（pp_fb 的 WHERE 引用 mc.id）")

	// ★ 负控：F4 原形态（mc 在 mo 之前）必须被顺序判据抓到。
	broken := `
		LEFT JOIN models_canonical mc ON mc.id = COALESCE(mo.canonical_id, ma.canonical_id)
		JOIN model_offers mo ON mo.id = cmb.id
	`
	brokenMc := strings.Index(broken, "LEFT JOIN models_canonical mc")
	brokenMo := strings.Index(broken, "JOIN model_offers mo")
	require.NotEqual(t, -1, brokenMc)
	require.NotEqual(t, -1, brokenMo)
	assert.Less(t, brokenMc, brokenMo,
		"负控样本：mc 出现于 mo 之前 ⇒ 上面 idxMo<idxMc 的顺序判据对它必红")
}
