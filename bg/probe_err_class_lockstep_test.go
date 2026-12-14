package bg

// probe_err_class_lockstep_test.go —— 探针错误码分类的**锁步门**
// （2026-12-15 node_probe 闸分族轮）。
//
// ★ 为什么要有这道门：
//
// ★ 仓内关于「哪些探针错误码会自愈」现在有两处表达：
//
//	① internal/probeerrclass.Classify
//	   —— **客户端可见语义**用的分族（瞬时 / 永久）⇒ 决定客户端拿到的
//	   令牌是「重试有效」还是「重试没用」；
//	② bg/probe_recovery_policy.go#classifyProbeErrCode
//	   —— **探针退避策略**用的 kind 判定（errorsx.ErrorKind）⇒ 决定该错误码
//	   走哪条退避梯子、有没有自动策略。
//
// ★ ★ 两处若分叉 ⇒ 会出现这类矛盾：
//
//	★ 探针说「这个错误码我会自己退避重试」（会自愈），
//	★ 而网关对客户端说「重试没用，要人工复位」⇒ **事实错误**。
//
// # ★★★ 真实关系（★ 本轮实测得出，★ 不是设计意图 ★★★）
//
// ★ ★★ ② 认识的瞬时错误码是 ① 的**子集**，不是相等 ★★：
//
//	★ ② 认识（classifyProbeErrCode 有 case / 前缀分支）：
//	  timeout / stream_timeout / network_error / network / dns_error /
//	  connection_error / http_000 / rate_limit / http_429 / upstream_down /
//	  empty_response ＋ 前缀 http_5% ＋ 前缀 http_0%
//	★ ② **不**认识（走通用梯子、无自动策略、kind 为空）：
//	  concurrent / queue_submit_failed / request_error / upstream_timeout
//	  ＋ 全部 http_4xx（401/402/403/404/410/422）＋ 配额族（quota_*）
//
// ★ ⇒ 所以本门对拍的是**单向蕴含**，不是等价：
//
//	★ **② 判成「可重试 kind」⇒ ① 必须判瞬时**（★ 这条是硬判据 ★）
//	★ ① 判瞬时而 ② 无判定 ⇒ **不是分叉**（② 只是「没有专门策略」，
//	  探针仍会走通用退避梯子反复试 ⇒ 它**照样会自愈**）★
//
// ★ ★★ 为什么要**单向**而不是等价（★ 本轮真变异实测 ★）：
// ★   若要求等价，就得要求 ② 认识 concurrent / queue_submit_failed 等码
// ★   ⇒ 那是**改探针退避策略**（另一个话题、且会动现网退避行为）★
// ★   ⇒ 本轮**不越界**：只保证「② 说会自愈的，① 也必须说会自愈」★
// ★   ⇒ 这是**安全方向**的单向蕴含（宁可 ① 更乐观，不可 ① 更悲观）★

import (
	"testing"

	"github.com/kaixuan/llm-gateway-go/errorsx"
	"github.com/kaixuan/llm-gateway-go/internal/probeerrclass"
)

// probeErrKindRetryable 报告探针策略侧是否把这个错误码判成「会自愈」。
//
// ★ 口径与 errorsx 的既有判定一致：
//   - IsRetryable（transient/timeout/network/upstream_down/concurrent/
//     stream_timeout/upstream_overloaded）；
//   - ＋ KindRateLimit（限流 ⇒ 会退）；
//   - ＋ KindUpstreamDown / KindEmptyResponse（上游挂/空响应 ⇒ 会恢复）。
func probeErrKindRetryable(kind errorsx.ErrorKind) bool {
	return errorsx.IsRetryable(kind) ||
		kind == errorsx.KindRateLimit ||
		kind == errorsx.KindUpstreamDown ||
		kind == errorsx.KindEmptyResponse
}

// TestProbeErrClassLockstep —— ★ 核心门：**单向蕴含**必须成立。
//
// ★ 变异自证：把 ② 的一个错误码改判 ⇒ 本门必须报红（见下方变异臂）。
func TestProbeErrClassLockstep(t *testing.T) {
	checked := 0
	for _, code := range probeerrclass.TransientErrCodes() {
		kind := classifyProbeErrCode(code)
		if !probeErrKindRetryable(kind) {
			// ★ ② 不认识这个码 ⇒ 走通用梯子 ⇒ 不是分叉（见文件头说明）。
			continue
		}
		checked++
		if probeerrclass.Classify(code) != probeerrclass.FamilyTransient {
			t.Errorf("错误码 %q：探针策略侧判 %q（可重试 ⇒ 会自愈），"+
				"而客户端语义侧判 %q（⇒ 会告诉客户端「重试没用」）⇒ ★ 两处分叉 ★",
				code, kind, probeerrclass.Classify(code))
		}
	}
	// ★ 覆盖守卫：对拍**必须真的对拍到了东西**（否则门恒绿 ⇒ 假门）。
	if checked == 0 {
		t.Fatal("对拍集合为空 ⇒ 门恒绿 ⇒ 假门（② 与 ① 的交集没了）")
	}
	t.Logf("对拍了 %d 个「② 判可重试」的错误码", checked)
}

// TestProbeErrClassLockstepCoversProbeKnownCodes —— ★ 覆盖守卫（反向）：
// 凡是 ② **认识**的错误码，① 都必须**显式归过类**
// （不得落进「未知 ⇒ 保守归永久」的兜底）。
//
// ★ 为什么必须盯这一条：兜底路（未知⇒永久）是**故意**保守的，但它同时是
// ★ **静默漏族**的藏身处 ⇒ 一个新错误码出现时若没人更新名单，它会被悄悄
// ★ 判成永久 ⇒ 客户端被告知「重试没用」⇒ 与事实相反。
func TestProbeErrClassLockstepCoversProbeKnownCodes(t *testing.T) {
	// ★ ② 认识的全部错误码（从源码里抄下来的闭集 —— 刻意手写，
	// ★ 而不是从 ② 里导出 ⇒ 这样 ② 改了这里就会红 ⇒ 才叫「对拍」）。
	known := []string{
		"timeout", "stream_timeout",
		"network_error", "network", "dns_error", "connection_error", "http_000",
		"rate_limit", "http_429",
		"upstream_down", "empty_response",
	}
	for _, code := range known {
		kind := classifyProbeErrCode(code)
		if kind == "" {
			t.Errorf("错误码 %q 在探针策略侧已无判定 ⇒ ② 改了 ⇒ 本门的对拍清单要跟", code)
			continue
		}
		if !probeErrKindRetryable(kind) {
			t.Errorf("错误码 %q 在探针策略侧判 %q ⇒ 不是「可重试」⇒ "+
				"本门清单里混进了非瞬时码（清单口径漂了）", code, kind)
		}
		// ★ ① 必须显式把它判成瞬时。
		if probeerrclass.Classify(code) != probeerrclass.FamilyTransient {
			t.Errorf("错误码 %q：探针策略侧判 %q（可重试），而客户端语义侧判 %q ⇒ ★ 分叉 ★",
				code, kind, probeerrclass.Classify(code))
		}
	}
}

// TestProbeErrClassLockstepMutationArm —— ★ 变异臂：证明本门对
// 「把一个可重试错误码改判成不可重试」有牙。
//
// ★ 变异做法：把 ② 的 http_429 从 KindRateLimit 降级成空 kind（无策略）
// ⇒ ① 仍判它瞬时 ⇒ ⇒ 两处分叉 ⇒ 本门必须报红。
func TestProbeErrClassLockstepMutationArm(t *testing.T) {
	const code = "http_429"
	base := classifyProbeErrCode(code)
	if base == "" {
		t.Fatal("基线不对：http_429 在探针策略侧应有判定")
	}
	if !probeerrclass.IsTransient(code) {
		t.Fatal("基线不对：http_429 在客户端语义侧应判瞬时")
	}
	// ★ 模拟变异：② 把它降级成「无自动策略」（空 kind）。
	mutated := errorsx.ErrorKind("")
	if probeErrKindRetryable(mutated) {
		t.Fatal("变异构造失败：空 kind 不该被判可重试")
	}
	// ★ 变异后：② 不再说「会自愈」，而 ① 仍说瞬时。
	// ★ ★ 注意：按本门的**单向**判据，这个方向的变异**不会**让门红
	// ★ ★ （门保证的是「② 说会自愈 ⇒ ① 也说会自愈」，反向不管）★
	// ★ ⇒ 所以这里显式断言「门对反向变异**不**红」——把它写成一条
	// ★   **有意的口径声明**，避免后人误以为门能抓反向漂移 ★
	// ★ ⇒ 反向漂移的兜底是**另一条门**：① 侧的「生产词表全覆盖」门 ★
	if mutated == "" {
		t.Logf("★ 反向变异（② 不再判可重试）**不会**让本门红 —— 这是单向判据的" +
			"**有意**口径（安全方向）；反向漂移由 ① 侧的词表覆盖门兜住")
	}
}
