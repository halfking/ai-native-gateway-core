package streaming

// no_candidate_cause.go —— 「候选为空」的**客户端可见归因**（2026-11-22）。
//
// # 为什么要有这个文件
//
// ★ 211 事故：claude-sonnet-5-5 的 7 条候选全部「上游余额耗尽」，owner 连续
// ★ 23 笔拿到的都是
//
//	503 overloaded_error  "No available provider for model 'claude-sonnet-5-5'"
//
// ★ 这句话描述的是**网关此刻的状态**（没东西可路由）⇒ 客户端的理性反应是
// ★ 重试（overloaded_error 的字面意思就是「过载了，稍后再试」）。而真相是
// ★ 上游账户没余额——重试一百次也一样，要等有人去充值。owner 的感受是
// ★ 「这个模型总是失败」，但无从知道原因。owner 原话：这类的错误要如实地
// ★ 返回给客户端，不要让人迷惑。
//
// ★ 仓内对「永久性失败必须说清楚」已有先例——模态不匹配（2026-10-28：
// ★ 「等一会儿」永远没用 ⇒ 必须说清楚）。这里把同一原则接到「候选被状态闸
// ★ 滤空」上：归因数据来自 provider.DiagnoseEmptyCandidates（只读旁路查询，
// ★ 成功路径零开销），文案走 i18n（MsgNoCandidateBlocked + 原因短语）。
//
// # 纪律（与 diagnoseModalityMismatch 相同）
//
//   - **具名函数**：接线才是会退化的那一环——诊断函数体好测，「handler 在
//     放弃成 503 之前有没有真的调它」只有具名函数才能被测试点到；
//   - **诊断是改进，不是新的失败方式**：查询出错 / resolver 不支持 / 归因
//     解释不了这次空 ⇒ 一律退回通用文案（MsgNoCandidate），绝不编原因；
//   - **给客户端的是「哪一类原因 + 该怎么办」**，不给 offer 计数（那是有
//     多少条上游凭据——运营侧信息，只进日志与管理面）。

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kaixuan/llm-gateway-go/i18n"
	"github.com/kaixuan/llm-gateway-go/provider"
)

// noCandidateDiagnoseBudget 是「候选为空」归因诊断的**独立**时间预算。
//
// ★ 为什么需要独立预算（2026-11-23 12h 修订审计轮）：
//
// 归因诊断是**失败路径**上的只读旁路查询（provider.DiagnoseEmptyCandidates）。
// 它此前直接用请求 ctx（r.Context()），**没有自己的时间上限** ⇒
//
//	① 失败路径恰恰是数据库最可能吃紧的时刻（候选判空往往伴随上游异常、
//	   凭据大面积被闸滤掉），诊断查询一慢，**503 的应答就被拖住**；
//	② 诊断在三个协议面各调一次（chat/completions + messages + responses），
//	   每面都付一次这个延迟；
//	③ 既有纪律只挡得住「诊断**出错**」⇒ 退回通用文案；**挡不住「诊断很慢」**
//	   ⇒ 诊断失败不变成请求失败，但诊断慢会把请求拖成超时。
//
// ⇒ 修法：给诊断一份**自己的**短预算，从请求 ctx 派生（客户端取消仍能透传）。
//
//	超预算 ⇒ ctx 到期 ⇒ 查询返回错 ⇒ 走既有的「诊断出错」分支 ⇒ 退回通用文案，
//	语义与「诊断失败」完全一致，不新增任何失败形态。
//
// 取值 2s 的理由：这是一次只读、按 key 归因的小查询（正常在毫秒级），
// 2s 足以覆盖冷缓存/锁等待的常态抖动；再长就会开始与客户端超时抢时间。
const noCandidateDiagnoseBudget = 2 * time.Second

// noCandidateCause 是一次「候选为空」归因的客户端可见形态。
type noCandidateCause struct {
	// Causes 是有界的原因令牌（provider.ClientCause*），按主因优先、去重。
	Causes []string
	// Message 是本地化的人读句子；Causes 为空时必为空串。
	Message string
	// RetryAfterSeconds > 0 ⇒ 这是**可自愈**的暂时性不可用，客户端应等这么多秒再重试。
	//
	// ★ 2026-12-09 事故轮新增：被上游 503 触发的绑定级冷却是可自愈的，
	// ★ 客户端需要一个**具体**的等待值，而不是「重试无用」这种反向指引。
	// ★ 取值来源＝诊断查询给出的**最晚**恢复时刻（provider 侧
	// ★ EmptyCandidateBreakdown.TransientCooldownRecoverAt）⇒ 不会低估。
	RetryAfterSeconds int
}

// empty 返回 true 表示「归因解释不了这次空」⇒ 调用方维持通用文案。
func (d noCandidateCause) empty() bool { return len(d.Causes) == 0 }

// retryable：这次空**重试有没有用**。
//
// ★ 2026-12-09 事故轮：此前恒为 false（"被状态闸挡住 ⇒ 要人处理"）。
// ★ 但「上游触发的绑定级瞬时冷却」是**会自己好**的 ⇒ 重试有效 ⇒ 必须为 true，
// ★ 否则客户端拿到的 extras.retryable=false 与「等几分钟就好」的事实相反。
func (d noCandidateCause) retryable() bool {
	for _, c := range d.Causes {
		if c == provider.ClientCauseUpstreamCooling {
			return true
		}
	}
	return false
}

// causeToken 是进错误信封旁键的机器可读值：多因按主因优先用 "+" 连接。
func (d noCandidateCause) causeToken() string { return strings.Join(d.Causes, "+") }

// detailCode 是这条归因在 **request_logs.failure_detail_code** 上的取值。
//
// ★ 为什么此前「看不到详情」（2026-11-26，211 事故复盘）：归因令牌此前只进了
//
//	**响应体**（extras 的 cause 旁键）⇒ 落库路径拿不到它 ⇒
//	mapGatewayErrorToDetail("no_candidate") 恒返回泛化码 "gw_no_candidate"
//	⇒ 库里 164 笔/24h（openai-responses 66 / openai-chat 55 / anthropic 43）
//	的 no_candidate 行**全部**同码 ⇒ 运维既分不出「上游额度耗尽」与
//	「供应商被停用」，也点不出「哪一个成因在拖后腿」。
//
// ★ 只取**主因**（Causes[0]）：明细码是**单值**列，运维要能「按成因分组 /
//
//	精确过滤」⇒ 主因 = 命中 offer 数最多的那道闸（provider 侧 rankedGates 的
//	排序口径：命中数降序 ⇒ 处理它能恢复最多 offer）⇒ 取值集合有界
//	（provider.ClientCause* 那 5 个令牌）⇒ GROUP BY 有意义、WHERE 能命中。
//	★ 次因不丢：完整令牌（"a+b"）进服务端日志一行（见调用点）＋ 客户端响应体
//	的 cause 字段。
//
// ★ 词表单一事实源：取值**不是新造的字符串**，就是 provider.ClientCause* 这组
//
//	**既有**令牌 ⇒ 与客户端响应体的 cause 字段同源 ⇒ 运维拿客户端报的 cause
//	去库里比对，拿到的是同一套词。
//
// ★ 只覆盖 failure_detail_code ⇒ error_kind / request_status / 既有计数
//
//	**零变化**（与限流闸的分型口径一致，见 FailureDetailOverride 的字段注释）。
func (d noCandidateCause) detailCode() string {
	if d.empty() {
		return ""
	}
	return d.Causes[0]
}

// extras 是并入错误对象的旁键。**只在这笔确实有归因时才非空**——没有归因
// 的空候选保持既有信封形状逐字节不变。
func (d noCandidateCause) extras() map[string]any {
	if d.empty() {
		return nil
	}
	return map[string]any{
		"cause":     d.causeToken(),
		"retryable": d.retryable(),
		// /v1/messages 的写出函数（writeAnthropicError）没有 code 形参——
		// Anthropic 协议的客户端此前拿不到机器可读的错误码。chat / responses
		// 面本来就有同一个值，并入后不变。
		"code": "no_candidate",
	}
}

// causeListJoiner 是原因短语之间的分隔符。中日文用全角分号，其余用「; 」——
// 211 活体验证时中文句子里出现半角分号，读起来割裂。
func causeListJoiner(loc i18n.Locale) string {
	switch loc {
	case i18n.ZhCN, i18n.ZhTW, i18n.Ja:
		return "；"
	}
	return "; "
}

// logMessage 是进请求日志的稳定英文句子：既有前缀逐字保留（日志检索、
// 看板按前缀聚合不受影响），归因以方括号附在后面。
func (d noCandidateCause) logMessage(clientModel string) string {
	msg := "No available provider for model '" + clientModel + "'"
	if d.empty() {
		return msg
	}
	return msg + " [cause=" + d.causeToken() + "]"
}

// emptyCandidateDiagnoser 是 providerResolver 的**可选能力**：真实现
// （*provider.Client）具备；测试替身不必实现——缺席即退回通用文案。
type emptyCandidateDiagnoser interface {
	DiagnoseEmptyCandidates(ctx context.Context, model, tenantID string) (provider.EmptyCandidateBreakdown, error)
}

// noCandidateCauseMessageKey 把原因令牌映射到 i18n 原因短语键。未知令牌
// 返回空串（调用方跳过）——令牌集合是 provider 侧的有界枚举，这里不兜底
// 编词。
func noCandidateCauseMessageKey(cause string) string {
	switch cause {
	case provider.ClientCauseQuota:
		return i18n.MsgNoCandidateCauseQuota
	case provider.ClientCauseUpstreamCooling:
		return i18n.MsgNoCandidateCauseCooldown
	case provider.ClientCauseDisabled:
		return i18n.MsgNoCandidateCauseDisabled
	case provider.ClientCauseCredentialMissing:
		return i18n.MsgNoCandidateCauseCredentialMissing
	case provider.ClientCauseOtherTenant:
		return i18n.MsgNoCandidateCauseOtherTenant
	case provider.ClientCauseNotRegistered:
		return i18n.MsgNoCandidateCauseNotRegistered
	}
	return ""
}

// diagnoseNoCandidateCause 在「已经判空」的出口给出客户端可见归因。
//
// 只在零候选路径调用（成功路径零开销）。任何一步不成立都返回空归因：
// handler 没接 resolver / resolver 不具备诊断能力 / 查询出错 / 状态闸解释
// 不了（闸全开）。调用方据 empty() 决定用归因文案还是通用文案。
func (h *ChatHandler) diagnoseNoCandidateCause(ctx context.Context, clientModel, tenantID string) noCandidateCause {
	if h == nil || h.provider == nil {
		return noCandidateCause{}
	}
	diag, ok := h.provider.(emptyCandidateDiagnoser)
	if !ok {
		return noCandidateCause{}
	}
	// ★ 独立时间预算（2026-11-23 审计轮）：诊断是失败路径上的旁路查询，
	//   不能让它无限期拖住 503 的应答 ⇒ 自带 2s 上限。
	//   从请求 ctx 派生 ⇒ 客户端取消仍会透传（不被这层预算吞掉）。
	ctx, cancel := context.WithTimeout(ctx, noCandidateDiagnoseBudget)
	defer cancel()
	b, err := diag.DiagnoseEmptyCandidates(ctx, clientModel, tenantID)
	if err != nil {
		// 诊断是旁路：查不出来就按没有归因处理，绝不让一次诊断失败变成
		// 一次新的请求失败（也绝不猜一个原因）。
		return noCandidateCause{}
	}
	causes := b.ClientCauses()
	if len(causes) == 0 {
		return noCandidateCause{}
	}
	parts := make([]string, 0, len(causes))
	for _, c := range causes {
		if key := noCandidateCauseMessageKey(c); key != "" {
			parts = append(parts, i18n.T(ctx, key))
		}
	}
	if len(parts) == 0 {
		return noCandidateCause{}
	}
	// 2026-11-23：「模型未登记」时没有候选，不应说"全部候选节点都被挡住"。
	msgKey := i18n.MsgNoCandidateBlocked
	if len(causes) == 1 && causes[0] == provider.ClientCauseNotRegistered {
		msgKey = i18n.MsgNoCandidateNotRegistered
	}
	// ★ 2026-12-09 事故轮：瞬时冷却**换一套文案** ——
	// ★ MsgNoCandidateBlocked 说的是「被永久性闸挡住 ⇒ 重试无用」，
	// ★ 而瞬时冷却**会自己好** ⇒ 重试有效 ⇒ 必须换句子 + 给 Retry-After。
	retryAfter := 0
	if causeContains(causes, provider.ClientCauseUpstreamCooling) {
		msgKey = i18n.MsgNoCandidateBlockedTemporary
		retryAfter = retryAfterSeconds(b.TransientCooldownRecoverAt())
	}
	return noCandidateCause{
		Causes:            causes,
		RetryAfterSeconds: retryAfter,
		Message: i18n.T(ctx, msgKey, map[string]any{
			"Model":  clientModel,
			"Causes": strings.Join(parts, causeListJoiner(i18n.LocaleFromContext(ctx))),
		}),
	}
}

// causeContains 判断原因令牌列表里是否含某个令牌。
func causeContains(causes []string, want string) bool {
	for _, c := range causes {
		if c == want {
			return true
		}
	}
	return false
}

// setNoCandidateRetryAfter 在「可自愈」的空候选应答上写 Retry-After 头。
//
// ★ 2026-12-09 事故轮：客户端拿到「暂时不可用」时，最需要的是**等多久**。
// ★ 没有这个头，客户端只能盲猜（SDK 默认退避往往远短于真实冷却时长
// ★ ⇒ 客户端反复打进来，每次都撞在冷却上）。
// ★ 恢复时刻未知 ⇒ **不发这个头**（宁可不给，也不给错值）。
func setNoCandidateRetryAfter(w http.ResponseWriter, d noCandidateCause) {
	if w == nil || d.RetryAfterSeconds <= 0 {
		return
	}
	w.Header().Set("Retry-After", strconv.Itoa(d.RetryAfterSeconds))
}

// retryAfterSeconds 把「恢复时刻」换算成给客户端的 Retry-After 秒数。
//
// ★ 0 = 恢复时刻未知 ⇒ 不发 Retry-After 头（宁可不给，也不给错值）。
// ★ 已知时夹在 [1, 3600]：太短没有意义，太长会让客户端等过界。
func retryAfterSeconds(recoverAt time.Time) int {
	if recoverAt.IsZero() {
		return 0
	}
	s := int(time.Until(recoverAt).Seconds())
	if s < 1 {
		return 1
	}
	if s > 3600 {
		return 3600
	}
	return s
}

// statusCodeForNoCandidateCause 根据归因令牌返回 HTTP 状态码。
//
// 2026-11-23：owner 明确要求「候选被永久性原因挡空时，需要更换成4xx，并且要
// 返回正确的错误信息」——所有归因情况（retryable: false）都是"重试无效"，
// 应区别于"暂时过载、稍后重试"的 503。
//
// 映射规则：
//   - model_not_registered（模型未登记）→ 404
//   - provider_not_in_tenant（租户隔离）→ 403
//   - upstream_quota_exhausted（上游配额耗尽）→ 429
//   - upstream_temporarily_unavailable（**瞬时冷却**，可自愈）→ 503 ★ 2026-12-09 新增
//   - provider_disabled / credential_missing → 503（但 error type 改为 api_error）
//   - 无归因 → 503（保持原行为）
//
// ★ 2026-12-09 事故轮：瞬时冷却**必须**走 503（可重试语义），**不能**跟着
// ★ 配额一起落到 429 —— 429 + 「配额耗尽 / 重试无用」是**事实错误**
// ★ （2026-12-09 实测：被挡的是 5 分钟可自愈的绑定冷却）。
// ★ 503 在 Anthropic 面经 anthropicErrorType 自然落到 "overloaded_error"
// ★ ⇒ SDK 读到的正是「暂时过载，请重试」。
func statusCodeForNoCandidateCause(causes []string) int {
	if len(causes) == 0 {
		return http.StatusServiceUnavailable
	}
	// ★ 瞬时冷却优先判（它排在 Causes[0]，但这里显式先判，避免将来排序变化
	// ★ 让它被配额令牌盖回 429 —— 那正是本次事故的错误形态）。
	if causeContains(causes, provider.ClientCauseUpstreamCooling) {
		return http.StatusServiceUnavailable // 503 + Retry-After
	}
	// 按优先级检查（从最具体到最通用）
	for _, c := range causes {
		switch c {
		case provider.ClientCauseNotRegistered:
			return http.StatusNotFound // 404
		case provider.ClientCauseOtherTenant:
			return http.StatusForbidden // 403
		case provider.ClientCauseQuota:
			return http.StatusTooManyRequests // 429
		}
	}
	// 其余（provider_disabled / credential_missing）仍 503，
	// 但 error type 会由下面的 errorCodeForNoCandidateCause 改变
	return http.StatusServiceUnavailable
}

// errorCodeForNoCandidateCause 根据归因令牌返回更精确的 error code，
// 以便 Anthropic 面能正确映射到对应的 error type。
//
// OpenAI 面的 type 由 ingressErrorType(status) 从状态码自动推导；
// Anthropic 面的 type 由 anthropicErrorType(type, code) 映射，优先看 code。
func errorCodeForNoCandidateCause(causes []string) string {
	if len(causes) == 0 {
		return "no_candidate"
	}
	// ★ 2026-12-09 事故轮：瞬时冷却 ⇒ 保持 "no_candidate" ⇒ Anthropic 面经
	// ★ anthropicErrorType 的兜底落到 "overloaded_error"（=「暂时过载，请重试」），
	// ★ **不能**落到配额那条路的 "rate_limit_error"（那会把「等几分钟就好」
	// ★ 说成「你的额度用完了」）。
	if causeContains(causes, provider.ClientCauseUpstreamCooling) {
		return "no_candidate"
	}
	for _, c := range causes {
		switch c {
		case provider.ClientCauseNotRegistered:
			// Anthropic: code "model_not_found" → type "not_found_error"
			return "model_not_found"
		case provider.ClientCauseOtherTenant:
			// Anthropic: code "permission_error" → type "permission_error"
			return "permission_error"
		case provider.ClientCauseQuota:
			// Anthropic: code "rate_limit_error" → type "rate_limit_error"
			return "rate_limit_error"
		}
	}
	// provider_disabled / credential_missing：保持 no_candidate，
	// 但状态码仍是 503 → type "server_error" (OpenAI) / "api_error" (Anthropic)
	return "no_candidate"
}
