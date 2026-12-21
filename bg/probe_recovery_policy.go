package bg

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/settings"
)

// NetworkProbeBackoffChain is the short retry ladder for transient, timeout,
// and network-class failures. The long 1h/2h/6h tail left those nodes red
// long after the upstream recovered.
var NetworkProbeBackoffChain = []time.Duration{
	5 * time.Second,
	15 * time.Second,
	30 * time.Second,
	60 * time.Second,
}

// probeRecoveryMaxBackoff is the operator SLA for discovering that a
// previously-failing supplier/node is healthy again. Non-fixed recoverable
// ladders must not schedule further out than this (default 5 minutes).
// Permanent parks (model-not-served / protocol / auth) bypass via their
// own early-return horizons and are unaffected.
func probeRecoveryMaxBackoff() time.Duration {
	sec := settings.GetPlatformInt("probe.recovery_max_backoff_seconds", 300)
	if sec <= 0 {
		return 5 * time.Minute
	}
	return time.Duration(sec) * time.Second
}

// ── 持续失败升级（2026-11-07 探测浪费根修轮）─────────────────────────────
//
// 背景（211 真库实测）：probe.recovery_max_backoff_seconds（默认 300s）把可
// 恢复族的退避长尾削平 ⇒ 持续失败的对稳定在 ~5 分钟一探、单对 ~480 次/天，
// consecutive_failures 累积到 ~1000 仍不停（spec 的 DescriptionLong 早已登记
// 这笔 72× 成本，但直到本轮才补上「持续失败」这一档）。
//
// 修法：attempt（跨代持续 = consecutive_failures+1）≥ 阈值（默认 21 ≈ 三代
// 完整梯零成功）且梯级本会被 SLA 削平时，复检间隔升到 sustained_failure_
// recheck_seconds（默认 1h）。「新失败 5 分钟内复检」的恢复 SLA 对阈值以下
// 的行逐字保留；恢复感知不降级 —— 配额/可用性恢复事件仍即时回拉
// （RearmCredentialFailures，见 rearm 的配额窗口守卫）、业务成功仍立即停放。
// 与 F4 配额钉同一哲学：盲探按证据定节奏，事件负责及时性。

// sustainedFailureAttemptThreshold is the cross-generation attempt count at
// which the recovery SLA stops compressing the ladder (2026-11-07).
//
// ★ 2026-11-26（探测回退周期上限轮）：默认值21 → **15** —— 通用回退梯的
// 末两级（2h/6h）被移除 ⇒ 一代队列任务的最深梯级由 7 变 5 ⇒ 「三代完整
// 梯」这条口径保持不变（3 × 5 = 15，与原先 3 × 7 = 21 同义）。
func sustainedFailureAttemptThreshold() int {
	n := settings.ProbeSustainedFailureAttemptThreshold()
	if n < 1 {
		return 15
	}
	return n
}

// sustainedFailureRecheck is the re-check interval applied to sustained-failure
// rows instead of the recovery SLA cap. Floored at probeRecoveryMaxBackoff so
// the sustained tier can never probe FASTER than the SLA tier.
func sustainedFailureRecheck() time.Duration {
	sec := settings.GetPlatformInt("probe.sustained_failure_recheck_seconds", 3600)
	d := time.Duration(sec) * time.Second
	if sec <= 0 {
		d = time.Hour
	}
	if cap := probeRecoveryMaxBackoff(); d < cap {
		return cap
	}
	return d
}

// capRecoverBackoffForAttempt applies the recovery-SLA cap with the
// sustained-failure escalation: below the threshold the cap is the operator
// SLA (unchanged behavior); at/above it the cap lifts to the sustained
// re-check interval. Callers hand in the already-computed ladder delay.
func capRecoverBackoffForAttempt(attempt int, d time.Duration) time.Duration {
	cap := probeRecoveryMaxBackoff()
	if attempt >= sustainedFailureAttemptThreshold() {
		cap = sustainedFailureRecheck()
	}
	if d > cap {
		return cap
	}
	return d
}

// SustainedFailureAttemptThreshold exposes the threshold for SQL-side guards
// (clamp exemption, rearm exhaustion guard) and tests.
func SustainedFailureAttemptThreshold() int {
	return sustainedFailureAttemptThreshold()
}

// SustainedFailureRecheck exposes the sustained tier's re-check interval for
// domain tests and operators' verification tooling.
func SustainedFailureRecheck() time.Duration {
	return sustainedFailureRecheck()
}

// ProbeBackoffForKind returns the next retry delay for an automatic probe.
// Quota uses the fixed policy cadence; transport errors stay on the short
// chain; everything else keeps the historical 7-step ladder, with the
// policy interval (3m rate-limit / 5m concurrent / 15m no-channel) acting
// as a floor so a 429 is never re-probed after 5s.
//
// 2026-09-26 (P0-2 短梯长尾化): the network-class short chain used to cap at
// 60s forever — a persistently-down upstream was re-probed once a minute
// indefinitely. Long-tail remains on, but 2026-11-05 caps the sink at
// probe.recovery_max_backoff_seconds (default 5m) so healthy recovery is
// discovered within the operator SLA instead of 1h/2h/6h.
func ProbeBackoffForKind(kind errorsx.ErrorKind, attempt int) time.Duration {
	policy := errorsx.AutomaticProbePolicyFor(kind)
	if policy.Fixed && policy.Interval > 0 {
		return policy.Interval
	}
	switch kind {
	case errorsx.KindTransient, errorsx.KindTimeout, errorsx.KindNetwork,
		errorsx.KindUpstreamDown, errorsx.KindStreamTimeout,
		errorsx.KindUpstreamOverloaded, errorsx.KindEmptyResponse,
		errorsx.KindUpstreamContextLoss:
		// networkProbeBackoff already holds long-tail at recovery SLA (5m).
		return networkProbeBackoff(attempt)
	}
	delay := ChainBackoffIndex(attempt, NodeProbeBackoffChain)
	if policy.Enabled && policy.Interval > delay {
		delay = policy.Interval
	}
	// ★★ 2026-11-09（429 闪断族 · 探针对齐限流窗口）：rate 族探针的下一跳
	//   ★ 不再钉 3 分钟固定档（AutomaticProbePolicyFor 的 Interval），而是
	//   ★ 对齐业务侧 W1 节奏校准的窗口重灌估计（routing.rate.window_refill_
	//   ★ seconds，默认 60s）——「窗口耗尽=窗口重灌即恢复」。211 实测动因：
	//   ★ 紧 RPM 桶（kimi-k3/glm-5.x 族）业务 429 冷却 60s 后，复检探针要等
	//   ★ 3 分钟梯底才跑 ⇒ 绑定被钉在 unavailable 多 2 分钟（no_candidate
	//   ★ 放大）；且探针自身也消耗该桶的 RPM（§631「含失败次数」形态）。
	//   ★ 节奏校准关闭（window=0）⇒ 逐字节回 3m 固定档（A2 口径）。
	if kind == errorsx.KindRateLimit {
		if w := rateWindowRefill(); w > 0 {
			if delay < w {
				delay = w
			} else if delay == policy.Interval && policy.Interval > w {
				// 3m 固定档命中 ⇒ 用窗口档替换（更早复检；更高梯级不动——
				// 连击升级后的长梯仍由 attempt 推进，窗口只定「最早有用时刻」）。
				delay = w
			}
		}
	}
	// Rate-limit / concurrent are recoverable supplier-side pressures: cap at
	// the recovery SLA so a cleared 429/并发窗可在约 5 分钟内被复检。
	// Auth/unknown (empty kind) and KindNoAvailableChannel keep their longer
	// horizons — those are not "supplier already healthy" discovery paths.
	// 2026-11-07: the cap (both here and in networkProbeBackoff) routes
	// through capRecoverBackoffForAttempt so sustained failures escalate to
	// probe.sustained_failure_recheck_seconds instead of compressing to the
	// SLA forever.
	switch kind {
	case errorsx.KindRateLimit, errorsx.KindConcurrent:
		delay = capRecoverBackoffForAttempt(attempt, delay)
	}
	return delay
}

// rateWindowRefill mirrors domains/credential's W1 pace-calibration window
// estimate (settings.RateWindowRefillSeconds, default 60s; 0 = calibration
// off). bg reads it through settings so probe and business pacing share one
// operator knob. rateWindowRefillSecondsFn is the test seam over the settings
// getter (var, not const — same pattern as nodeProbeMirrorWriteRetryDelay).
var rateWindowRefillSecondsFn = settings.RateWindowRefillSeconds

func rateWindowRefill() time.Duration {
	sec := rateWindowRefillSecondsFn()
	if sec <= 0 {
		return 0
	}
	return time.Duration(sec) * time.Second
}

// networkProbeBackoff paces the network/transient class. Long tail on:
// attempts 1..4 walk the short chain (5s/15s/30s/60s); attempts beyond it
// hold at the recovery SLA (default 5m) instead of sinking to 1h/2h/6h.
// Long tail off: the legacy short chain capped at 60s forever.
func networkProbeBackoff(attempt int) time.Duration {
	if settings.GetPlatformBool("probe.network_chain_long_tail", true) && attempt > len(NetworkProbeBackoffChain) {
		// ★★ 2026-11-05（12h 审计轮 · P-10）：★ 旋钮的语义是【上限】，★ 不是【替换】。
		//   ★ 长尾仍是**渐进**的 5m→1h→2h→6h（★ 通用梯去掉自身 5s/30s/60s 三级），
		//   ★ 只是每一级都被 probe.recovery_max_backoff_seconds 削到上限。
		//   ★ ⇒ 默认 300s ⇒ 长尾恒为 5m（★ 与 2026-11-05 口径逐字一致）；
		//   ★ ⇒ 旋钮调到 21600（6h）⇒ ★ **长尾恢复成 2026-09-25 P0-2 的原梯**（5m→1h→2h→6h）
		//   ★   ⇒ ⇒ ★ 旧口径【纯配置可回退】，不需要改代码、不需要回滚发布。
		// ★★ 2026-11-07（持续失败升级）：削顶改走 capRecoverBackoffForAttempt ——
		//   ★ attempt ≥ sustained_failure_attempt_threshold 的行不再被削到 5m，
		//   ★ 而是升到 sustained_failure_recheck_seconds（默认 1h）。
		//   ★ 阈值以下（新失败/中低失败）行为与 2026-11-05 口径逐字一致。
		tail := NodeProbeBackoffChain[3:]
		d := ChainBackoffIndex(attempt-len(NetworkProbeBackoffChain), tail)
		return capRecoverBackoffForAttempt(attempt, d)
	}
	return ChainBackoffIndex(attempt, NetworkProbeBackoffChain)
}

// ProbeBackoffForErrCode maps a probe/audit error code onto ProbeBackoffForKind.
func ProbeBackoffForErrCode(errCode string, attempt int) time.Duration {
	// 2026-09-17: a 404 the DIRECT round returned twice is the upstream's
	// "this credential does not serve this model" verdict. Re-probing it on
	// the ordinary ladder (5s..6h) made every request_failure trigger walk the
	// whole chain again — the eternal-churn shape seen on apigpt (14 models ×
	// 7 attempts/24h). Park the pair at the model-not-served re-check horizon
	// instead; the first (unconfirmed) 404 keeps the generic ladder so a
	// one-off aggregator blip still re-verifies quickly.
	if isModelNotServedProbeError(errCode) && attempt >= 2 {
		return modelNotServedRecheckInterval
	}
	return ProbeBackoffForKind(classifyProbeErrCode(errCode), attempt)
}

// probeBackoffForDirectOutcome is the root-cause-aware wrapper around
// ProbeBackoffForErrCode (2026-09-25, "错误的探测要搞清楚是协议问题还是节点的
// 问题"): a PROTOCOL-shaped failure is a probe-contract mismatch (wrong
// protocol path / body shape / catalog entry against this provider). Re-probing
// cannot heal it — only a config fix can — so from the second attempt on it
// parks at the same long horizon as model-not-served instead of walking the
// generic ladder. The first attempt keeps the generic ladder: a one-off
// aggregator blip can 400/422 once and must still re-verify quickly.
// Node- and gateway-caused failures keep the existing err-code policy
// (gateway-side is separately overridden to the fixed 15m delay by callers).
func probeBackoffForDirectOutcome(errCode string, rootCause ProbeRootCause, attempt int) time.Duration {
	if rootCause == ProbeRootCauseProtocol && attempt >= 2 {
		return modelNotServedRecheckInterval
	}
	return ProbeBackoffForErrCode(errCode, attempt)
}

// ── 配额族裁决的探针侧识别（2026-11-20 节点探测能力轮）──────────────────────
//
// 问题（211 生产实测，2026-11-20 09:44）：apiclaude.cc 对 claude-sonnet-5-5 回
// HTTP 403 {"code":"INSUFFICIENT_BALANCE"}。**同一个上游裁决，两面给出矛盾的答案**：
//
//	★ 业务面（domains/credential/writer.go）：errorsx.ClassifyErrorWithBody
//	  ⇒ KindQuotaPermanent ⇒ 凭据级落账（quota_state=permanently_exhausted +
//	  availability_state=suspended + state_reason_code='quota_permanent'）
//	  ⇒ **UI 显示「配额耗尽 / 已停用」**；
//	★ 探针面（classifyProbeErrCode）：只看 err **code**（"http_403"）⇒ ""（无策略）
//	  ⇒ **凭据面一个字都不写**（凭据仍显示 ready / ok ⇒ 「节点正常」）
//	  ⇒ 只有绑定面落账（probe_http_403）⇒ **模型不可路由**。
//
// ⇒ 合成用户侧看到的形态：**「节点正常」+「模型访问不了」**。
//
// ★ 而 errorsx.PenaltyOf(KindQuotaPermanent) = {PenaltyCredential, Fuse: true,
//
//	Permanent: true} ⇒ **配额族是【凭据级】判决**（errorsx/automatic_probe_policy.go
//	也把它标成 Scope=AutomaticProbeCredential）⇒ ★ 探针把它当【模型级】通用故障
//	处理（通用梯子 + 只写绑定面）本身就是**越权**：既让凭据面说谎，又让模型级
//	梯子对一个余额已耗尽的节点反复空打（211 实测：凭据 56 的 20 个模型对各
//	连败 175~489 次，next_retry 3h 一轮 ⇒ 每 3 小时 20 次注定失败的请求）。
//
// 修法：★ 探针的分类必须**看上游响应体**，与业务面用同一把尺子
// （errorsx.ClassifyErrorWithBody）——★ 不是新增一套词表，是**接上已有的那把**。
//
// ★ 边界（刻意不扩大）：本臂只接管**配额族**。
//
//	· 403 无配额体（纯鉴权 403）⇒ errorsx 判 auth ⇒ **不是配额族** ⇒ 探针保持
//	  今天的通用梯子、也不写凭据配额面（鉴权族要单独设计，见主档登记项）。
//	· 配额族的四个成员（KindQuota / KindQuotaPeriodic / KindQuotaBalance /
//	  KindQuotaPermanent）全部接上：其中周期族的重置点用 errorsx.NextQuotaReset
//	  ——**与凭据级探针（bg/credential_probe_v2.go classifyProbeFailure）同一个
//	  helper** ⇒ 两个面算出的重置点一致 ⇒ 探针的配额重置点对齐退避也能命中。
func classifyProbeOutcomeKind(errCode string, httpStatus int, responseBody string) errorsx.ErrorKind {
	kind := classifyProbeErrCode(errCode)
	if isQuotaProbeKind(kind) {
		return kind
	}
	if isAuthProbeKind(kind) {
		return kind
	}
	// ★ 只有「上游用这些状态码承载配额裁决」才值得花一次正则（复用
	// quotaProbeHTTPStatuses 这张既有表：402 / 403 / 429）。
	if quotaProbeHTTPStatuses[httpStatus] {
		bodyKind := errorsx.ClassifyErrorWithBody(httpStatus, []byte(responseBody))
		if isQuotaProbeKind(bodyKind) {
			return bodyKind
		}
		// ★ 2026-12-21（L458／第 327 轮 · 鉴权族升凭据面）：**配额状态码表里的
		//   403 也可能是纯鉴权形态**（正文无配额词）⇒ errorsx 归 KindAuth ⇒
		//   这里必须把鉴权族**如实**返回，不能吞掉。
		if isAuthProbeKind(bodyKind) {
			return bodyKind
		}
		return kind
	}
	// ★ 2026-12-21（L458／第 327 轮 · 鉴权族升凭据面）：**401 的鉴权族分支** ★
	//
	// ★ 缺陷（211 真库只读实证，2026-12-21 20:4x）★：
	//   凭据 39 近 24h 探针 **205 次全部 http_401、成功 0 次**（自 2026-12-07
	//   起 3369 轮一次没成功过）；凭据 71 / 48 / 28 / 54 / 57 / 58 同形
	//   （401 探针 24h 共 1370 次，**全部** http_401 且 **无一条**是配额体）。
	//   而这七个凭据的**凭据面**多数仍写 `availability_state='ready'`、
	//   `quota_state='ok'`、`health_status='healthy'`。
	//
	// ★ 机制 ★：`classifyProbeErrCode("http_401")` 此前**无匹配** ⇒ 返回 ""；
	//   而 `quotaProbeHTTPStatuses` 是「**配额**状态码表」={402,403,429}
	//   ⇒ 401 **不在**表里 ⇒ `classifyProbeOutcomeKind` 在这道门提前返回 ""
	//   ⇒ `isAuthProbeKind("")` == false ⇒ **凭据面永不落账**。
	//
	// ★ ★ 这让 2026-11-20 的「L1 收口：鉴权族（403 无配额体）凭据面落账」
	//   （001d95f274）**成为死代码**：那一笔加了 `isAuthProbeKind(kind)` 门与
	//   `updateCredentialAuthSurface` 调用，但**归族函数永远给不出鉴权族** ⇒
	//   那个门**一次都没开过** ⇒ 鉴权族凭据面落账**从未真正生效**（一个月）。
	//   ⇒ 本轮修的是**归族口**，不是落账口 ⇒ 落账那一整套（authCredentialSQL
	//   的 15 分钟窗口 / suspended 守卫 / balance_floor 豁免）**原样复用**。
	//
	// ★ 为什么 403 此前没漏 ★：403 **在**配额状态码表里 ⇒ 它会进
	//   `ClassifyErrorWithBody` 那条正则支路 ⇒ 但那条支路**只把配额族
	//   return 出去**（`isQuotaProbeKind(bodyKind)`），**鉴权族被吞掉**
	//   ⇒ 于是 403 的鉴权族**同样**归不出来 ⇒ L1 想修的那个形态
	//   （403 无配额体）**也没修成** ⇒ 两条一起被同一个洞吃掉。
	//
	// ★ 口径依据 ★：401/403 的**纯鉴权形态**（key 被拒）是**凭据级铁证**，
	//   与 errorsx 的 `ClassifyResponseStatus`（401||403 ⇒ KindAuth）同款，
	//   不新造口径 ⇒ 这里**直接问 errorsx**（与同文件的
	//   `probeGatewayRoundRedundant` 那段判据**同款**——那份本来就直接问
	//   errorsx）⇒ **同一份 401 证据，两个判据不再给出相反答案**。
	//
	// ★ 顺序纪律 ★：**配额体优先于状态码**（既有契约，node_probe_quota_
	// verdict_test.go 钉住）——403 带 INSUFFICIENT_BALANCE 正文是**配额**族，
	//   不是鉴权族 ⇒ 上面那条配额支路先跑、只在它没归出配额族时才轮到这里。
	//
	// ★ 明确**不**纳入的形态 ★（211 实测各有量，防误伤）：
	//   · 403 + 「无权访问 免费分组」正文（320 条/24h）⇒ errorsx 归
	//     `model_unavailable`（**模型级**）⇒ 既不是配额族也不是鉴权族 ⇒
	//     **不**升凭据面（升了会把一个分组权限问题打成整凭据鉴权失败）。
	//   · 404 ⇒ 模型级/协议族 ⇒ 不动。
	if httpStatus == 401 || httpStatus == 403 {
		bodyKind := errorsx.ClassifyErrorWithBody(httpStatus, []byte(responseBody))
		if isAuthProbeKind(bodyKind) {
			return bodyKind
		}
		// ★ 正文归到了**别的**族（模型级／配额级）⇒ **不**硬归鉴权族
		//   （保持「诚实」：没有凭据级铁证就不给凭据定罪）——
		//   例：403 + 「无权访问 免费分组」⇒ errorsx 归 model_unavailable
		//   ⇒ 留在模型级，不升凭据面。
		//   ★ 注：正文**为空**时 errorsx 按状态码回落（401/403 ⇒ KindAuth）
		//   ⇒ 空正文**仍**归鉴权族（与 errorsx 同款，不另造口径）。
		return kind
	}
	return kind
}

// probeGatewayRoundRedundant reports whether the probe's SECOND (gateway) round
// is provably redundant after the FIRST (direct) round has already failed.
//
// ★ 2026-11-26（gpt-image 探针风暴轮）新增。
//
// 事实（211/154/245 三台真机实测）：
//
//   · 网关轮**钉住同一凭据**（X-LLM-Pin-Credential）⇒ 它只能用同一把 key、
//     同一个模型、同一个上游去再问一次；
//   · 判决只看直连轮（success := direct.ok；errCode 取直连轮优先；梯子只按
//     直连轮节奏）⇒ 网关轮**不参与任何判决**，它只是诊断证据；
//   · 于是当直连轮给出「这把 key / 这个额度 / 这个模型在这个上游不可用」
//     这类**与 (凭据, 模型, 上游) 绑定**的判决时，钉住的网关轮只会把同一个
//     拒绝**原样再要一次**：多一次上游请求 + 多一条业务形态的失败请求记录
//     （211 实测 gpt-image 家族 3 天 1462 条，其中约六成是这种「no_candidate」
//     必然失败记录；154/245 实测同形状「no routable credential/model available」）。
//
// ⇒ 判据只认「判决是这把凭据/这个模型/这个上游的**属性**」这几族：
//
//	鉴权族（key 被拒）· 余额/永久配额族（账号没额度）· 协议族（该模型在此端点不提供）
//
// ⇒ **不**砍「限流族」（429）与「节点族」（超时/网络/5xx）：
//   · 429 的网关轮是**业务侧限流窗口的校准路径**（2026-11-09 429 闪断族轮：
//     探针写晚到会把业务窗口冷却覆盖拉长）⇒ 它有独立的职责，不是「同一次拒绝」；
//   · 节点族的两轮走的是**不同的网络路径**（直连轮自己拨号、网关轮经本网关的
//     客户端），两者可以不一致 —— 那正是网关轮存在的价值（区分「上游挂了」与
//     「直连路径坏了」）。
//
// 与既有纪律一致：同步救援路径早就这么判（bg/node_probe.go 的
// `if res.direct.ok { gwRound = w.probeGateway(...) }`）—— 本函数把同一道门
// 补到统一队列路径与 legacy 路径上（单一判据、两处调用，不是两份抄本）。
func probeGatewayRoundRedundant(direct nodeProbeRoundResult) bool {
	if direct.ok {
		return false
	}
	// 429（无论正文形状）保留网关轮：业务侧限流窗口的校准路径。
	if direct.httpStatus == 429 {
		return false
	}
	kind := probeOutcomeKind(direct)
	if kind == errorsx.KindRateLimit || kind == errorsx.KindConcurrent {
		return false
	}
	if isAuthProbeKind(kind) || isQuotaProbeKind(kind) {
		return true
	}
	// 鉴权拒绝的**权威分类源**是 errorsx（probeOutcomeKind 只在配额状态码那张
	// 表上问它，而 401 不在那张表里）⇒ 这里问同一份判据，不另抄一张状态码表。
	if direct.httpStatus != 0 {
		if k := errorsx.ClassifyErrorWithBody(direct.httpStatus, []byte(direct.responseBody)); isAuthProbeKind(k) {
			return true
		}
	}
	// 协议族：404/405/410/415 + 契约形 400/422 —— 该模型在此端点不提供。
	return direct.rootCause == ProbeRootCauseProtocol
}

// isQuotaProbeKind reports whether a kind belongs to the quota family — the
// family errorsx.PenaltyOf punishes at the CREDENTIAL level (PenaltyCredential
// + Fuse) and errorsx.AutomaticProbePolicyFor scopes to AutomaticProbeCredential.
func isQuotaProbeKind(kind errorsx.ErrorKind) bool {
	switch kind {
	case errorsx.KindQuota, errorsx.KindQuotaPeriodic,
		errorsx.KindQuotaBalance, errorsx.KindQuotaPermanent:
		return true
	}
	return false
}

// isAuthProbeKind reports whether a kind belongs to the auth family — the
// family errorsx.PenaltyOf punishes at the CREDENTIAL level (PenaltyCredential
// + Fuse + Permanent) but with a 15-minute recovery window (not truly permanent).
//
// ★ 2026-11-20 L1 收口：鉴权族写凭据面（availability_state='auth_failed' +
//
//	15 分钟恢复窗口），与配额族分开（配额族写 quota_state + suspended）。
func isAuthProbeKind(kind errorsx.ErrorKind) bool {
	switch kind {
	case errorsx.KindAuth, errorsx.KindAuthRevoked:
		return true
	}
	return false
}

// probeOutcomeKind classifies one finished probe round (direct round evidence:
// HTTP status + upstream body + the probe's own err code).
func probeOutcomeKind(r nodeProbeRoundResult) errorsx.ErrorKind {
	if r.ok {
		return ""
	}
	return classifyProbeOutcomeKind(r.errCode, r.httpStatus, r.responseBody)
}

// quotaVerdict is the probe's quota-family verdict in one place: the kind plus
// the reset point (periodic family only).
//
// ★ 为什么要有这个结构：**冷却时长必须是【一个】数**。绑定面（unavailable_
// recover_at）与探针面（next_retry_at）此前是两个独立算出来的数 ⇒ 绑定面
// 写「5 分钟」、探针面 3 小时后才动 ⇒ 复检扫描以探针面为准 ⇒ 冷却到期那天
// **没有人来复检** ⇒ 恢复被推迟数小时（更新延迟）。
//
// ⇒ 本轮把两个面都从 quotaVerdict 取数：
//
//	· permanent / balance（无重置点）⇒ 配额停放 horizon（默认 6h）；
//	· periodic（有重置点）           ⇒ 重置点 + 60s（与
//	  quotaResetAlignedBackoff 的配额重置点对齐退避**同一个数**）。
type quotaVerdict struct {
	kind      errorsx.ErrorKind
	recoverAt *time.Time
}

// probeQuotaDetail returns the upstream text used for classification and for
// the reset-point lookup. errDetail carries the full upstream error line
// ("upstream returned HTTP 403: {json}"); responseBody is the sanitized
// preview (≤512 bytes) kept as a fallback.
func probeQuotaDetail(r nodeProbeRoundResult) string {
	if r.errDetail != "" {
		return r.errDetail
	}
	return r.responseBody
}

// probeQuotaVerdict classifies a failed direct round and resolves the reset
// point for the periodic family. ok=false ⇒ the round is not a quota verdict.
func probeQuotaVerdict(r nodeProbeRoundResult) (quotaVerdict, bool) {
	if r.ok {
		return quotaVerdict{}, false
	}
	kind := probeOutcomeKind(r)
	if !isQuotaProbeKind(kind) {
		return quotaVerdict{}, false
	}
	v := quotaVerdict{kind: kind}
	if kind == errorsx.KindQuotaPeriodic {
		// ★ 与凭据级探针（bg/credential_probe_v2.go classifyProbeFailure）
		//   **同一个** helper ⇒ 两个面算出的重置点一致。
		t := errorsx.NextQuotaReset(probeQuotaDetail(r), time.Now())
		v.recoverAt = &t
	}
	return v, true
}

// horizon returns the ONE cooldown horizon shared by the binding surface
// (unavailable_recover_at) and the probe's own next retry (next_retry_at).
func (v quotaVerdict) horizon() time.Duration {
	if v.recoverAt != nil {
		d := time.Until(*v.recoverAt) + quotaResetPinAfter
		if d > 0 {
			return d
		}
	}
	return quotaExhaustedRecheck()
}

// quotaExhaustedRecheckInterval is the horizon a quota-exhausted pair is
// parked at. A balance/quota verdict cannot be healed by re-probing — only a
// recharge (or a window reset) can — so the pair row must NOT walk the generic
// ladder (which cost 211 cred 56 ~20 pairs × 175~489 consecutive failures).
// Recovery is not delayed: the credential-level quota probe detects the
// recharge and fires RearmCredentialFailures, which pulls the row back to now().
//
// The value matches the model-not-served park horizon on purpose — both are
// "re-probing cannot fix it, wait for an external event" verdicts.
const quotaExhaustedRecheckInterval = 6 * time.Hour

// quotaExhaustedRecheck is the operator-tunable form of
// quotaExhaustedRecheckInterval (probe.quota_exhausted_recheck_seconds).
func quotaExhaustedRecheck() time.Duration {
	sec := settings.GetPlatformInt("probe.quota_exhausted_recheck_seconds", int(quotaExhaustedRecheckInterval/time.Second))
	if sec <= 0 {
		return quotaExhaustedRecheckInterval
	}
	return time.Duration(sec) * time.Second
}

// probeBackoffForDirectOutcomeKind is the verdict-aware sibling of
// probeBackoffForDirectOutcome: a quota-family verdict parks at the quota
// horizon instead of the generic ladder. The quota-reset pin
// (quotaResetAlignedBackoff) still overrides afterwards when a reset point is
// known — the pin is *earlier* than the park, never later.
func probeBackoffForDirectOutcomeKind(v quotaVerdict, errCode string, rootCause ProbeRootCause, attempt int) time.Duration {
	if isQuotaProbeKind(v.kind) {
		return v.horizon()
	}
	return probeBackoffForDirectOutcome(errCode, rootCause, attempt)
}

func classifyProbeErrCode(code string) errorsx.ErrorKind {
	c := strings.ToLower(strings.TrimSpace(code))
	switch c {
	case "timeout", "stream_timeout":
		return errorsx.KindTimeout
	case "network_error", "network", "dns_error", "connection_error", "http_000":
		return errorsx.KindNetwork
	case "quota_periodic", "periodic_exhausted":
		return errorsx.KindQuotaPeriodic
	case "quota_balance", "balance_exhausted":
		return errorsx.KindQuotaBalance
	case "quota_permanent", "permanently_exhausted":
		return errorsx.KindQuotaPermanent
	case "quota":
		return errorsx.KindQuota
	case "rate_limit", "http_429":
		return errorsx.KindRateLimit
	case "upstream_down":
		return errorsx.KindUpstreamDown
	case "empty_response":
		return errorsx.KindEmptyResponse
	}
	// ★ 2026-12-21（L458／第 327 轮 · 鉴权族升凭据面）：**401/403 进鉴权族** ★
	//
	// ★ 为什么必须在这里也认一遍（而不是只靠 classifyProbeOutcomeKind 的状态码
	//   支路）★：探针的两条写入路径传进来的 round 形态**不一样**——
	//   有一条只带 errCode（`http_401`）不带 httpStatus
	//   （probeResultToRound 在 pr.HTTPStatus 为 0 时就是这种形态）。
	//   ⇒ 若只按 status 归族，那条路径**仍然**归不出鉴权族 ⇒ 凭据面照样不落账。
	//
	// ★ 与 errorsx 同款 ★：`ClassifyResponseStatus` 把 401/403 判成 KindAuth
	//   （凭据级族）⇒ 这里不新造口径。
	//
	// ★ 与「配额状态码表」的关系 ★：403 也在 `quotaProbeHTTPStatuses` 里，
	//   但那张表管的是「**正文**要不要花一次正则」⇒ **errCode 归族**与
	//   **正文归族**是两层 ⇒ 这里把 403 归成鉴权族**不**与配额冲突：
	//   `classifyProbeOutcomeKind` 会先问 `isQuotaProbeKind(kind)`，而
	//   KindAuth 不在配额族里 ⇒ 403 的**配额体**仍在正文支路里被正确归出
	//   （node_probe_quota_verdict_test.go 的「403 INSUFFICIENT_BALANCE ⇒
	//   配额族」那条契约**不受影响** —— 它的 errCode 是 "http_403"，
	//   而本条改动让 errCode 归出 KindAuth……见 classifyProbeOutcomeKind
	//   的顺序纪律：配额体优先于状态码）。
	//
	// ★ 一处**必要的例外** ★：errCode 已是 "http_403" 时**不能**直接归鉴权族
	//   —— 那会盖掉「403 + 配额体 ⇒ 配额族」这条既有契约。
	//   ⇒ 故本条**只收 401**；403 的鉴权族由 classifyProbeOutcomeKind 的
	//   正文支路给出（那里配额体优先 ⇒ 403 的两条形态都判得对）。
	if c == "http_401" || c == "401" {
		return errorsx.KindAuth
	}
	if strings.HasPrefix(c, "http_5") {
		return errorsx.KindUpstreamDown
	}
	if strings.HasPrefix(c, "http_0") {
		return errorsx.KindNetwork
	}
	// Unknown / auth / pin-unsupported codes: no automatic policy, plain
	// generic ladder. Returning an empty kind keeps the caller honest — it
	// is not "auth", we simply have no transport evidence.
	return ""
}

// ----------------------------------------------------------------------------
// 配额重置点对齐退避（2026-11-07 探测时间点规划轮）
//
// 问题：配额用尽（周/月窗口、智谱 1310 族）的节点级探测失败按 rate_limit
// 族梯子每 3~5 分钟复检一次，而重置点是**已知的**（failure monitor 在配额
// 分类时写下 quota_recover_at）。对一个 7 天窗口的用尽凭据，这是 ~2000 次
// 注定 429 的探测请求/对 —— 在「1 分钟最多 30 次含失败次数」这类上游
// （凭据 29 形态），探测流量直接挤占业务配额；且与凭据级 BalanceQuotaProbe
// （2min tick + 2^n due 闸封顶 1h）双流并行，节点级行是其中更密的那条。
//
// 修法：失败体分类为配额族且凭据带**未来**的 quota_recover_at 时，把
// next_retry_at 钉在 recover_at + 60s（给上游时钟一点余量），用尽期内不再
// 打节点级探测。恢复检测不降级：凭据级探测（BalanceQuotaProbe/v2）照旧
// 负责「充值/提前重置」的发现，其成功事件触发
// NodeProbeWorker.RearmCredentialFailures 把该凭据所有失败行拉回 now()，
// 泵 30s 内接管验证。recover_at 缺失/已过期/过期在即 ⇒ 维持原梯子。
// ----------------------------------------------------------------------------

// quotaResetPinAfter is the grace delta past a known quota_recover_at at
// which the pinned verification probe lands (upstream clocks lag their own
// announced reset boundary).
const quotaResetPinAfter = 60 * time.Second

// quotaProbeHTTPStatuses are the statuses upstreams use to carry quota
// exhaustion (payment required / forbidden-by-plan / rate-limit-with-quota-
// body). Anything else keeps the ordinary ladder without spending a
// classification regex on it.
var quotaProbeHTTPStatuses = map[int]bool{
	402: true,
	403: true,
	429: true,
}

// quotaResetPinDuration is the pure pin decision: land just past a future
// reset boundary; a zero/past/boundary-imminent recover_at (within the pin
// grace itself) is not pinnable — the ordinary ladder probes within minutes
// anyway, and it will likely succeed at the boundary.
func quotaResetPinDuration(recoverAt time.Time, now time.Time) (time.Duration, bool) {
	if recoverAt.IsZero() {
		return 0, false
	}
	if !recoverAt.After(now.Add(quotaResetPinAfter)) {
		return 0, false
	}
	return recoverAt.Add(quotaResetPinAfter).Sub(now), true
}

// probeQuotaPinDB is the minimal DB surface the quota pin needs.
type probeQuotaPinDB interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// quotaResetAlignedBackoff inspects a failed direct round and reports the
// reset-aligned next retry when the pin applies. Everything else returns
// ok=false and the caller keeps the ladder it already computed. Best-effort:
// any DB error also returns ok=false (the ladder is the safe default; the
// next failure retries the pin).
//
// ★ 2026-11-07（探测浪费根修轮）第二臂「凭据行判定」：原判定只认
// 「配额类状态码 + 配额类错误体」。实测（211，凭据 35）存在用尽凭据在用尽
// 窗口内返回 503 Service Unavailable 形态的失败 —— 不触发原臂 ⇒ 每 5 分钟
// 盲探一次直到重置点。第二臂不再看失败形态，直接看凭据行自身：quota_state
// ∈ 用尽族且 quota_recover_at 已知未来 ⇒ 钉 recover_at+60s（F4「用尽期 0
// 探测」对非配额形态失败的补全）。提前恢复仍由凭据级探测发现并事件回拉。
func quotaResetAlignedBackoff(ctx context.Context, db probeQuotaPinDB, credID int, round nodeProbeRoundResult) (time.Duration, bool) {
	if db == nil || credID <= 0 {
		return 0, false
	}
	// 臂 2 让**每一次**失败都要查一眼凭据行 ⇒ 调用方传入的 nil *pgxpool.Pool
	// 装进接口后 db==nil 拦不住（typed-nil），会在 QueryRow 上 SIGSEGV ——
	// 这里按具体类型显式拦（原臂 1 的状态门曾在调用方把这种情形挡在查询之前）。
	if p, ok := db.(*pgxpool.Pool); ok && p == nil {
		return 0, false
	}
	bodyIsQuota := false
	if quotaProbeHTTPStatuses[round.httpStatus] {
		kind := errorsx.ClassifyErrorWithBody(round.httpStatus, []byte(round.responseBody))
		switch kind {
		case errorsx.KindQuota, errorsx.KindQuotaPeriodic, errorsx.KindQuotaBalance, errorsx.KindQuotaPermanent:
			bodyIsQuota = true
		}
	}
	var (
		quotaState string
		recoverAt  *time.Time
	)
	err := db.QueryRow(ctx,
		`SELECT quota_state, quota_recover_at FROM credentials WHERE id = $1`, credID).Scan(&quotaState, &recoverAt)
	if err != nil {
		return 0, false
	}
	// 臂 1（原判定）：配额体 + 未来 recover_at。
	if bodyIsQuota && recoverAt != nil {
		return quotaResetPinDuration(*recoverAt, time.Now())
	}
	// 臂 2（新）：凭据行自身处于带未来重置点的用尽窗口 —— 失败形态无关。
	switch quotaState {
	case "periodic_exhausted", "balance_exhausted", "permanently_exhausted":
	default:
		return 0, false
	}
	if recoverAt == nil {
		// balance/permanent 用尽不带重置点（恢复靠充值类事件）⇒ 无从钉，
		// 维持梯子；恢复事件仍会回拉。
		return 0, false
	}
	return quotaResetPinDuration(*recoverAt, time.Now())
}
