// Package probeerrclass —— 探针错误码的「瞬时 / 永久」分族（单一事实源）。
//
// # 为什么要有它（2026-12-15 现网取证轮）
//
// 211 生产库只读实测（2026-12-15 05:4x）：
//
//	node_probe_state 里**当前生效**的闸（last_direct_ok=FALSE 且
//	next_retry_at > now()）共 **1,418 行**，按 last_err_code 分布：
//
//	http_429 974 / http_410 125 / http_503 79 / http_404 56 / http_502 50 /
//	http_401 43 / http_400 22 / timeout 20 / network_error 16 / http_402 13 /
//	http_403 12 / queue_submit_failed 3 / http_422 2 / http_500 1 /
//	(concurrent) 1 / (null) 1
//
//	⇒ **瞬时族**（429 / timeout / network / 5xx）约 **1,140 行（80%）**
//	⇒ **永久族**（401 / 403 / 410 / 404 / 402）约 **200 行**
//
// 而 provider 侧的「候选为空」归因把 node_probe 闸**整个**判成
// `node_probe_failed` ⇒ 客户端令牌落「provider_disabled（重试没用）」那一桶
// ⇒ 503 裸错误、**无 Retry-After**、**无 retryable 语义**。
//
// ⇒ ★ **那 80% 的瞬时失败被说成了「重试也没用」——与事实相反。**
//
// # 为什么必须是「一份事实源」而不是第三份名单
//
// 仓内关于「哪些探针错误码是瞬时的」已经存在**两份**表达：
//
//	① bg/probe_recovery_policy.go#classifyProbeErrCode
//	   —— 探针**退避策略**用的 kind 判定（errorsx.ErrorKind）；
//	② provider/candidate_empty_diag_stranded_test.go#retryableReasonFamily
//	   —— 归因 SQL 里**绑定级** reason 的瞬时名单（auto_* / probe_* 前缀）。
//
// 它们各自都正确，但**对象不同**：① 判的是 `last_err_code`（探针写的
// 原始错误码：timeout / network_error / http_429 …），② 判的是
// `cmb.unavailable_reason`（**绑定级** reason：auto_concurrent /
// probe_http_429 …）——后者是**加了 probe_ 前缀的派生形态**。
//
// ⇒ ★ 本包补的是**第三种对象**的判定：`node_probe_state.last_err_code`
// ⇒ 而它**必须**与 ① 同源（同一批错误码、同一套语义）
// ⇒ ⇒ 所以本包的名单**从 ① 派生**，而不是手写第三份。
//
// # 分族的语义（与客户端令牌的方向严格对应）
//
//	Transient —— **会自愈**：限流会退、负载会降、网络会恢复。
//	               ⇒ 客户端该被告知「等一下就好、重试有效」⇒ 503 + Retry-After。
//	Permanent —— **不会自愈**：密钥被吊销（401/403）、模型被下线（404/410）、
//	               余额耗尽（402）⇒ 探针永远探不回来
//	               ⇒ 客户端该被告知「重试没用」⇒ 走既有 provider_disabled 桶。
//
// ★ 未知错误码**保守归永久**：分类错误的代价不对称 ——
//
//	误判为瞬时 ⇒ 客户端等一个不会恢复的东西（浪费但安全）；
//	误判为永久 ⇒ 客户端放弃一个本来会恢复的东西（**真正的功能损失**）。
package probeerrclass

import (
	"sort"
	"strings"
)

// Family 是探针错误码的性质分族。
type Family string

const (
	// FamilyTransient —— 会自愈的失败（限流 / 超时 / 网络 / 5xx）。
	FamilyTransient Family = "transient"
	// FamilyPermanent —— 不会自愈的失败（吊销 / 下线 / 余额耗尽）。
	FamilyPermanent Family = "permanent"
)

// transientErrCodes 是**瞬时**错误码的闭集。
//
// ★ 口径来源：bg/probe_recovery_policy.go#classifyProbeErrCode 把这些错误码
// ★ 映射到 errorsx.KindTimeout / KindNetwork / KindRateLimit /
// ★ KindUpstreamDown / KindEmptyResponse —— 而这些 kind 全在
// ★ errorsx/classify.go#IsRetryable 的**可重试**集合里。
//
// ★★ 名单按 **211 生产库全量词表**收敛（2026-12-15 只读实测，
// ★★ node_probe_state 全表 19 个非空取值）：
//
//	http_429(1003) / http_503(96) / http_502(57) / timeout(21) /
//	network_error(16) / http_500(4) / upstream_down(2) / concurrent(2) /
//	network(1)
//
//	⇒ **只有这些是瞬时**；其余（http_410 331 / http_404 143 /
//	  http_400 127 / http_401 47 / http_403 29 /
//	  http_402 14 / http_422 4 / http_5xx 1）都是永久或中性。
//
// ★ ★ 2026-12-15 审计轮订正：★ `queue_submit_failed` **不属于**上面这份
// ★ ★ 「都是永久或中性」的名单 ★ ★ —— 它是**瞬时**（见下方 map 里的
// ★ ★ 「网关自身队列写入失败」条目）★ ★
// ★ ★ 原注释把它列进永久侧，与代码**自相矛盾**（计数 62 只是它在全表里的
// ★ ★ 出现次数，与分族无关）★ ★ ⇒ 已改正，避免后来人照注释得出相反结论 ★。
//
// ★ 5xx **不手列**：用前缀 `http_5` 覆盖（500/502/503/504/520/521/524…）
// ★ ⇒ 堵住「手列名单总会漏族」这条路（与绑定级那套同款纪律）。
var transientErrCodes = map[string]bool{
	// 超时族
	"timeout":          true,
	"stream_timeout":   true,
	"upstream_timeout": true,
	// 网络族
	"network":          true,
	"network_error":    true,
	"dns_error":        true,
	"connection_error": true,
	"http_000":         true,
	"request_error":    true,
	// 限流族
	"rate_limit": true,
	"http_429":   true,
	// 上游族
	"upstream_down":  true,
	"empty_response": true,
	// 并发族（上游过载）
	"concurrent": true,
	// 网关自身队列写入失败（bg/node_probe.go 的 nodeProbeQueueSubmitErrCode）：
	// 探针入队时的瞬时 DB 故障 ⇒ 已有 3 次重试 + 30s holdoff ⇒ 会自愈。
	"queue_submit_failed": true,
}

// transientErrCodePrefixes 是瞬时族的**前缀**闭集。
var transientErrCodePrefixes = []string{
	"http_5", // 5xx 任意状态码
}

// permanentErrCodes 是**永久**错误码的闭集。
//
// ★ 这些错误码在 classifyProbeErrCode 里**没有**对应 kind（⇒ 走通用梯子、
// ★ 无自动策略）⇒ 本包把它们显式判成「不会自愈」：
//
//	· http_401 / http_403 —— 密钥被吊销或鉴权失败（211 实测：99033
//	  zcode/GLM-5.3-Flash-Trial 连续 2,227 次 connection_error、
//	  4/deepseek-v4.1-flash 748 次 http_403 ⇒ 探针永远探不回来）；
//	· http_404 / http_410 —— 模型/端点被下线（bg/probe_root_cause.go 的
//	  protocol 族：重试永远不可能成功）；
//	· http_402 —— 余额耗尽；
//	· http_400 / http_422 —— 契约不符（400/422 在 probe_root_cause 里也是
//	  protocol 族：路径/方法/能力不匹配 ⇒ 改配置才治愈）。
var permanentErrCodes = map[string]bool{
	"http_401": true,
	"http_403": true,
	"http_404": true,
	"http_410": true,
	"http_402": true,
	"http_400": true,
	"http_422": true,
}

// Classify 给一个探针错误码定性。
//
// ★ 判据顺序（**逐条有理由**）：
//
//	① 永久闭集**优先**：401/403 与 429 有时同现（上游用 429 表达「欠费」）
//	② 瞬时闭集命中 ⇒ 瞬时
//	③ 瞬时前缀命中（5xx）⇒ 瞬时
//	④ **其余一律永久**（保守：见包注释「未知错误码保守归永久」）
//
// ★ 参数大小写不敏感（探针写出的错误码大小写不统一：'429' 与 'http_429'）。
func Classify(errCode string) Family {
	c := strings.ToLower(strings.TrimSpace(errCode))
	if c == "" {
		return FamilyPermanent
	}
	// ① 永久闭集优先。
	if permanentErrCodes[c] {
		return FamilyPermanent
	}
	// ② 瞬时闭集。
	if transientErrCodes[c] {
		return FamilyTransient
	}
	// ③ 瞬时前缀（5xx 家族）。
	for _, p := range transientErrCodePrefixes {
		if strings.HasPrefix(c, p) {
			return FamilyTransient
		}
	}
	// ④ 保守归永久。
	return FamilyPermanent
}

// IsTransient 报告该错误码是否属于瞬时族。
func IsTransient(errCode string) bool { return Classify(errCode) == FamilyTransient }

// IsPermanent 报告该错误码是否属于永久族。
func IsPermanent(errCode string) bool { return Classify(errCode) == FamilyPermanent }

// TransientErrCodes 返回瞬时闭集的**有序副本**（供渲染与测试用）。
//
// ★ 返回副本而不是包内 map 本身 ⇒ 调用方改不动事实源。
func TransientErrCodes() []string {
	out := make([]string, 0, len(transientErrCodes))
	for c := range transientErrCodes {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// PermanentErrCodes 返回永久闭集的**有序副本**（供渲染与测试用）。
func PermanentErrCodes() []string {
	out := make([]string, 0, len(permanentErrCodes))
	for c := range permanentErrCodes {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// SQLTransientCodesLiteral 渲染「瞬时错误码」的 SQL IN 列表（**带引号**）。
//
// ★ 用途：provider 侧的归因 SQL 需要在**数据库里**判「这行 node_probe_state
// ★ 的 last_err_code 是不是瞬时族」⇒ 而事实源在 Go 侧 ⇒ ⇒ 必须由本函数
// ★ 渲染成 SQL 字面量 ⇒ **不手写第二份名单**。
//
// ★ 形态：`'a', 'b', 'c'`（逗号+空格分隔）⇒ 可直接嵌进 `IN (...)`。
//
// ★ 5xx 族**不进这个列表**：它用**前缀**判（SQL 侧 `LIKE 'http_5%'`）⇒
// ⇒ 本函数只渲染**精确匹配**的那部分 ⇒ 调用方必须**同时**带上前缀臂。
func SQLTransientCodesLiteral() string {
	codes := TransientErrCodes()
	parts := make([]string, 0, len(codes))
	for _, c := range codes {
		parts = append(parts, "'"+c+"'")
	}
	return strings.Join(parts, ", ")
}
